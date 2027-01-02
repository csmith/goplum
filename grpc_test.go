package goplum

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"maps"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"chameth.com/goplum/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

func TestGrpcServer_GetCheckIncludesHistory(t *testing.T) {
	p := NewPlum()
	check := &ScheduledCheck{Name: "web"}
	check.AddResult(&Result{State: StateGood, Time: time.Unix(100, 0)})
	check.AddResult(&Result{State: StateFailing, Time: time.Unix(200, 0), Detail: "timed out"})
	p.Checks["web"] = check

	res, err := NewGrpcServer(p).GetCheck(t.Context(), &api.CheckName{Name: "web"})
	require.NoError(t, err)

	require.Len(t, res.GetHistory(), 2)
	assert.Equal(t, int64(200), res.GetHistory()[0].GetTime())
	assert.Equal(t, api.Status_FAILING, res.GetHistory()[0].GetResult())
	assert.Equal(t, "timed out", res.GetHistory()[0].GetDetail())
	assert.Equal(t, int64(100), res.GetHistory()[1].GetTime())
	assert.Equal(t, api.Status_GOOD, res.GetHistory()[1].GetResult())
}

func TestGrpcServer_GetCheckSendsCheckTimeAsInt(t *testing.T) {
	p := NewPlum()
	check := &ScheduledCheck{
		Name:   "web",
		Check:  goodCheck{},
		Config: &CheckSettings{Timeout: time.Second},
	}
	p.Checks["web"] = check
	p.RunCheck(check)

	res, err := NewGrpcServer(p).GetCheck(t.Context(), &api.CheckName{Name: "web"})
	require.NoError(t, err)

	require.Len(t, res.GetHistory(), 1)
	facts := res.GetHistory()[0].GetFacts()
	require.Len(t, facts, 1)
	assert.Equal(t, string(CheckTime), facts[0].GetName())
	require.IsType(t, &api.Fact_Int{}, facts[0].GetValue())
	assert.Equal(t, int64(check.LastResult().Facts[CheckTime].(time.Duration)), facts[0].GetInt())
}

type configuredCheck struct {
	Url      string `redact:"url"`
	Password string `redact:"true"`
	Query    string
}

func (configuredCheck) Execute(context.Context) Result {
	return GoodResult()
}

func TestGrpcServer_GetCheckIncludesRedactedConfig(t *testing.T) {
	p := NewPlum()
	p.Checks["web"] = &ScheduledCheck{
		Name: "web",
		Type: "http.get",
		Check: configuredCheck{
			Url:      "https://user:pass@example.com/",
			Password: "hunter2",
			Query:    "up",
		},
		Config: &CheckSettings{},
	}

	res, err := NewGrpcServer(p).GetCheck(t.Context(), &api.CheckName{Name: "web"})
	require.NoError(t, err)

	assert.Equal(
		t,
		map[string]any{
			"Url":      "https://user:xxxxx@example.com/",
			"Password": "[redacted]",
			"Query":    "up",
		},
		res.GetConfig().AsMap(),
	)
}

func TestGrpcServer_GetChecksIncludesSettings(t *testing.T) {
	p := NewPlum()
	p.Checks["web"] = &ScheduledCheck{
		Name:  "web",
		Type:  "http.get",
		Check: goodCheck{},
		Config: &CheckSettings{
			Alerts:           []string{"*"},
			Groups:           []string{"prod"},
			Interval:         30 * time.Second,
			Timeout:          5 * time.Second,
			Reminder:         time.Hour,
			GoodThreshold:    2,
			FailingThreshold: 3,
			Link:             "https://runbooks.example.com/{type}/{name}",
			Message:          "took {response_time}",
		},
	}

	res, err := NewGrpcServer(p).GetChecks(t.Context(), &api.Empty{})
	require.NoError(t, err)
	require.Len(t, res.GetChecks(), 1)

	check := res.GetChecks()[0]
	assert.Equal(t, "https://runbooks.example.com/http.get/web", check.GetLink())
	settings := check.GetSettings()
	assert.Equal(t, []string{"*"}, settings.GetAlerts())
	assert.Equal(t, []string{"prod"}, settings.GetGroups())
	assert.Equal(t, 30*time.Second, settings.GetInterval().AsDuration())
	assert.Equal(t, 5*time.Second, settings.GetTimeout().AsDuration())
	assert.Equal(t, time.Hour, settings.GetReminder().AsDuration())
	assert.Equal(t, int32(2), settings.GetGoodThreshold())
	assert.Equal(t, int32(3), settings.GetFailingThreshold())
	assert.Equal(t, "took {response_time}", settings.GetMessage())
}

func TestGrpcServer_ResumeCheckSchedulesCheckWithoutWaiting(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			// With no runners, scheduled checks stay queued for the test to inspect.
			defer func(old int) { *runners = old }(*runners)
			*runners = 0

			p := NewPlum()
			p.Checks["web"] = &ScheduledCheck{
				Name:      "web",
				Config:    &CheckSettings{Interval: time.Second},
				Suspended: true,
			}

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				p.Run(ctx)
			}()
			synctest.Wait()
			require.Empty(t, p.scheduled)

			start := time.Now()
			_, err := NewGrpcServer(p).ResumeCheck(t.Context(), &api.CheckName{Name: "web"})
			require.NoError(t, err)
			synctest.Wait()

			assert.Len(t, p.scheduled, 1)
			assert.Equal(t, start, time.Now())

			cancel()
			<-done
		},
	)
}

