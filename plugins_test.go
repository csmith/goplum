package goplum

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type RedactCredentials struct {
	Username string
	Password string `redact:"true"`
}

type RedactBase struct {
	Url  string `redact:"url"`
	Auth RedactCredentials
}

type redactCheck struct {
	RedactBase `config:",squash"`
	Token      string        `redact:"true"`
	Arguments  []string      `redact:"true"`
	Interval   time.Duration `redact:"true"`
	Optional   string        `redact:"true"`
	Plain      []string

	state string
}

func (redactCheck) Execute(context.Context) Result {
	return GoodResult()
}

func TestRedact_ReplacesTaggedFields(t *testing.T) {
	res := redact(
		redactCheck{
			Token:     "token",
			Arguments: []string{"--password", "hunter2"},
			Interval:  time.Minute,
			Plain:     []string{"a", "b"},
		},
	).(redactCheck)
	assert.Equal(t, "[redacted]", res.Token)
	assert.Equal(t, []string{"[redacted]", "[redacted]"}, res.Arguments)
	assert.Zero(t, res.Interval)
	assert.Empty(t, res.Optional)
	assert.Equal(t, []string{"a", "b"}, res.Plain)
}

func TestRedact_RecursesIntoStructs(t *testing.T) {
	res := redact(
		redactCheck{
			Url: "https://example.com/",
			Auth: RedactCredentials{
				Username: "user",
				Password: "pass",
			},
		},
	).(redactCheck)
	assert.Equal(t, "https://example.com/", res.Url)
	assert.Equal(t, "user", res.Auth.Username)
	assert.Equal(t, "[redacted]", res.Auth.Password)
}

func TestRedact_DoesNotModifyOriginal(t *testing.T) {
	check := &redactCheck{
		Token:     "token",
		Arguments: []string{"secret"},
	}

	res := redact(check).(redactCheck)
	assert.Equal(t, "[redacted]", res.Token)
	assert.Equal(t, "token", check.Token)
	assert.Equal(t, []string{"secret"}, check.Arguments)
}

func TestRedact_OmitsUnexportedFields(t *testing.T) {
	res := redact(redactCheck{state: "internal"}).(redactCheck)
	assert.Empty(t, res.state)
}

func TestRedact_ReturnsNonStructsUnchanged(t *testing.T) {
	assert.Equal(t, "value", redact("value"))
	assert.Nil(t, redact(nil))

	var check *redactCheck
	assert.Equal(t, check, redact(check))
}

func TestRedact_RemovesPasswordsFromUrls(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"no credentials", "https://example.com/path?q=1", "https://example.com/path?q=1"},
		{"username only", "https://user@example.com/", "https://user@example.com/"},
		{"username and password", "https://user:hunter2@example.com/", "https://user:xxxxx@example.com/"},
		{"unparseable", "https://user:hunter2@example.com:port/", "[redacted]"},
		{"empty", "", ""},
	}

	for _, tt := range tests {
		t.Run(
			tt.name,
			func(t *testing.T) {
				res := redact(redactCheck{Url: tt.url}).(redactCheck)
				assert.Equal(t, tt.want, res.Url)
			},
		)
	}
}

func TestAlertDetails_TextWithLink(t *testing.T) {
	const link = "https://example.com/runbook"
	const warning = "[GROUP ALERT LIMIT REACHED: web]"
	longWarning := strings.Repeat("w", 180)

	tests := map[string]struct {
		text     string
		link     string
		warning  string
		limit    int
		expected string
	}{
		"no link": {
			text:     "alert",
			expected: "alert",
		},
		"with link": {
			text:     "alert",
			link:     link,
			expected: "alert\n" + link,
		},
		"limit not reached": {
			text:     "alert",
			link:     link,
			limit:    1000,
			expected: "alert\n" + link,
		},
		"exactly at limit": {
			text:     strings.Repeat("a", 172),
			link:     link,
			limit:    200,
			expected: strings.Repeat("a", 172) + "\n" + link,
		},
		"text shortened to keep link": {
			text:     strings.Repeat("a", 173),
			link:     link,
			limit:    200,
			expected: strings.Repeat("a", 171) + "…\n" + link,
		},
		"limit without link": {
			text:     strings.Repeat("a", 201),
			limit:    200,
			expected: strings.Repeat("a", 199) + "…",
		},
		"link omitted when it would leave too little text": {
			text:     strings.Repeat("a", 300),
			link:     link,
			limit:    120,
			expected: strings.Repeat("a", 119) + "…",
		},
		"warning within limit": {
			text:     "alert " + warning,
			warning:  warning,
			limit:    200,
			expected: "alert " + warning,
		},
		"text shortened to keep warning": {
			text:     strings.Repeat("a", 300) + " " + warning,
			warning:  warning,
			limit:    200,
			expected: strings.Repeat("a", 166) + "… " + warning,
		},
		"text shortened to keep warning and link": {
			text:     strings.Repeat("a", 300) + " " + warning,
			link:     link,
			warning:  warning,
			limit:    200,
			expected: strings.Repeat("a", 138) + "… " + warning + "\n" + link,
		},
		"compact warning when names don't fit": {
			text:     strings.Repeat("a", 300) + " " + longWarning,
			warning:  longWarning,
			limit:    200,
			expected: strings.Repeat("a", 171) + "… [GROUP ALERT LIMIT REACHED]",
		},
		"compact warning with link": {
			text:     strings.Repeat("a", 300) + " " + longWarning,
			link:     link,
			warning:  longWarning,
			limit:    200,
			expected: strings.Repeat("a", 143) + "… [GROUP ALERT LIMIT REACHED]\n" + link,
		},
		"link omitted to keep whole warning": {
			text:     strings.Repeat("a", 300) + " " + longWarning[:150],
			link:     link,
			warning:  longWarning[:150],
			limit:    200,
			expected: strings.Repeat("a", 48) + "… " + longWarning[:150],
		},
		"link omitted when text and warning only fit without it": {
			text:     "alert " + longWarning,
			link:     link,
			warning:  longWarning,
			limit:    200,
			expected: "alert " + longWarning,
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				details := AlertDetails{Text: tt.text, Link: tt.link, Warning: tt.warning}
				assert.Equal(t, tt.expected, details.TextWithLink(tt.limit))
			},
		)
	}
}

