package internal

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeSettings_Durations(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		want    time.Duration
		wantErr string
	}{
		{name: "duration", value: 30 * time.Second, want: 30 * time.Second},
		{name: "integer zero", value: 0, want: 0},
		{name: "float zero", value: 0.0, want: 0},
		{name: "integer without units", value: 30, wantErr: "expected a duration with units, such as 30s, got 30"},
		{name: "float without units", value: 0.5, wantErr: "expected a duration with units, such as 30s, got 0.5"},
	}

	for _, tt := range tests {
		t.Run(
			tt.name,
			func(t *testing.T) {
				dst := struct {
					Interval time.Duration `config:"interval"`
				}{Interval: time.Hour}

				err := DecodeSettings(&map[string]any{"interval": tt.value}, &dst)

				if tt.wantErr != "" {
					assert.ErrorContains(t, err, tt.wantErr)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tt.want, dst.Interval)
			},
		)
	}
}

func TestDecodeSettings_Conversions(t *testing.T) {
	tests := map[string]struct {
		settings map[string]any
		wantErr  string
	}{
		"duration as integer": {
			map[string]any{"int": time.Hour},
			"expected a number, got the duration 1h0m0s",
		},
		"duration as optional number": {
			map[string]any{"float": time.Hour},
			"expected a number, got the duration 1h0m0s",
		},
		"duration as string": {
			map[string]any{"text": time.Hour},
			"expected a quoted string, got the duration 1h0m0s",
		},
		"boolean as string": {
			map[string]any{"text": true},
			"expected a quoted string, got the boolean true",
		},
		"boolean in list": {
			map[string]any{
				"list": []any{false},
			},
			"expected a quoted string, got the boolean false",
		},
		"boolean as list": {
			map[string]any{"list": true},
			"expected a quoted string, got the boolean true",
		},
		"numbers as strings": {
			map[string]any{
				"text": 5,
				"list": []any{1.5},
			},
			"",
		},
		"numbers as numbers": {
			map[string]any{"int": 5, "float": 3},
			"",
		},
		"single value as list": {
			map[string]any{"list": "a"},
			"",
		},
		"empty list": {
			map[string]any{"list": []any(nil)},
			"",
		},
		"booleans": {
			map[string]any{"bool": true},
			"",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				var dst struct {
					Int   int64
					Float *float64
					Text  string
					List  []string
					Bool  bool
				}
				err := DecodeSettings(&tt.settings, &dst)
				if tt.wantErr == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, tt.wantErr)
				}
			},
		)
	}
}

func TestDecodeSettings_UnknownKeys(t *testing.T) {
	type credentials struct {
		Username string
	}
	type check struct {
		Url  string
		Auth credentials
	}
	type common struct {
		Interval time.Duration
	}

	tests := map[string]struct {
		settings map[string]any
		unknown  string
	}{
		"all known": {
			settings: map[string]any{
				"url":      "a",
				"interval": time.Hour,
				"auth":     map[string]any{"username": "b"},
			},
		},
		"different case": {
			settings: map[string]any{
				"AUTH": map[string]any{"USERNAME": "b"},
			},
		},
		"unknown": {
			map[string]any{"url": "a", "typo": 1},
			"typo",
		},
		"unknown block": {
			map[string]any{
				"typo": map[string]any{"username": "b"},
			},
			"typo",
		},
		"nested": {
			map[string]any{
				"auth": map[string]any{"username": "b", "pasword": "c"},
			},
			"pasword",
		},
		"nested in block with different case": {
			map[string]any{
				"AUTH": map[string]any{"pasword": "c"},
			},
			"pasword",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				err := DecodeSettings(&tt.settings, &check{}, &common{})
				if tt.unknown == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "unknown configuration key: ")
					require.ErrorContains(t, err, tt.unknown)
				}
			},
		)
	}
}

func TestFlattenSettings(t *testing.T) {
	type Base struct {
		Url string
	}
	type settings struct {
		Base    `config:",squash"`
		AtLeast *float64 `config:"at_least"`
		AtMost  *float64 `config:"at_most"`
		Auth    struct {
			Username string
		}
		hidden string
	}

	src := settings{
		Url:     "a",
		AtLeast: new(1.5),
		hidden:  "b",
	}
	src.Auth.Username = "c"
	expected := map[string]any{"url": "a", "at_least": 1.5, "auth.username": "c"}

	assert.Equal(t, expected, FlattenSettings(src))
	assert.Equal(t, expected, FlattenSettings(&src))
	assert.Empty(t, FlattenSettings(nil))
}
