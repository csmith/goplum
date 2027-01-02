package network

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPortScanCheck_SinglePortOpen(t *testing.T) {
	port := listenRange(t, 1)

	result := executeWithGuard(t, context.Background(), portScan(port, port))

	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Equal(t, fmt.Sprintf("Unexpected open ports: [%d]", port), result.Detail)
}

func TestPortScanCheck_AllPortsOpen(t *testing.T) {
	start := listenRange(t, 3)

	result := executeWithGuard(t, context.Background(), portScan(start, start+2))

	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Equal(t, fmt.Sprintf("Unexpected open ports: [%d %d %d]", start, start+1, start+2), result.Detail)
}

func TestPortScanCheck_AllowedPortsOpen(t *testing.T) {
	start := listenRange(t, 3)
	check := portScan(start, start+2)
	check.Allow = []int{start, start + 1, start + 2}

	result := executeWithGuard(t, context.Background(), check)

	assert.Equal(t, goplum.StateGood, result.State)
}

func TestPortScanCheck_CancelledContext(t *testing.T) {
	port := listenRange(t, 1)
	check := portScan(port, port)
	check.Allow = []int{port}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result := executeWithGuard(t, ctx, check)

	assert.Equal(t, goplum.StateIndeterminate, result.State)
}

func TestPortScanCheck_TimeoutCoversRangesSmallerThanConcurrency(t *testing.T) {
	check := portScan(1000, 1000)
	check.ConcurrentConnections = 100

	assert.GreaterOrEqual(t, check.Timeout(), check.ConnectionTimeout)
}

func TestPortScanCheck_ValidateRejectsZeroConnectionTimeout(t *testing.T) {
	check := portScan(1, 10)
	check.ConnectionTimeout = 0

	assert.Error(t, check.Validate())
}

func portScan(start, end int) PortScanCheck {
	return PortScanCheck{
		Network:               "tcp",
		Address:               "127.0.0.1",
		Start:                 start,
		End:                   end,
		ConcurrentConnections: 2,
		ConnectionTimeout:     time.Second,
	}
}

func executeWithGuard(t *testing.T, ctx context.Context, check PortScanCheck) goplum.Result {
	t.Helper()
	require.NoError(t, check.Validate())

	done := make(chan goplum.Result, 1)
	go func() {
		done <- check.Execute(ctx)
	}()

	select {
	case result := <-done:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("port scan did not finish")
		return goplum.Result{}
	}
}

// listenRange opens listeners on count consecutive local ports and returns the first port.
func listenRange(t *testing.T, count int) int {
	t.Helper()
	for range 20 {
		base, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		listeners := []net.Listener{base}
		start := base.Addr().(*net.TCPAddr).Port

		for p := start + 1; p < start+count && p <= 65535; p++ {
			l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
			if err != nil {
				break
			}
			listeners = append(listeners, l)
		}

		if len(listeners) == count {
			t.Cleanup(
				func() {
					for _, l := range listeners {
						_ = l.Close()
					}
				},
			)
			return start
		}

		for _, l := range listeners {
			_ = l.Close()
		}
	}
	t.Skip("unable to find a range of free consecutive ports")
	return 0
}

