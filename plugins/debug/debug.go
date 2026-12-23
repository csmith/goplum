package debug

import (
	"context"
	"log/slog"
	"math/rand"

	"chameth.com/goplum"
)

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	switch kind {
	case "sysout":
		return SysOutAlert{}
	default:
		return nil
	}
}

func (p Plugin) Check(kind string) goplum.Check {
	switch kind {
	case "random":
		return RandomCheck{PercentGood: 0.5}
	default:
		return nil
	}
}

// Value is the random number that was generated, as a float64.
const Value goplum.Fact = "chameth.com/goplum/plugins/debug#value"

type RandomCheck struct {
	PercentGood float64 `config:"percent_good"`
}

func (t RandomCheck) Execute(_ context.Context) goplum.Result {
	r := rand.Float64()
	result := goplum.GoodResult()
	if r > t.PercentGood {
		result = goplum.FailingResult("Random value %f greater than percent_good %f", r, t.PercentGood)
	}
	result.Facts = map[goplum.Fact]any{Value: r}
	return result
}

type SysOutAlert struct {
}

func (s SysOutAlert) Send(details goplum.AlertDetails) error {
	slog.Info("Debug alert", "text", details.TextWithLink(0))
	return nil
}
