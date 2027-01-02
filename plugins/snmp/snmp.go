package snmp

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"chameth.com/goplum"
	"github.com/gosnmp/gosnmp"
)

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	return nil
}

func (p Plugin) Check(kind string) goplum.Check {
	switch kind {
	case "string":
		return StringCheck{
			Community:       "public",
			Port:            161,
			ContentExpected: true,
		}
	case "int":
		return IntCheck{
			Community: "public",
			Port:      161,
		}
	default:
		return nil
	}
}

type BaseCheck struct {
	Agent     string
	Port      int
	Community string `redact:"true"`
	Oid       []string
}

func (b BaseCheck) Validate() error {
	if len(b.Agent) == 0 {
		return errors.New("missing required argument: agent")
	}

	if b.Port <= 0 || b.Port > 65535 {
		return errors.New("invalid argument: port")
	}

	if len(b.Community) == 0 {
		return errors.New("missing required argument: community")
	}

	if len(b.Oid) == 0 {
		return errors.New("missing required argument: oid")
	}

	return nil
}

// Value is the value of the OID: a string for strings, an int64 for numbers, or a float64 for numbers too big for an
// int64. If the check has several OIDs there's a fact for each, with its OID appended (e.g. "value.1.3.6.1.2.1.1.3.0").
// It's absent if the agent didn't return a value, or returned binary data.
const Value goplum.Fact = "chameth.com/goplum/plugins/snmp#value"

func (b BaseCheck) retrieve(ctx context.Context, facts map[goplum.Fact]any) (*gosnmp.SnmpPacket, error) {
	client := &gosnmp.GoSNMP{
		Context:            ctx,
		Target:             b.Agent,
		Port:               uint16(b.Port),
		Transport:          "udp",
		Community:          b.Community,
		Version:            gosnmp.Version2c,
		Timeout:            time.Duration(5) * time.Second,
		Retries:            3,
		ExponentialTimeout: true,
		MaxOids:            gosnmp.MaxOids,
	}

	if err := client.Connect(); err != nil {
		return nil, err
	}
	defer client.Conn.Close()

	start := time.Now()
	packet, err := client.Get(b.Oid)
	if err != nil {
		return nil, err
	}

	facts[goplum.ResponseTime] = time.Since(start)
	for _, variable := range packet.Variables {
		if value, ok := factValue(variable); ok {
			name := Value
			if len(b.Oid) > 1 {
				name += goplum.Fact("." + strings.TrimPrefix(variable.Name, "."))
			}
			facts[name] = value
		}
	}
	return packet, nil
}

func factValue(variable gosnmp.SnmpPDU) (any, bool) {
	if value, ok := octetString(variable); ok {
		return value, utf8.ValidString(value)
	}
	if !isNumeric(variable.Type) {
		return nil, false
	}

	value := gosnmp.ToBigInt(variable.Value)
	if value.IsInt64() {
		return value.Int64(), true
	}
	f, _ := new(big.Float).SetInt(value).Float64()
	return f, true
}

type StringCheck struct {
	BaseCheck       `config:",squash"`
	Content         string
	ContentExpected bool `config:"content_expected"`
}

func (s StringCheck) Execute(ctx context.Context) goplum.Result {
	facts := make(map[goplum.Fact]any)
	result := s.execute(ctx, facts)
	result.Facts = facts
	return result
}

func (s StringCheck) execute(ctx context.Context, facts map[goplum.Fact]any) goplum.Result {
	packet, err := s.BaseCheck.retrieve(ctx, facts)
	if err != nil {
		return goplum.FailingResult("SNMP failed: %v", err)
	}

	for i := range packet.Variables {
		variable := packet.Variables[i]
		value, ok := octetString(variable)
		if ok {
			found := strings.Contains(value, s.Content)
			if found && !s.ContentExpected {
				return goplum.FailingResult("OID %s contained content %s", variable.Name, s.Content)
			} else if !found && s.ContentExpected {
				return goplum.FailingResult("OID %s did not contain content %s", variable.Name, s.Content)
			}
		} else {
			return goplum.FailingResult("OID did not return a string: %s", variable.Name)
		}
	}

	return goplum.GoodResult()
}

func octetString(variable gosnmp.SnmpPDU) (string, bool) {
	if variable.Type != gosnmp.OctetString {
		return "", false
	}

	switch value := variable.Value.(type) {
	case []byte:
		return string(value), true
	case string:
		return value, true
	default:
		return "", false
	}
}

type IntCheck struct {
	BaseCheck `config:",squash"`
	AtLeast   *int64 `config:"at_least"`
	AtMost    *int64 `config:"at_most"`
}

func (c IntCheck) Execute(ctx context.Context) goplum.Result {
	facts := make(map[goplum.Fact]any)
	result := c.execute(ctx, facts)
	result.Facts = facts
	return result
}

func (c IntCheck) Validate() error {
	if err := c.BaseCheck.Validate(); err != nil {
		return err
	}
	if c.AtLeast != nil && c.AtMost != nil && *c.AtLeast > *c.AtMost {
		return errors.New("at_least must not be greater than at_most")
	}
	return nil
}

func (c IntCheck) execute(ctx context.Context, facts map[goplum.Fact]any) goplum.Result {
	packet, err := c.BaseCheck.retrieve(ctx, facts)
	if err != nil {
		return goplum.FailingResult("SNMP failed: %v", err)
	}

	for i := range packet.Variables {
		variable := packet.Variables[i]
		if !isNumeric(variable.Type) {
			return goplum.FailingResult("OID did not return a number: %s (%s)", variable.Name, variable.Type)
		}

		val := gosnmp.ToBigInt(variable.Value)
		if c.AtLeast != nil && val.Cmp(big.NewInt(*c.AtLeast)) < 0 {
			return goplum.FailingResult("OID %s returned %d, must be at least %d", variable.Name, val, *c.AtLeast)
		} else if c.AtMost != nil && val.Cmp(big.NewInt(*c.AtMost)) > 0 {
			return goplum.FailingResult("OID %s returned %d, must be at most %d", variable.Name, val, *c.AtMost)
		}
	}

	return goplum.GoodResult()
}

func isNumeric(t gosnmp.Asn1BER) bool {
	switch t {
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Counter64, gosnmp.Gauge32, gosnmp.TimeTicks, gosnmp.Uinteger32:
		return true
	default:
		return false
	}
}