func TestConnectCheck_ValidateNetwork(t *testing.T) {
	tests := []struct {
		network string
		valid   bool
	}{
		{"tcp", true},
		{"tcp4", true},
		{"tcp6", true},
		{"udp", false},
		{"udp6", false},
		{"tpc", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(
			tt.network,
			func(t *testing.T) {
				check := ConnectCheck{Network: tt.network, Address: "127.0.0.1:80"}
				if tt.valid {
					require.NoError(t, check.Validate())
				} else {
					require.Error(t, check.Validate())
				}
			},
		)
	}
}

func TestPortScanCheck_ValidateNetwork(t *testing.T) {
	tests := []struct {
		network string
		valid   bool
	}{
		{"tcp", true},
		{"tcp4", true},
		{"tcp6", true},
		{"udp", false},
		{"udp4", false},
		{"tpc", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(
			tt.network,
			func(t *testing.T) {
				check := portScan(1, 10)
				check.Network = tt.network
				if tt.valid {
					require.NoError(t, check.Validate())
				} else {
					require.Error(t, check.Validate())
				}
			},
		)
	}
}

func TestPortScanCheck_ValidateAddress(t *testing.T) {
	tests := []struct {
		address string
		valid   bool
	}{
		{"example.com:22", false},
		{"127.0.0.1:22", false},
		{"[::1]:22", false},
		{"example.com", true},
		{"127.0.0.1", true},
		{"::1", true},
	}
	for _, tt := range tests {
		t.Run(
			tt.address,
			func(t *testing.T) {
				check := portScan(1, 10)
				check.Address = tt.address
				if tt.valid {
					require.NoError(t, check.Validate())
				} else {
					require.ErrorContains(t, check.Validate(), "must not include a port")
				}
			},
		)
	}
}

func TestPortScanCheck_ValidateRejectsBracketedAddress(t *testing.T) {
	for _, address := range []string{"[::1]", "[::1", "::1]"} {
		t.Run(
			address,
			func(t *testing.T) {
				check := portScan(1, 10)
				check.Address = address
				require.ErrorContains(t, check.Validate(), "must not be in brackets")
			},
		)
	}
}

func TestPlugin_DefaultNetworkIsValid(t *testing.T) {
	connect := Plugin{}.Check("connect").(ConnectCheck)
	connect.Address = "127.0.0.1:80"
	require.NoError(t, connect.Validate())

	scan := Plugin{}.Check("portscan").(PortScanCheck)
	scan.Address = "127.0.0.1"
	require.NoError(t, scan.Validate())
}

func TestConnectCheck_Facts(t *testing.T) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(listenRange(t, 1)))

	result := ConnectCheck{Network: "tcp", Address: address}.Execute(t.Context())
	assert.Equal(t, goplum.StateGood, result.State, result.Detail)
	assert.Equal(t, address, result.Facts[Address])
	assert.IsType(t, time.Duration(0), result.Facts[ConnectTime])

	// Nothing can listen on port 0.
	result = ConnectCheck{Network: "tcp", Address: "127.0.0.1:0"}.Execute(t.Context())
	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Equal(t, map[goplum.Fact]any{Address: "127.0.0.1:0"}, result.Facts)
}

func TestPortScanCheck_FailsWithoutUsableAddress(t *testing.T) {
	tests := map[string]struct {
		network string
		address string
	}{
		"unresolvable name":    {"tcp", "goplum.invalid"},
		"malformed name":       {"tcp", "not a host"},
		"no address in family": {"tcp6", "127.0.0.1"},
		"IPv6 address as IPv4": {"tcp4", "::1"},
		"unknown zone":         {"tcp", "fe80::1%nonexistent"},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				check := portScan(1, 1024)
				check.Network = tt.network
				check.Address = tt.address

				result := executeWithGuard(t, t.Context(), check)
				assert.Equal(t, goplum.StateFailing, result.State)
				assert.Contains(t, result.Detail, "Unable to scan "+tt.address+": ")
				assert.Equal(t, map[goplum.Fact]any{PortsScanned: int64(0)}, result.Facts)
			},
		)
	}
}

func TestPortScanCheck_ClosedPortsPass(t *testing.T) {
	// Port 1 is privileged and long obsolete, so nothing should be listening on it.
	result := executeWithGuard(t, t.Context(), portScan(1, 1))
	assert.Equal(t, goplum.StateGood, result.State, result.Detail)
	assert.Equal(t, int64(1), result.Facts[PortsScanned])
}

func TestPortScanCheck_TriesEveryAddress(t *testing.T) {
	port := listenRange(t, 1)
	closed, open := netip.MustParseAddr("127.0.0.2"), netip.MustParseAddr("127.0.0.1")
	check := portScan(port, port)

	assert.True(
		t,
		check.check(
			t.Context(),
			[][]netip.Addr{
				{closed, open},
			},
			port,
		),
	)
	assert.True(
		t,
		check.check(
			t.Context(),
			[][]netip.Addr{
				{open},
				{netip.IPv6Loopback()},
			},
			port,
		),
	)
	assert.False(
		t,
		check.check(
			t.Context(),
			[][]netip.Addr{
				{closed},
			},
			port,
		),
	)
}

func TestPortScanCheck_Facts(t *testing.T) {
	start := listenRange(t, 3)
	check := portScan(start, start+2)
	check.Allow = []int{start + 1}

	result := executeWithGuard(t, t.Context(), check)
	assert.Equal(
		t,
		map[goplum.Fact]any{
			PortsScanned:    int64(3),
			OpenPorts:       fmt.Sprintf("%d,%d,%d", start, start+1, start+2),
			UnexpectedPorts: fmt.Sprintf("%d,%d", start, start+2),
		},
		result.Facts,
	)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result = executeWithGuard(t, ctx, check)
	assert.Equal(t, map[goplum.Fact]any{PortsScanned: int64(0)}, result.Facts)
}