type goodCheck struct{}

func (goodCheck) Execute(context.Context) Result {
	return GoodResult()
}

type resultsStream struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan *api.Result
}

func (r *resultsStream) Context() context.Context {
	return r.ctx
}

func (r *resultsStream) Send(res *api.Result) error {
	select {
	case r.sent <- res:
	default:
	}
	return nil
}

func TestGrpcServer_ResultsSurvivesClientDisconnectWhileChecksRun(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			p := NewPlum()
			server := NewGrpcServer(p)

			ctx, cancel := context.WithCancel(t.Context())
			stream := &resultsStream{ctx: ctx, sent: make(chan *api.Result, 1)}
			done := make(chan error, 1)
			go func() {
				done <- server.Results(&api.Empty{}, stream)
			}()
			synctest.Wait()

			stop := make(chan struct{})
			var wg sync.WaitGroup
			for i := range 8 {
				check := &ScheduledCheck{
					Name:   fmt.Sprintf("check-%d", i),
					Check:  goodCheck{},
					Config: &CheckSettings{Timeout: time.Second},
				}
				wg.Go(
					func() {
						for {
							select {
							case <-stop:
								return
							case <-time.After(time.Millisecond):
								p.RunCheck(check)
							}
						}
					},
				)
			}

			<-stream.sent
			cancel()
			require.ErrorIs(t, <-done, context.Canceled)

			time.Sleep(50 * time.Millisecond)
			close(stop)
			wg.Wait()
		},
	)
}

type largeCheck struct{}

func (largeCheck) Execute(context.Context) Result {
	return Result{State: StateGood, Detail: strings.Repeat("a", 100_000)}
}

func TestGrpcServer_ResultsEndsStreamWhenQueueOverflows(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			p := NewPlum()
			internalListeners := len(p.checkListeners)

			lis := bufconn.Listen(1024 * 1024)
			server := grpc.NewServer()
			api.RegisterGoPlumServer(server, NewGrpcServer(p))
			go func() { _ = server.Serve(lis) }()
			defer server.Stop()

			subscribe := func() api.GoPlum_ResultsClient {
				conn, err := grpc.NewClient(
					"passthrough:///goplum",
					grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
						return lis.DialContext(ctx)
					}),
					grpc.WithTransportCredentials(insecure.NewCredentials()),
				)
				require.NoError(t, err)
				t.Cleanup(func() { _ = conn.Close() })

				stream, err := api.NewGoPlumClient(conn).Results(t.Context(), &api.Empty{})
				require.NoError(t, err)
				synctest.Wait()
				return stream
			}

			slow := subscribe()
			fast := subscribe()
			require.Len(t, p.checkListeners, internalListeners+2)

			check := &ScheduledCheck{
				Name:   "web",
				Check:  largeCheck{},
				Config: &CheckSettings{Timeout: time.Second},
			}
			const runs = 150
			for range runs {
				p.RunCheck(check)
				_, err := fast.Recv()
				require.NoError(t, err)
				synctest.Wait()
			}

			assert.Len(t, p.checkListeners, internalListeners+1, "the slow stream should end before it's read")

			received := 0
			var err error
			for err == nil {
				if _, err = slow.Recv(); err == nil {
					received++
				}
			}
			assert.Equal(t, codes.ResourceExhausted, status.Code(err))
			require.ErrorContains(t, err, "queue overflowed")
			assert.Less(t, received, 100, "queued results shouldn't be sent before the error")
		},
	)
}

func TestCertReloader_PicksUpRenewedCertificate(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "goplum.crt")
	keyPath := filepath.Join(dir, "goplum.key")
	modTime := time.Now()

	renew := func(serial int64) {
		writeTestCertificate(t, certPath, keyPath, serial)
		modTime = modTime.Add(time.Minute)
		require.NoError(t, os.Chtimes(certPath, modTime, modTime))
		require.NoError(t, os.Chtimes(keyPath, modTime, modTime))
	}
	serial := func(r *certReloader) int64 {
		cert, err := r.certificate(&tls.ClientHelloInfo{})
		require.NoError(t, err)
		return cert.Leaf.SerialNumber.Int64()
	}

	renew(1)
	r, err := newCertReloader(certPath, keyPath)
	require.NoError(t, err)
	assert.Equal(t, int64(1), serial(r))

	renew(2)
	assert.Equal(t, int64(2), serial(r))

	require.NoError(t, os.WriteFile(certPath, []byte("not a certificate"), 0o600))
	modTime = modTime.Add(time.Minute)
	require.NoError(t, os.Chtimes(certPath, modTime, modTime))
	assert.Equal(t, int64(2), serial(r), "a broken renewal should keep the previous certificate")

	renew(3)
	assert.Equal(t, int64(3), serial(r))
}

