package goplum

import (
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDescribeResult(t *testing.T) {
	type values = map[string]any
	const original = "original detail"

	tests := map[string]struct {
		message  string
		failures []map[string]any
		expected string
	}{
		"no message":     {"", []map[string]any{{"value": 1.0}}, original},
		"common":         {"{name} ({type}): {detail}", nil, "my check (debug.random): original detail"},
		"fixed text":     {"it broke", nil, "it broke"},
		"other braces":   {"{} {a b} {", nil, "{} {a b} {"},
		"missing values": {"it has {value}", nil, "it has {value}"},
		"unknown value":  {"{devise}", []map[string]any{{"device": "sda"}}, "{devise}"},
		"one failure lacks a value": {
			"{device}", []map[string]any{{"device": "sda"}, {"value": 1.0}}, "sda; {device}",
		},
		"values": {
			"{device} has {value}% free, minimum {at_least}%",
			[]map[string]any{{"device": "/dev/vda2", "value": 9.47486316144663, "at_least": 15.0}},
			"/dev/vda2 has 9.47% free, minimum 15%",
		},
		"common values win": {
			"{name}", []map[string]any{{"name": "nginx.service"}}, "my check",
		},
		"values aren't expanded again": {"{device}", []map[string]any{{"device": "{name}"}}, "{name}"},
		"several": {
			"{device}: {value}",
			[]map[string]any{{"device": "a", "value": 1.0}, {"device": "b", "value": 2.0}},
			"a: 1; b: 2",
		},
		"repeats are merged": {"{name} failed", []map[string]any{{"value": 1.0}, {"value": 2.0}}, "my check failed"},
		"many": {
			"{value}",
			[]map[string]any{{"value": 1}, {"value": 2}, {"value": 3}, {"value": 4}, {"value": 5}, {"value": 6}, {"value": 7}},
			"1; 2; 3; 4; 5 and 2 more",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				check := &ScheduledCheck{
					Name:   "my check",
					Type:   "debug.random",
					Config: &CheckSettings{Message: tt.message},
				}

				result := FailingResult(original)
				result.Failures = tt.failures
				assert.Equal(t, tt.expected, describeResult(check, &result))
				assert.Equal(t, original, result.Detail)
			},
		)
	}
}

func TestDescribeResult_OnlyChangesFailures(t *testing.T) {
	check := &ScheduledCheck{Name: "c", Config: &CheckSettings{Message: "it broke"}}

	good := GoodResult()
	assert.Empty(t, describeResult(check, &good))

	indeterminate := IndeterminateResult("not sure")
	assert.Equal(t, "not sure", describeResult(check, &indeterminate))
}

func TestFormatValue(t *testing.T) {
	tests := map[string]struct {
		value    any
		expected string
	}{
		"string":        {"sda", "sda"},
		"rounded float": {9.47486316144663, "9.47"},
		"whole float":   {15.0, "15"},
		"large float":   {123456789.0, "123456789"},
		"nan":           {math.NaN(), "NaN"},
		"int":           {502, "502"},
		"big int":       {big.NewInt(7200), "7200"},
		"duration":      {90*time.Second + 400*time.Millisecond, "1m30s"},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				assert.Equal(t, tt.expected, formatValue(tt.value))
			},
		)
	}
}
