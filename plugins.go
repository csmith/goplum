package goplum

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Plugin is the API between plugins and the core. Plugins are compiled into the binary and registered by name
// with Plum.RegisterPlugin (or passed to Run). A single instance is used for the lifetime of a Plum; if the
// plugin has configurable settings it should be registered as a pointer so they can be populated.
//
// The Check and Alert funcs should provide new instances of the named type, or nil if such a type does not
// exist. Exported fields of the checks and alerts will then be populated according to the user's config, and
// the Validate() func will be called.
type Plugin interface {
	Check(kind string) Check
	Alert(kind string) Alert
}

// Check defines the method to see if a service is up or not. The check is persistent - its
// Execute method will be called repeatedly over the lifetime of the application.
//
// Checks may also implement the Validator interface to validate their arguments when configured.
//
// Exported fields that hold secrets (passwords, tokens, etc) should be tagged with `redact:"true"`, so their
// values are not included in alerts. String fields holding URLs that may embed credentials should instead be
// tagged with `redact:"url"`, so only the password is removed.
type Check interface {
	// Execute performs the actual check to see if the service is up or not.
	// It should block until a result is available or the passed context is cancelled.
	Execute(ctx context.Context) Result
}

// CheckState describes the state of a check.
type CheckState int

const (
	// StateIndeterminate indicates that it's not clear if the check passed or failed, e.g. it hasn't run yet.
	StateIndeterminate CheckState = iota
	// StateGood indicates the service is operating correctly.
	StateGood
	// StateFailing indicates a problem with the service.
	StateFailing
)

// String returns an english, lowercase name for the state.
func (c CheckState) String() string {
	switch c {
	case StateIndeterminate:
		return "indeterminate"
	case StateFailing:
		return "failing"
	case StateGood:
		return "good"
	default:
		return "unknown"
	}
}

func (c CheckState) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.String())
}

func (c *CheckState) UnmarshalJSON(val []byte) error {
	switch string(val) {
	case "\"indeterminate\"":
		*c = StateIndeterminate
	case "\"failing\"":
		*c = StateFailing
	case "\"good\"":
		*c = StateGood
	default:
		return fmt.Errorf("unknown value for CheckState: %s", val)
	}
	return nil
}

// Fact defines a type of information that may be returned in a Result.
//
// Fact names should consist of the package name that defines them, a '#' character, and
// then a short, human-friendly name for the metric in `snake_case`.
type Fact string

var (
	// ResponseTime denotes the length of time it took for a service to respond to a request.
	// Its value should be a time.Duration.
	ResponseTime Fact = "chameth.com/goplum#response_time"

	// CheckTime indicates how long the entire check took to invoke. Its value should be a time.Duration.
	CheckTime Fact = "chameth.com/goplum#check_time"
)

// Result contains information about a check that was performed.
type Result struct {
	// State gives the current state of the service.
	State CheckState `json:"state"`
	// Time is the time the check was performed.
	Time time.Time `json:"time"`
	// Detail is an short, optional explanation of the current state. Goplum shortens it if it's over 4 KiB.
	Detail string `json:"detail,omitempty"`
	// Facts provides details about the check and/or the remote service, such as the response time or version.
	// Values should be an int64, float64, string or time.Duration, so that they're available from the API.
	// Goplum shortens or removes strings if there's over 12 KiB of them in total, including their names.
	Facts map[Fact]any `json:"facts,omitempty"`
}

// MarshalJSON encodes the result, with any NaN or infinite facts as strings because JSON numbers can't hold them.
func (r Result) MarshalJSON() ([]byte, error) {
	type plain Result
	res := plain(r)
	res.Facts = maps.Clone(r.Facts)
	for name, value := range res.Facts {
		if f, ok := value.(float64); ok && (math.IsNaN(f) || math.IsInf(f, 0)) {
			res.Facts[name] = strconv.FormatFloat(f, 'g', -1, 64)
		}
	}
	return json.Marshal(res)
}

// GoodResult creates a new result indicating the service is in a good state.
func GoodResult() Result {
	return Result{
		State: StateGood,
		Time:  time.Now(),
	}
}

// IndeterminateResult creates a new result indicating the check wasn't able to compute a state.
func IndeterminateResult(format string, a ...any) Result {
	return Result{
		State:  StateIndeterminate,
		Time:   time.Now(),
		Detail: fmt.Sprintf(format, a...),
	}
}

