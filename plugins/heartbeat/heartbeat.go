package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"chameth.com/goplum"
	xhttp "chameth.com/x/http"
)

type Plugin struct {
	Port int
	Path string

	checks map[string]*ReceivedCheck
}

func (p *Plugin) Alert(_ string) goplum.Alert {
	return nil
}

func (p *Plugin) Check(kind string) goplum.Check {
	switch kind {
	case "received":
		return &ReceivedCheck{
			plugin:  p,
			created: time.Now(),
		}
	default:
		return nil
	}
}

func (p *Plugin) Validate() error {
	if p.Port == 0 {
		return errors.New("port must be specified")
	}

	p.Path = strings.ReplaceAll(fmt.Sprintf("/%s/", p.Path), "//", "/")
	return nil
}

func (p *Plugin) Start(ctx context.Context) (<-chan struct{}, error) {
	// Hand the registered checks over to the server, so that checks from a later config load can reuse their IDs.
	handler := &receiver{path: p.Path, checks: p.checks}
	p.checks = nil

	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", fmt.Sprintf(":%d", p.Port))
	if err != nil {
		return nil, err
	}
	slog.Info("Heartbeat plugin listening", "port", p.Port)

	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       time.Minute,
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := xhttp.Serve(ctx, server, l); err != nil {
			slog.Error("Heartbeat server stopped", "error", err)
		}
	}()
	return stopped, nil
}

type receiver struct {
	path   string
	checks map[string]*ReceivedCheck
}

func (r *receiver) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if !strings.HasPrefix(request.URL.Path, r.path) {
		writer.WriteHeader(http.StatusNotFound)
		return
	}

	id, failed := strings.CutSuffix(strings.ToLower(strings.TrimPrefix(request.URL.Path, r.path)), "/fail")
	if check, ok := r.checks[id]; ok {
		slog.Debug("Received heartbeat", "failed", failed)
		detail := ""
		if failed {
			detail = readDetail(request.Body, id)
		}
		check.report(failed, detail)
		writer.WriteHeader(http.StatusAccepted)
		return
	}

	writer.WriteHeader(http.StatusNotFound)
}

const maxDetailLength = 1000

// readDetail gives as much of the text as could be read, so that a failure is still reported if there's a problem with
// its detail. The sender may have included the heartbeat's URL in it, so the ID is removed.
func readDetail(body io.Reader, id string) string {
	// Read just enough to tell if there are too many characters, even if they all take up the maximum size.
	b, _ := io.ReadAll(io.LimitReader(body, maxDetailLength*utf8.UTFMax+1))
	text := strings.TrimSpace(strings.ToValidUTF8(string(b), "\uFFFD"))
	text = regexp.MustCompile("(?i)"+regexp.QuoteMeta(id)).ReplaceAllLiteralString(text, "[redacted]")
	return goplum.Truncate(text, maxDetailLength)
}

const (
	// Age is the time.Duration since the last heartbeat, including reports of failure. It's absent if no heartbeat has
	// been received.
	Age goplum.Fact = "chameth.com/goplum/plugins/heartbeat#age"

	// MonitoringTime is the time.Duration since monitoring started. It's only present if no heartbeat has been received.
	MonitoringTime goplum.Fact = "chameth.com/goplum/plugins/heartbeat#monitoring_time"
)

type ReceivedCheck struct {
	ID     string `config:"id" redact:"true"`
	Within time.Duration

	plugin *Plugin

	mu       sync.Mutex // guards the fields below
	created  time.Time
	received time.Time
	failed   bool // whether the last heartbeat reported a failure
	detail   string
}

func (g *ReceivedCheck) Execute(_ context.Context) goplum.Result {
	g.mu.Lock()
	created, received, failed, detail := g.created, g.received, g.failed, g.detail
	g.mu.Unlock()

	if received.IsZero() {
		// We've not received a heartbeat since we started
		delta := time.Since(created)
		result := goplum.IndeterminateResult(
			"No heartbeat received since monitoring started at %s",
			created.UTC().Format(time.RFC3339),
		)
		if delta > g.Within {
			result = goplum.FailingResult("No heartbeat received in %s", delta.Round(time.Second))
		}
		result.Facts = map[goplum.Fact]any{MonitoringTime: delta}
		return result
	}

	delta := time.Since(received)
	result := goplum.GoodResult()
	if failed && detail != "" {
		result = goplum.FailingResult("Failure reported: %s", detail)
	} else if failed {
		result = goplum.FailingResult("Failure reported")
	} else if delta > g.Within {
		result = goplum.FailingResult("No heartbeat received in %s", delta.Round(time.Second))
	}
	result.Facts = map[goplum.Fact]any{Age: delta}
	return result
}

var idRegex = regexp.MustCompile("^[0-9a-f]{32}$")

func (g *ReceivedCheck) Validate() error {
	g.ID = strings.ToLower(g.ID)
	if !idRegex.MatchString(g.ID) {
		return errors.New("id must be a 32-character hexadecimal string")
	}

	if g.Within < 30*time.Second {
		return errors.New("within must be at least 30 seconds")
	}

	if existing, ok := g.plugin.checks[g.ID]; ok && existing != g {
		return errors.New("id is already used by another heartbeat check")
	}

	if g.plugin.checks == nil {
		g.plugin.checks = make(map[string]*ReceivedCheck)
	}
	g.plugin.checks[g.ID] = g
	return nil
}

type SavedState struct {
	Created  time.Time
	Received time.Time
	Failed   bool   `json:",omitempty"`
	Detail   string `json:",omitempty"`
}

func (g *ReceivedCheck) Save() any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return SavedState{
		Created:  g.created,
		Received: g.received,
		Failed:   g.failed,
		Detail:   g.detail,
	}
}

func (g *ReceivedCheck) Restore(restorer func(any)) {
	state := SavedState{}
	restorer(&state)

	g.mu.Lock()
	defer g.mu.Unlock()
	g.created = state.Created
	g.received = state.Received
	g.failed = state.Failed
	g.detail = state.Detail
}

func (g *ReceivedCheck) report(failed bool, detail string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.received = time.Now()
	g.failed = failed
	g.detail = detail
}
