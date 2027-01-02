package snmp

import (
	"context"
	"net"
	"os"
	"runtime"
	"testing"
	"time"

	"chameth.com/goplum"
	"chameth.com/goplum/internal"
	"github.com/gosnmp/gosnmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntCheck_DoesNotLeakSockets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("counting file descriptors requires /proc/self/fd")
	}

	check := IntCheck{
		Agent:     "127.0.0.1",
		Port:      startAgent(t, respondWith(gosnmp.Integer, 42)),
		Community: "public",
		Oid:       []string{".1.3.6.1.2.1.1.3.0"},
		AtLeast:   new(int64(0)),
		AtMost:    new(int64(100)),
	}

	before := openFds(t)
	for range 20 {
		result := check.Execute(context.Background())
		require.Equal(t, goplum.StateGood, result.State, result.Detail)
	}
	assert.Equal(t, before, openFds(t))
}

func TestIntCheck_HonoursContext(t *testing.T) {
	check := IntCheck{
		Agent:     "127.0.0.1",
		Port:      startAgent(t, nil),
		Community: "public",
		Oid:       []string{".1.3.6.1.2.1.1.3.0"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	result := check.Execute(ctx)
	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestIntCheck_FailsOnNonNumericValues(t *testing.T) {
	tests := map[string]gosnmp.Asn1BER{
		"no such object":   gosnmp.NoSuchObject,
		"no such instance": gosnmp.NoSuchInstance,
		"null":             gosnmp.Null,
	}

	for name, berType := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				check := IntCheck{
					Agent:     "127.0.0.1",
					Port:      startAgent(t, respondWith(berType, nil)),
					Community: "public",
					Oid:       []string{".1.3.6.1.2.1.1.3.0"},
					AtLeast:   new(int64(0)),
					AtMost:    new(int64(100)),
				}

				result := check.Execute(context.Background())
				assert.Equal(t, goplum.StateFailing, result.State, result.Detail)
			},
		)
	}
}

func TestStringCheck_MatchesOctetStringContent(t *testing.T) {
	tests := map[string]struct {
		content         string
		contentExpected bool
		want            goplum.CheckState
	}{
		"expected and present":   {content: "world", contentExpected: true, want: goplum.StateGood},
		"expected and absent":    {content: "absent", contentExpected: true, want: goplum.StateFailing},
		"unexpected and present": {content: "world", contentExpected: false, want: goplum.StateFailing},
		"unexpected and absent":  {content: "absent", contentExpected: false, want: goplum.StateGood},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				check := StringCheck{
					Agent:           "127.0.0.1",
					Port:            startAgent(t, respondWith(gosnmp.OctetString, "hello world")),
					Community:       "public",
					Oid:             []string{".1.3.6.1.2.1.1.1.0"},
					Content:         tt.content,
					ContentExpected: tt.contentExpected,
				}

				result := check.Execute(context.Background())
				assert.Equal(t, tt.want, result.State, result.Detail)
			},
		)
	}
}

func TestStringCheck_FailsOnNonStringValues(t *testing.T) {
	check := StringCheck{
		Agent:           "127.0.0.1",
		Port:            startAgent(t, respondWith(gosnmp.NoSuchObject, nil)),
		Community:       "public",
		Oid:             []string{".1.3.6.1.2.1.1.1.0"},
		Content:         "world",
		ContentExpected: false,
	}

	result := check.Execute(context.Background())
	assert.Equal(t, goplum.StateFailing, result.State, result.Detail)
}

func respondWith(berType gosnmp.Asn1BER, value any) func(*gosnmp.SnmpPDU) {
	return func(variable *gosnmp.SnmpPDU) {
		variable.Type = berType
		variable.Value = value
	}
}