// FailingResult creates a new result indicating the service is in a bad state.
func FailingResult(format string, a ...any) Result {
	return Result{
		State:  StateFailing,
		Time:   time.Now(),
		Detail: fmt.Sprintf(format, a...),
	}
}

const (
	maxDetailSize   = 4 << 10
	maxFactTextSize = 12 << 10 // for all of a result's text facts, including their names
	minFactShare    = 256
)

// cleanText makes the result's text valid UTF-8, and shortens it to a size that's reasonable to keep and send.
// The smallest facts are kept whole where possible, so one huge fact doesn't affect the others.
func cleanText(r *Result) {
	r.Detail = shorten(strings.ToValidUTF8(r.Detail, "\uFFFD"), maxDetailSize)

	for _, name := range slices.Sorted(maps.Keys(r.Facts)) {
		if utf8.ValidString(string(name)) {
			continue
		}
		cleaned := Fact(strings.ToValidUTF8(string(name), "\uFFFD"))
		if _, exists := r.Facts[cleaned]; !exists {
			r.Facts[cleaned] = r.Facts[name]
		}
		delete(r.Facts, name)
	}

	type textFact struct {
		name  Fact
		value string
	}
	var facts []textFact
	for name, value := range r.Facts {
		if text, ok := value.(string); ok {
			facts = append(facts, textFact{name, strings.ToValidUTF8(text, "\uFFFD")})
		}
	}
	slices.SortFunc(
		facts,
		func(a, b textFact) int {
			return cmp.Or(cmp.Compare(len(a.name)+len(a.value), len(b.name)+len(b.value)), cmp.Compare(a.name, b.name))
		},
	)

	remaining := maxFactTextSize
	for i, fact := range facts {
		room := min(remaining, max(remaining/(len(facts)-i), minFactShare)) - len(fact.name)
		if room < len(ellipsis) {
			delete(r.Facts, fact.name)
			continue
		}
		value := shorten(fact.value, room)
		r.Facts[fact.name] = value
		remaining -= len(fact.name) + len(value)
	}
}

const ellipsis = "…"

// shorten is like Truncate, but limits the size in bytes, which must be enough for an ellipsis. The result never
// shares memory with s if anything was removed.
func shorten(s string, size int) string {
	if len(s) <= size {
		return s
	}
	end := size - len(ellipsis)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + ellipsis
}

// AlertDetails contains information about a triggered alert
type AlertDetails struct {
	// Text is a short, pre-generated message describing the alert. It ends with Warning, if there is one.
	Text string `json:"text"`
	// Warning says which groups have reached their alert limits, so won't send any more alerts for now. It's empty if none
	// have.
	Warning string `json:"warning,omitempty"`
	// Name is the name of the check that transitioned.
	Name string `json:"name"`
	// Type is the type of check involved.
	Type string `json:"type"`
	// Config is the user-supplied parameters to the check, with any secrets redacted.
	Config any `json:"config"`
	// LastResult is the most recent result that caused the transition.
	LastResult *Result `json:"last_result"`
	// PreviousState is the state this check was previously in.
	PreviousState CheckState `json:"previous_state"`
	// NewState is the state this check is now in.
	NewState CheckState `json:"new_state"`
	// IsReminder indicates that this alert is a periodic reminder for an ongoing failure, not a new state change.
	IsReminder bool `json:"is_reminder"`
	// Link is the URL configured for the check with its placeholders expanded, or empty if there isn't one.
	Link string `json:"link,omitempty"`
	// Message is the message configured for the check with its placeholders expanded. It's empty if there isn't one, or if
	// any of the placeholders have no value, in which case Text has the result's detail instead.
	Message string `json:"message,omitempty"`
}

// minTextWithWarning is how much of the alert text must survive for a warning to be kept whole in a limited message.
const minTextWithWarning = 30

// minTextWithLink is how much of the alert text must survive for a link to be worth including in a limited message.
const minTextWithLink = 100

// compactWarning replaces Warning when there isn't room for the names of the groups.
const compactWarning = "[GROUP ALERT LIMIT REACHED]"

// ShortText returns Text, shortened to at most limit characters. If there's a Warning it's kept, without the names of
// the groups if they'd leave too little room for the rest of the text.
func (d AlertDetails) ShortText(limit int) string {
	text, ok := strings.CutSuffix(d.Text, " "+d.Warning)
	if !ok || d.Warning == "" || utf8.RuneCountInString(d.Text) <= limit {
		return Truncate(d.Text, limit)
	}

	warning := d.Warning
	if !d.fitsWarning(limit) {
		warning = compactWarning
	}
	room := limit - utf8.RuneCountInString(warning) - 1
	if room < 1 {
		return Truncate(d.Text, limit)
	}
	return Truncate(text, room) + " " + warning
}

