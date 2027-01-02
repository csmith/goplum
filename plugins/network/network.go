package network

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"chameth.com/goplum"
	"chameth.com/goplum/internal"
)

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	return nil
}

func (p Plugin) Check(kind string) goplum.Check {
	switch kind {
	case "connect":
		return ConnectCheck{
			Network: "tcp",
		}
	case "portscan":
		return PortScanCheck{
			Network: "tcp",

			Start: 1,
			End:   65535,

			ConcurrentConnections: 100,
			ConnectionTimeout:     5 * time.Second,
		}
	default:
		return nil
	}
}

const (
	// Address is the IP address and port that was connected to, as a string. If the connection failed it's the address
	// that was attempted, and is absent if the host couldn't be resolved.
	Address goplum.Fact = "chameth.com/goplum/plugins/network#address"

	// ConnectTime is the time.Duration taken to connect, including any DNS lookup. It's absent if the connection failed.
	ConnectTime goplum.Fact = "chameth.com/goplum/plugins/network#connect_time"
)

type ConnectCheck struct {
	Network string
	Address string
}

func (c ConnectCheck) Execute(ctx context.Context) goplum.Result {
	d := net.Dialer{}
	start := time.Now()
	conn, err := d.DialContext(ctx, c.Network, c.Address)
	elapsed := time.Since(start)
	if err != nil {
		result := goplum.FailingResult("unable to connect to %s: %v", c.Address, err)
		if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Addr != nil {
			result.Facts = map[goplum.Fact]any{Address: opErr.Addr.String()}
		}
		return result
	}
	defer conn.Close()

	result := goplum.GoodResult()
	result.Facts = map[goplum.Fact]any{
		Address:     conn.RemoteAddr().String(),
		ConnectTime: elapsed,
	}
	return result
}

func (c ConnectCheck) Validate() error {
	if len(c.Address) == 0 {
		return errors.New("missing required argument: address")
	}

	if err := internal.ValidateNetwork(c.Network); err != nil {
		return err
	}

	_, _, err := net.SplitHostPort(c.Address)
	if err != nil {
		return err
	}

	return nil
}

const (
	// PortsScanned is the number of ports that were checked, as an int64. It's lower than the number configured if the
	// scan didn't complete.
	PortsScanned goplum.Fact = "chameth.com/goplum/plugins/network#ports_scanned"

	// OpenPorts is a comma-separated string of the open ports that were found, including allowed ones. It's empty if all
	// the ports scanned were closed, and absent if none were scanned.
	OpenPorts goplum.Fact = "chameth.com/goplum/plugins/network#open_ports"

	// UnexpectedPorts is like OpenPorts, but without the allowed ports.
	UnexpectedPorts goplum.Fact = "chameth.com/goplum/plugins/network#unexpected_ports"
)

type PortScanCheck struct {
	Network string
	Address string

	Start int
	End   int
	Allow []int

	ConcurrentConnections int           `config:"concurrent_connections"`
	ConnectionTimeout     time.Duration `config:"connection_timeout"`
}

func (c PortScanCheck) Timeout() time.Duration {
	// Allow an extra batch of slack so the final dials can time out on their own before the check is cancelled.
	return c.ConnectionTimeout * time.Duration((c.End-c.Start+c.ConcurrentConnections)/c.ConcurrentConnections+1)
}

func (c PortScanCheck) Execute(ctx context.Context) goplum.Result {
	targets, err := c.resolve(ctx)
	if err != nil && ctx.Err() == nil {
		result := goplum.FailingResult("Unable to scan %s: %v", c.Address, err)
		result.Facts = map[goplum.Fact]any{PortsScanned: int64(0)}
		return result
	}

	var (
		mu      sync.Mutex
		open    []int
		scanned int64
	)

	queue := make(chan int)
	wg := sync.WaitGroup{}
	for range c.ConcurrentConnections {
		wg.Go(
			func() {
				for port := range queue {
					isOpen := c.check(ctx, targets, port)
					if !isOpen && ctx.Err() != nil {
						// The connection may have failed because the scan was cancelled, not because the port is closed.
						continue
					}

					mu.Lock()
					scanned++
					if isOpen {
						open = append(open, port)
					}
					mu.Unlock()
				}
			},
		)
	}

enqueue:
	for p := c.Start; p <= c.End; p++ {
		select {
		case queue <- p:
		case <-ctx.Done():
			break enqueue
		}
	}
	close(queue)
	wg.Wait()

	slices.Sort(open)
	var failures []int
	for _, p := range open {
		if !c.allowed(p) {
			failures = append(failures, p)
		}
	}

	result := goplum.GoodResult()
	if len(failures) > 0 {
		result = goplum.FailingResult("Unexpected open ports: %v", failures)
	} else if err := ctx.Err(); err != nil {
		result = goplum.IndeterminateResult("Port scan did not complete: %v", err)
	}

	result.Facts = map[goplum.Fact]any{PortsScanned: scanned}
	if scanned > 0 {
		result.Facts[OpenPorts] = joinPorts(open)
		result.Facts[UnexpectedPorts] = joinPorts(failures)
	}
	return result
}