func TestResult_MarshalsNonFiniteFactsAsStrings(t *testing.T) {
	result := Result{
		Facts: map[Fact]any{
			"nan":      math.NaN(),
			"inf":      math.Inf(1),
			"float":    1.5,
			"duration": time.Second,
		},
	}

	b, err := json.Marshal(AlertDetails{LastResult: &result})
	require.NoError(t, err)

	var decoded struct {
		LastResult struct {
			Facts map[string]any `json:"facts"`
		} `json:"last_result"`
	}
	require.NoError(t, json.Unmarshal(b, &decoded))
	assert.Equal(
		t,
		map[string]any{"nan": "NaN", "inf": "+Inf", "float": 1.5, "duration": 1e9},
		decoded.LastResult.Facts,
	)
	assert.IsType(t, float64(0), result.Facts["nan"], "marshalling shouldn't modify the result")
}

func TestExpandMessage(t *testing.T) {
	facts := map[Fact]any{
		ResponseTime:                      1234567 * time.Microsecond,
		"example.com/plugin#token":        "from fact",
		"example.com/plugin#value":        94.51234,
		"example.com/plugin#label.host":   "db{value}",
		"example.com/plugin#value.1.3.6":  int64(42),
		"example.com/plugin#not_a_number": math.NaN(),
	}

	check := &ScheduledCheck{
		Name: "{type}",
		Type: "test.check",
		Config: &CheckSettings{
			FailingThreshold: 3,
			Groups:           []string{"a", "b"},
		},
		Check: redactCheck{
			RedactBase: RedactBase{
				Auth: RedactCredentials{Username: "user"},
			},
			Token: "secret",
		},
	}

	tests := map[string]struct {
		message  string
		expected string
	}{
		"unset":                        {"", ""},
		"no placeholders":              {"it broke", "it broke"},
		"several facts":                {"{value.1.3.6} in {response_time}, {value}", "42 in 1.23s, 94.51"},
		"values aren't expanded again": {"{label.host}", "db{value}"},
		"not a number":                 {"{not_a_number}", "NaN"},
		"other braces":                 {"{} {a b} { }", "{} {a b} { }"},
		"check details":                {"{name} ({type}): {detail}", "{type} (test.check): broken"},
		"check settings":               {"{setting.failing_threshold} {setting.groups}", "3 a, b"},
		"nested setting":               {"{setting.auth.username}", "user"},
		"secret setting":               {"{setting.token}", "[redacted]"},
		"fact named like a setting":    {"{token}", "from fact"},
		"unknown setting":              {"{setting.other}", ""},
		"missing fact":                 {"{value} from {label.instance}", ""},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				message, _ := expandMessage(tt.message, messageValues(check, &Result{Detail: "broken", Facts: facts}))
				assert.Equal(t, tt.expected, message)
			},
		)
	}
}

func TestFormatValue(t *testing.T) {
	tests := map[string]struct {
		value    any
		expected string
	}{
		"whole float":      {float64(100), "100"},
		"fractional float": {-9.47486, "-9.47"},
		"small float":      {0.0012345, "0.00123"},
		"zero":             {float64(0), "0"},
		"large float":      {1234567.0, "1234567"},
		"huge float":       {1e300, "1e+300"},
		"infinity":         {math.Inf(-1), "-Inf"},
		"hours":            {26*time.Hour + 1234*time.Millisecond, "26h0m1s"},
		"milliseconds":     {12345678 * time.Nanosecond, "12.35ms"},
		"negative":         {-90*time.Second - time.Millisecond, "-1m30s"},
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

func TestFormatValue_JoinsIntegers(t *testing.T) {
	assert.Equal(t, "80, 443", formatValue([]int{80, 443}))
}

func TestExpandMessage_ReportsMissingValues(t *testing.T) {
	message, missing := expandMessage("{name} broken: {detail} {typo}", map[string]any{"name": "c"})

	assert.Empty(t, message)
	assert.Equal(t, []string{"detail", "typo"}, missing)
}

func TestMessageValues_OmitsEmptyDetail(t *testing.T) {
	values := messageValues(
		&ScheduledCheck{
			Name:   "c",
			Config: &CheckSettings{},
		},
		&Result{},
	)

	assert.Equal(t, "c", values["name"])
	assert.NotContains(t, values, "detail")
}

func TestCleanText_KeepsOrdinaryFactsWhole(t *testing.T) {
	huge := strings.Repeat("a", 1<<20)
	labels := strings.Repeat("b", 1000)
	result := Result{
		Detail: strings.Repeat("c", maxDetailSize),
		Facts:  map[Fact]any{"status": "pass", "labels": labels, "open": huge, "unexpected": huge},
	}
	cleanText(&result)

	assert.Equal(t, strings.Repeat("c", maxDetailSize), result.Detail)
	assert.Equal(t, "pass", result.Facts["status"])
	assert.Equal(t, labels, result.Facts["labels"])

	size := 0
	for name, value := range result.Facts {
		size += len(name) + len(value.(string))
	}
	assert.Equal(t, maxFactTextSize, size)
	for _, name := range []Fact{"open", "unexpected"} {
		assert.True(t, strings.HasSuffix(result.Facts[name].(string), "a…"))
	}
}