// TextWithLink returns Text, followed by Link on its own line if there is one.
//
// If limit is positive the result is at most limit characters. Text is shortened to make room for Link, unless that
// would leave too little of it or mean leaving details out of Warning, in which case Link is omitted.
func (d AlertDetails) TextWithLink(limit int) string {
	suffix := ""
	if d.Link != "" {
		suffix = "\n" + d.Link
	}

	if limit <= 0 {
		return d.Text + suffix
	}

	room := limit - utf8.RuneCountInString(suffix)
	if room < minTextWithLink || (d.fitsWarning(limit) && !d.fitsWarning(room)) {
		return d.ShortText(limit)
	}

	return d.ShortText(room) + suffix
}

func (d AlertDetails) fitsWarning(limit int) bool {
	return utf8.RuneCountInString(d.Text) <= limit || limit-utf8.RuneCountInString(d.Warning)-1 >= minTextWithWarning
}

// Truncate shortens s to at most limit characters, which must be positive, ending it with an ellipsis if anything
// was removed. It never splits a multi-byte character.
func Truncate(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + ellipsis
}

const redactedValue = "[redacted]"

func redact(config any) any {
	v := reflect.ValueOf(config)
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return config
		}
		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		return config
	}

	res := reflect.New(v.Type()).Elem()
	redactStruct(res, v)
	return res.Interface()
}

// redactStruct copies the exported fields of src into dst, redacting any tagged as secret. Unexported fields are
// left as zero values: they're not part of the user's config, and may be in use concurrently.
func redactStruct(dst, src reflect.Value) {
	t := src.Type()
	for i := range t.NumField() {
		f := dst.Field(i)
		if !f.CanSet() {
			continue
		}

		switch t.Field(i).Tag.Get("redact") {
		case "true":
			f.Set(redactValue(src.Field(i)))
		case "url":
			f.Set(redactURL(src.Field(i)))
		default:
			if f.Kind() == reflect.Struct {
				redactStruct(f, src.Field(i))
			} else {
				f.Set(src.Field(i))
			}
		}
	}
}

func redactValue(v reflect.Value) reflect.Value {
	switch {
	case v.IsZero():
		// Leave unset values alone, so it's clear they weren't configured.
		return v
	case v.Kind() == reflect.String:
		return reflect.ValueOf(redactedValue).Convert(v.Type())
	case v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.String:
		res := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			res.Index(i).Set(reflect.ValueOf(redactedValue).Convert(v.Type().Elem()))
		}
		return res
	default:
		return reflect.Zero(v.Type())
	}
}

func redactURL(v reflect.Value) reflect.Value {
	if v.Kind() != reflect.String {
		return redactValue(v)
	}

	u, err := url.Parse(v.String())
	if err != nil {
		// We can't tell which part is the password, so err on the side of caution.
		return redactValue(v)
	}

	return reflect.ValueOf(u.Redacted()).Convert(v.Type())
}

// Alert defines the method to inform the user of a change to a service - e.g. when it comes up or goes down.
//
// Alerts may also implement the Validator interface to validate their arguments when configured.
type Alert interface {
	// Send dispatches an alert in relation to the given check event.
	Send(details AlertDetails) error
}

// Validator is implemented by checks, alerts and plugins that wish to validate their own config.
type Validator interface {
	// Validate checks the configuration of the object and returns any errors.
	Validate() error
}

// Starter is implemented by plugins that need to start long-lived work, such as listening for connections. Start is
// called once the config has loaded and any saved state has been restored, and never when only validating the config.
//
// Start should return once the work has started, or an error if it couldn't be. The work must stop when ctx is
// cancelled at shutdown, and close the returned channel once it has.
type Starter interface {
	Start(ctx context.Context) (stopped <-chan struct{}, err error)
}

// LongRunning is implemented by checks that intentionally run for a long period of time. Checks that implement
// this interface won't be subject to user-defined timeouts.
type LongRunning interface {
	// Timeout specifies the upper-bound for how long the check will take.
	Timeout() time.Duration
}

// Stateful is implemented by checks that keep local state that should be persisted across restarts.
type Stateful interface {
	Save() any
	Restore(restorer func(any))
}
