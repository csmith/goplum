package heartbeat

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newReceivedCheck(p *Plugin, id string) *ReceivedCheck {
	check := p.Check("received").(*ReceivedCheck)
	check.ID = id
	check.Within = time.Minute
	return check
}

func TestReceiver_ServeHTTP_doesNotLogID(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	p := &Plugin{}
	check := newReceivedCheck(p, id)
	require.NoError(t, check.Validate())

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	r := &receiver{path: "/heartbeat/", checks: p.checks}
	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/heartbeat/"+id, nil))

	assert.Equal(t, http.StatusAccepted, recorder.Code)
	assert.False(t, check.received.IsZero())
	assert.Contains(t, logs.String(), "Received heartbeat")
	assert.NotContains(t, logs.String(), id)
}

func TestReceivedCheck_Validate_rejectsDuplicateIDs(t *testing.T) {
	tests := map[string]string{
		"same case":      "0123456789abcdef0123456789abcdef",
		"different case": "0123456789ABCDEF0123456789ABCDEF",
	}

	for name, second := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				p := &Plugin{}
				require.NoError(t, newReceivedCheck(p, "0123456789abcdef0123456789abcdef").Validate())

				err := newReceivedCheck(p, second).Validate()
				require.Error(t, err)
				assert.NotContains(t, err.Error(), "0123456789")
			},
		)
	}
}

func TestReceivedCheck_Validate_allowsSameCheckTwice(t *testing.T) {
	check := newReceivedCheck(&Plugin{}, "0123456789abcdef0123456789abcdef")
	require.NoError(t, check.Validate())
	assert.NoError(t, check.Validate())
}

func TestPlugin_Start_stopsWhenCancelled(t *testing.T) {
	p := &Plugin{Path: "/heartbeat/"}

	ctx, cancel := context.WithCancel(t.Context())
	stopped, err := p.Start(ctx)
	require.NoError(t, err)

	cancel()
	<-stopped
}

func TestPlugin_Start_failsIfPortIsInUse(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", ":0")
	require.NoError(t, err)
	defer l.Close()

	p := &Plugin{Port: l.Addr().(*net.TCPAddr).Port}
	_, err = p.Start(t.Context())
	assert.Error(t, err)
}

func TestReceivedCheck_Execute_reportsMonitoringTimeUntilFirstHeartbeat(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			check := newReceivedCheck(&Plugin{}, "0123456789abcdef0123456789abcdef")

			time.Sleep(30 * time.Second)
			result := check.Execute(t.Context())
			assert.Equal(t, goplum.StateIndeterminate, result.State)
			assert.Equal(t, "No heartbeat received since monitoring started at 2000-01-01T00:00:00Z", result.Detail)
			assert.Equal(t, map[goplum.Fact]any{MonitoringTime: 30 * time.Second}, result.Facts)

			time.Sleep(time.Minute)
			result = check.Execute(t.Context())
			assert.Equal(t, goplum.StateFailing, result.State)
			assert.Equal(t, map[goplum.Fact]any{MonitoringTime: 90 * time.Second}, result.Facts)
		},
	)
}

func TestReceivedCheck_Execute_reportsAge(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			check := newReceivedCheck(&Plugin{}, "0123456789abcdef0123456789abcdef")
			check.received = time.Now()
			time.Sleep(30 * time.Second)
			result := check.Execute(t.Context())
			assert.Equal(t, goplum.StateGood, result.State)
			assert.Equal(t, map[goplum.Fact]any{Age: 30 * time.Second}, result.Facts)

			time.Sleep(time.Minute)
			result = check.Execute(t.Context())
			assert.Equal(t, goplum.StateFailing, result.State)
			assert.Equal(t, map[goplum.Fact]any{Age: 90 * time.Second}, result.Facts)
		},
	)
}

func TestReceiver_ServeHTTP_reportsFailure(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"

	tests := map[string]struct {
		path     string
		body     string
		expected string
	}{
		"no body": {
			"/fail",
			"",
			"Failure reported",
		},
		"body": {
			"/fail",
			" disk full\n",
			"Failure reported: disk full",
		},
		"query string": {
			"/fail?detail=ignored",
			"",
			"Failure reported",
		},
		"invalid UTF-8": {
			"/fail",
			"d\xe9j\xe0",
			"Failure reported: d\uFFFDj\uFFFD",
		},
		"format verbs": {
			"/fail",
			"100%d",
			"Failure reported: 100%d",
		},
		"heartbeat's ID": {
			"/fail",
			"curl /" + strings.ToUpper(id) + " failed",
			"Failure reported: curl /[redacted] failed",
		},
		"long body": {
			"/fail",
			strings.Repeat("🎉", 5000),
			"Failure reported: " + strings.Repeat("🎉", 999) + "…",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				p := &Plugin{}
				check := newReceivedCheck(p, id)
				require.NoError(t, check.Validate())
				r := &receiver{path: "/heartbeat/", checks: p.checks}
				send := func(path, body string) {
					recorder := httptest.NewRecorder()
					r.ServeHTTP(
						recorder,
						httptest.NewRequestWithContext(
							t.Context(),
							http.MethodPost,
							"/heartbeat/"+id+path,
							strings.NewReader(body),
						),
					)
					assert.Equal(t, http.StatusAccepted, recorder.Code)
				}

				send(tt.path, tt.body)
				result := check.Execute(t.Context())
				assert.Equal(t, goplum.StateFailing, result.State)
				assert.Equal(t, tt.expected, result.Detail)
				assert.Contains(t, result.Facts, Age)

				send("", "ignored")
				result = check.Execute(t.Context())
				assert.Equal(t, goplum.StateGood, result.State)
				assert.Empty(t, result.Detail)
			},
		)
	}
}

func TestReceiver_ServeHTTP_rejectsOtherPaths(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	p := &Plugin{}
	check := newReceivedCheck(p, id)
	require.NoError(t, check.Validate())
	r := &receiver{path: "/heartbeat/", checks: p.checks}

	for _, path := range []string{"fail", "ffff/fail", id + "/other", id + "/fail/fail"} {
		recorder := httptest.NewRecorder()
		r.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/heartbeat/"+path, nil))
		assert.Equal(t, http.StatusNotFound, recorder.Code, path)
	}
	assert.True(t, check.received.IsZero())
}

func TestReceivedCheck_keepsFailureAcrossRestarts(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	check := newReceivedCheck(&Plugin{}, id)
	check.report(true, "disk full")
	saved, err := json.Marshal(check.Save())
	require.NoError(t, err)

	restored := newReceivedCheck(&Plugin{}, id)
	restored.Restore(func(state any) { require.NoError(t, json.Unmarshal(saved, state)) })

	result := restored.Execute(t.Context())
	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Equal(t, "Failure reported: disk full", result.Detail)
}