func (c PortScanCheck) Validate() error {
	if len(c.Address) == 0 {
		return errors.New("missing required argument: address")
	}

	if _, _, err := net.SplitHostPort(c.Address); err == nil {
		return fmt.Errorf("invalid address %q: must not include a port", c.Address)
	}

	if strings.HasPrefix(c.Address, "[") || strings.HasSuffix(c.Address, "]") {
		return fmt.Errorf("invalid address %q: IPv6 addresses must not be in brackets", c.Address)
	}

	if err := internal.ValidateNetwork(c.Network); err != nil {
		return err
	}

	if c.Start < 1 || c.End > 65535 || c.Start > c.End {
		return errors.New("invalid ports: must satisfy 1 <= start <= end <= 65535")
	}

	if c.ConcurrentConnections <= 0 {
		return errors.New("invalid number of concurrent connections: must be >0")
	}

	if c.ConnectionTimeout <= 0 {
		return errors.New("invalid connection timeout: must be >0")
	}

	return nil
}

// resolve looks up the target's addresses, grouped by family. It returns an error if there aren't any.
func (c PortScanCheck) resolve(ctx context.Context) ([][]netip.Addr, error) {
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, strings.Replace(c.Network, "tcp", "ip", 1), c.Address)
	if err != nil {
		return nil, err
	}

	var v4, v6 []netip.Addr
	for _, addr := range addrs {
		addr = addr.Unmap()

		// Connecting a UDP socket doesn't send anything, but fails if the address can never work, such as when it has an
		// unknown zone. Other errors may be temporary, and mean the ports can't be reached.
		conn, dialErr := (&net.Dialer{}).DialContext(ctx, "udp", netip.AddrPortFrom(addr, uint16(c.Start)).String())
		if dialErr == nil {
			_ = conn.Close()
		} else if errors.Is(dialErr, syscall.EINVAL) {
			err = dialErr
			continue
		}

		if addr.Is4() {
			v4 = append(v4, addr)
		} else {
			v6 = append(v6, addr)
		}
	}

	targets := slices.DeleteFunc([][]netip.Addr{v4, v6}, func(family []netip.Addr) bool { return len(family) == 0 })
	if len(targets) == 0 {
		return nil, cmp.Or(err, errors.New("no usable addresses"))
	}
	return targets, nil
}

// check tries both families at once, so that one that doesn't work can't use up the time needed for the other.
func (c PortScanCheck) check(ctx context.Context, targets [][]netip.Addr, port int) bool {
	ctx, cancel := context.WithTimeout(ctx, c.ConnectionTimeout)
	defer cancel()

	var open atomic.Bool
	wg := sync.WaitGroup{}
	for _, family := range targets {
		wg.Go(
			func() {
				if c.checkFamily(ctx, family, port) {
					open.Store(true)
					cancel()
				}
			},
		)
	}
	wg.Wait()
	return open.Load()
}

func (c PortScanCheck) checkFamily(ctx context.Context, addrs []netip.Addr, port int) bool {
	deadline, _ := ctx.Deadline()
	for i, addr := range addrs {
		// Share out the time that's left, so that an address that doesn't respond leaves some for the others.
		d := net.Dialer{Timeout: time.Until(deadline) / time.Duration(len(addrs)-i)}
		conn, err := d.DialContext(ctx, c.Network, netip.AddrPortFrom(addr, uint16(port)).String())
		if err == nil {
			_ = conn.Close()
			return true
		}
		if ctx.Err() != nil {
			return false
		}
	}
	return false
}

func (c PortScanCheck) allowed(port int) bool {
	return slices.Contains(c.Allow, port)
}

func joinPorts(ports []int) string {
	res := make([]string, len(ports))
	for i, p := range ports {
		res[i] = strconv.Itoa(p)
	}
	return strings.Join(res, ",")
}