func TestNewCertReloader_ErrorsWithoutCertificate(t *testing.T) {
	dir := t.TempDir()
	_, err := newCertReloader(filepath.Join(dir, "goplum.crt"), filepath.Join(dir, "goplum.key"))
	assert.Error(t, err)
}

func writeTestCertificate(t *testing.T, certPath, keyPath string, serial int64) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(
		t,
		os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600),
	)
}

func TestGrpcServer_GetCheckSendsFactsWithTheirTypes(t *testing.T) {
	p := NewPlum()
	check := &ScheduledCheck{Name: "web"}
	check.AddResult(&Result{
		Facts: map[Fact]any{"int": int64(3), "float": float64(2), "string": "a"},
	})
	p.Checks["web"] = check

	res, err := NewGrpcServer(p).GetCheck(t.Context(), &api.CheckName{Name: "web"})
	require.NoError(t, err)

	require.Len(t, res.GetHistory(), 1)
	facts := make(map[string]any)
	for _, fact := range res.GetHistory()[0].GetFacts() {
		facts[fact.GetName()] = fact.GetValue()
	}
	assert.Equal(
		t,
		map[string]any{
			"int":    &api.Fact_Int{Int: 3},
			"float":  &api.Fact_Float{Float: 2},
			"string": &api.Fact_Str{Str: "a"},
		},
		facts,
	)
}

type textCheck struct {
	detail string
	facts  map[Fact]any
}

func (c textCheck) Execute(context.Context) Result {
	return Result{State: StateGood, Detail: c.detail, Facts: maps.Clone(c.facts)}
}

func TestGrpcServer_GetChecksSendsValidText(t *testing.T) {
	p := NewPlum()
	check := &ScheduledCheck{
		Name: "web",
		Check: textCheck{
			detail: "HTTP 500 Erreur g\xe9n\xe9rale",
			facts: map[Fact]any{
				"status":      "d\xe9grad\xe9",
				"ok":          "é",
				"dur\xe9e":    int64(1),
				"cl\xe9":      "invalid name",
				"cl\uFFFD":    "valid name",
				"caf\xe9\xe9": "first",
			},
		},
		Config: &CheckSettings{Timeout: time.Second},
	}
	p.Checks["web"] = check
	p.RunCheck(check)

	res, err := NewGrpcServer(p).GetChecks(t.Context(), &api.Empty{})
	require.NoError(t, err)
	_, err = proto.Marshal(res)
	require.NoError(t, err)

	result := check.LastResult()
	assert.Equal(t, StateGood, result.State)
	assert.Equal(t, "HTTP 500 Erreur g\uFFFDn\uFFFDrale", result.Detail)
	delete(result.Facts, CheckTime)
	assert.Equal(
		t,
		map[Fact]any{
			"status":     "d\uFFFDgrad\uFFFD",
			"ok":         "é",
			"dur\uFFFDe": int64(1),
			"cl\uFFFD":   "valid name",
			"caf\uFFFD":  "first",
		},
		result.Facts,
	)
}

func TestGrpcServer_GetChecksFitsInClientLimit(t *testing.T) {
	huge := strings.Repeat("é", 1<<20)
	facts := map[Fact]any{"status": "pass", "huge": huge, "larger": huge + "a", Fact(huge): "name", "ports": int64(3)}
	for i := range 10_000 {
		facts[Fact(fmt.Sprintf("label.%d", i))] = "value"
	}

	tests := map[string]func(*Plum, *ScheduledCheck){
		"run": func(p *Plum, check *ScheduledCheck) {
			for range len(check.History) {
				p.RunCheck(check)
			}
		},
		"restored": func(_ *Plum, check *ScheduledCheck) {
			saved := CheckTombStone{State: StateGood}
			for i := range saved.History {
				saved.History[i] = &Result{State: StateGood, Detail: huge, Facts: maps.Clone(facts)}
			}
			ts := &TombStone{
				Time:   time.Now(),
				Checks: map[string]CheckTombStone{"web": saved},
			}
			require.NoError(t, ts.Restore(map[string]*ScheduledCheck{"web": check}))
		},
	}

	for name, fill := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				p := NewPlum()
				check := &ScheduledCheck{
					Name:   "web",
					Check:  textCheck{detail: huge, facts: facts},
					Config: &CheckSettings{Timeout: time.Second},
				}
				p.Checks["web"] = check
				fill(p, check)

				res, err := NewGrpcServer(p).GetChecks(t.Context(), &api.Empty{})
				require.NoError(t, err)
				require.Len(t, res.GetChecks()[0].GetHistory(), len(check.History))
				assert.Less(t, proto.Size(res), 512<<10)

				result := check.LastResult()
				assert.Equal(t, StateGood, result.State)
				assert.True(t, utf8.ValidString(result.Detail))
				assert.True(t, strings.HasSuffix(result.Detail, "é…"))
				assert.Equal(t, int64(3), result.Facts["ports"])
			},
		)
	}
}