// startAgent listens on a local UDP port and, if respond is non-nil, answers every Get after passing each variable
// through it.
func startAgent(t *testing.T, respond func(*gosnmp.SnmpPDU)) int {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	go func() {
		buf := make([]byte, 65535)
		decoder := &gosnmp.GoSNMP{Version: gosnmp.Version2c}
		for {
			n, addr, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if respond == nil {
				continue
			}

			request, err := decoder.SnmpDecodePacket(buf[:n])
			if err != nil {
				continue
			}

			request.PDUType = gosnmp.GetResponse
			for i := range request.Variables {
				respond(&request.Variables[i])
			}

			out, err := request.MarshalMsg()
			if err != nil {
				continue
			}
			_, _ = conn.WriteToUDP(out, addr)
		}
	}()

	return conn.LocalAddr().(*net.UDPAddr).Port
}

func openFds(t *testing.T) int {
	entries, err := os.ReadDir("/proc/self/fd")
	require.NoError(t, err)
	return len(entries)
}

func TestChecks_ReportValues(t *testing.T) {
	tests := map[string]struct {
		berType gosnmp.Asn1BER
		value   any
		want    any
	}{
		"integer":     {berType: gosnmp.Integer, value: 42, want: int64(42)},
		"big counter": {berType: gosnmp.Counter64, value: uint64(1 << 63), want: float64(1 << 63)},
		"string":      {berType: gosnmp.OctetString, value: "hello", want: "hello"},
		"binary":      {berType: gosnmp.OctetString, value: "\xff\xfe"},
		"missing":     {berType: gosnmp.NoSuchObject},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				base := BaseCheck{
					Agent:     "127.0.0.1",
					Port:      startAgent(t, respondWith(tt.berType, tt.value)),
					Community: "public",
					Oid:       []string{".1.3.6.1.2.1.1.3.0"},
				}

				for _, check := range []goplum.Check{
					IntCheck{BaseCheck: base},
					StringCheck{BaseCheck: base},
				} {
					facts := check.Execute(t.Context()).Facts
					assert.IsType(t, time.Duration(0), facts[goplum.ResponseTime])
					assert.Equal(t, tt.want, facts[Value])
					if tt.want == nil {
						assert.NotContains(t, facts, Value)
					}
				}
			},
		)
	}
}

func TestIntCheck_ReportsEveryValueOnFailure(t *testing.T) {
	check := IntCheck{
		Agent:     "127.0.0.1",
		Port:      startAgent(t, respondWith(gosnmp.Integer, 42)),
		Community: "public",
		Oid:       []string{".1.3.6.1.2.1.1.3.0", ".1.3.6.1.2.1.1.7.0"},
		AtLeast:   new(int64(100)),
		AtMost:    new(int64(200)),
	}

	result := check.Execute(t.Context())

	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Equal(t, int64(42), result.Facts[Value+".1.3.6.1.2.1.1.3.0"])
	assert.Equal(t, int64(42), result.Facts[Value+".1.3.6.1.2.1.1.7.0"])
	assert.NotContains(t, result.Facts, Value)
}

func TestIntCheck_ValidatesBounds(t *testing.T) {
	tests := map[string]struct {
		atLeast *int64
		atMost  *int64
		valid   bool
	}{
		"none":     {nil, nil, true},
		"lower":    {new(int64(5)), nil, true},
		"upper":    {nil, new(int64(-5)), true},
		"equal":    {new(int64(0)), new(int64(0)), true},
		"inverted": {new(int64(1)), new(int64(0)), false},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				check := Plugin{}.Check("int").(IntCheck)
				check.Agent = "192.0.2.1"
				check.Oid = []string{".1.3"}
				check.AtLeast, check.AtMost = tt.atLeast, tt.atMost

				if tt.valid {
					require.NoError(t, check.Validate())
				} else {
					require.EqualError(t, check.Validate(), "at_least must not be greater than at_most")
				}
			},
		)
	}
}

func TestIntCheck_OmittedBoundsAreNotSettings(t *testing.T) {
	check := Plugin{}.Check("int").(IntCheck)
	check.AtMost = new(int64(0))

	settings := internal.FlattenSettings(check)
	assert.NotContains(t, settings, "at_least")
	assert.Equal(t, int64(0), settings["at_most"])
}
