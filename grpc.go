package goplum

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"chameth.com/goplum/api"
	xoidc "chameth.com/x/oidc"
	"golang.org/x/net/netutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
)

var (
	apiPort   = flag.Int("api-port", 7586, "Port to use for the GoPlum API")
	caCert    = flag.String("ca-cert", "ca.crt", "Path to the certificate of the certificate authority for the API")
	localCert = flag.String("cert", "goplum.crt", "Path to the certificate to use for the API")
	localKey  = flag.String("key", "goplum.key", "Path to the key to use for the API")

	oidcIssuer = flag.String(
		"api-oidc-issuer",
		"",
		"Issuer URL of the OIDC provider whose access tokens the API accepts",
	)
	oidcAudience = flag.String(
		"api-oidc-audience",
		"",
		"Audience that OIDC access tokens for the API must be issued for",
	)
)

type GrpcServer struct {
	api.UnimplementedGoPlumServer
	plum   *Plum
	server *grpc.Server
}

func NewGrpcServer(plum *Plum) *GrpcServer {
	return &GrpcServer{
		plum: plum,
	}
}

// Start begins serving the API in the background. If the API isn't fully configured, or the certificates can't be
// loaded, then goplum runs without an API, and no error is returned.
func (s *GrpcServer) Start() error {
	opts, err := s.serverOptions()
	if err != nil {
		slog.Warn("Not starting API", "error", err)
		return nil
	}

	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", fmt.Sprintf("0.0.0.0:%d", *apiPort))
	if err != nil {
		return fmt.Errorf("unable to listen on port %d for API requests: %w", *apiPort, err)
	}

	if *oidcIssuer != "" {
		lis = netutil.LimitListener(lis, maxAPIConnections)
	}

	slog.Info("Starting API server", "port", *apiPort, "oidc", *oidcIssuer != "")
	s.server = grpc.NewServer(opts...)
	api.RegisterGoPlumServer(s.server, s)
	go func() {
		if err := s.server.Serve(lis); err != nil {
			slog.Error("Error serving API", "error", err)
		}
	}()

	return nil
}

func (s *GrpcServer) Stop() {
	if s.server != nil {
		s.server.Stop()
	}
}

func (s *GrpcServer) Results(_ *api.Empty, rs api.GoPlum_ResultsServer) error {
	ctx, cancel := context.WithCancelCause(rs.Context())
	defer cancel(nil)

	// Results are queued so a slow client doesn't stall check runners; if the queue fills up, the stream is ended.
	results := make(chan *api.Result, 100)
	l := CheckListener(
		func(check *ScheduledCheck, result Result) {
			check.mu.Lock()
			lastRun := check.LastRun
			check.mu.Unlock()

			select {
			case results <- &api.Result{
				Check:  check.Name,
				Time:   lastRun.Unix(),
				Result: s.convertState(result.State),
				Detail: result.Detail,
				Facts:  s.convertFacts(result.Facts),
			}:
			default:
				cancel(
					status.Error(codes.ResourceExhausted, "result queue overflowed: reconnect and refresh check state"),
				)
			}
		},
	)

	s.plum.AddCheckListener(l)
	defer s.plum.RemoveCheckListener(l)

	// Send can block for as long as the client doesn't read, so it mustn't hold up ending the stream. Returning from
	// this method makes gRPC unblock it.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case r := <-results:
				if err := rs.Send(r); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()

	<-ctx.Done()
	return context.Cause(ctx)
}

func (s *GrpcServer) GetChecks(_ context.Context, _ *api.Empty) (*api.CheckList, error) {
	checks := make([]*api.Check, 0, len(s.plum.Checks))
	for i := range s.plum.Checks {
		checks = append(checks, s.convertCheck(s.plum.Checks[i]))
	}
	return &api.CheckList{Checks: checks}, nil
}

func (s *GrpcServer) GetCheck(_ context.Context, name *api.CheckName) (*api.Check, error) {
	if name == nil || len(name.GetName()) == 0 {
		return nil, errors.New("no name specified")
	}

	check, ok := s.plum.Checks[name.GetName()]
	if ok {
		return s.convertCheck(check), nil
	}

	return nil, fmt.Errorf("no check found with name: %s", name.GetName())
}

func (s *GrpcServer) SuspendCheck(_ context.Context, name *api.CheckName) (*api.Check, error) {
	if name == nil || len(name.GetName()) == 0 {
		return nil, errors.New("no name specified")
	}

	check := s.plum.Suspend(name.GetName())
	if check == nil {
		return nil, fmt.Errorf("no check found with name: %s", name.GetName())
	}

	return s.convertCheck(check), nil
}

func (s *GrpcServer) ResumeCheck(_ context.Context, name *api.CheckName) (*api.Check, error) {
	if name == nil || len(name.GetName()) == 0 {
		return nil, errors.New("no name specified")
	}

	check := s.plum.Unsuspend(name.GetName())
	if check == nil {
		return nil, fmt.Errorf("no check found with name: %s", name.GetName())
	}

	return s.convertCheck(check), nil
}

// serverOptions configures how clients authenticate. Without OIDC, clients must present a certificate signed by the
// CA. With OIDC, clients may present either a valid bearer token or, if the CA certificate exists, a certificate.
func (s *GrpcServer) serverOptions() ([]grpc.ServerOption, error) {
	if *oidcIssuer == "" && *oidcAudience == "" {
		certs, err := newCertReloader(*localCert, *localKey)
		if err != nil {
			return nil, err
		}

		pool, err := api.LoadCertPool(*caCert)
		if err != nil {
			return nil, err
		}

		return []grpc.ServerOption{
			grpc.Creds(
				credentials.NewTLS(
					&tls.Config{
						ClientAuth:     tls.RequireAndVerifyClientCert,
						GetCertificate: certs.certificate,
						ClientCAs:      pool,
						MinVersion:     tls.VersionTLS13,
					},
				),
			),
		}, nil
	}

	if *oidcIssuer == "" || *oidcAudience == "" {
		return nil, errors.New("both api-oidc-issuer and api-oidc-audience must be set to use OIDC")
	}

	certs, err := newCertReloader(*localCert, *localKey)
	if err != nil {
		return nil, err
	}

	tlsConfig := &tls.Config{
		GetCertificate: certs.certificate,
		MinVersion:     tls.VersionTLS13,
	}

	if _, err := os.Stat(*caCert); err == nil {
		pool, err := api.LoadCertPool(*caCert)
		if err != nil {
			return nil, err
		}
		tlsConfig.ClientCAs = pool
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("unable to read ca cert: %w", err)
	}

	tokens, err := xoidc.NewBearerVerifier(xoidc.BearerConfig{Issuer: *oidcIssuer, Audience: *oidcAudience})
	if err != nil {
		return nil, err
	}

	auth := &apiAuthenticator{tokens: tokens}
	return auth.serverOptions(tlsConfig), nil
}

// certReloader serves the API's certificate, loading it again when the certificate or key file changes, so a renewed
// certificate is picked up without a restart.
type certReloader struct {
	certPath string
	keyPath  string

	mu      sync.Mutex
	cert    *tls.Certificate
	certMod time.Time
	keyMod  time.Time
}

func newCertReloader(certPath, keyPath string) (*certReloader, error) {
	r := &certReloader{certPath: certPath, keyPath: keyPath}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *certReloader) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.reload(); err != nil {
		slog.Warn("Unable to reload API certificate, still using the previous one", "error", err)
	}
	return r.cert, nil
}

// reload loads the certificate if either file has changed since it was last loaded. A failed load isn't retried until
// a file changes again.
func (r *certReloader) reload() error {
	certInfo, err := os.Stat(r.certPath)
	if err != nil {
		return fmt.Errorf("unable to read certificate: %w", err)
	}
	keyInfo, err := os.Stat(r.keyPath)
	if err != nil {
		return fmt.Errorf("unable to read key: %w", err)
	}

	if r.cert != nil && certInfo.ModTime().Equal(r.certMod) && keyInfo.ModTime().Equal(r.keyMod) {
		return nil
	}
	r.certMod = certInfo.ModTime()
	r.keyMod = keyInfo.ModTime()

	cert, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		return fmt.Errorf("unable to load certificate: %w", err)
	}
	r.cert = &cert
	return nil
}

func (s *GrpcServer) convertCheck(check *ScheduledCheck) *api.Check {
	check.mu.Lock()
	defer check.mu.Unlock()

	res := &api.Check{
		Name:      check.Name,
		Type:      check.Type,
		LastRun:   check.LastRun.Unix(),
		Settled:   check.Settled,
		State:     s.convertState(check.State),
		Suspended: check.Suspended,
		History:   s.convertHistory(check.Name, check.History),
		Config:    s.convertConfig(check),
	}

	if c := check.Config; c != nil {
		res.Link = expandLink(c.Link, check.Name, check.Type)
		res.Settings = &api.CheckSettings{
			Alerts:           c.Alerts,
			Groups:           c.Groups,
			Interval:         durationpb.New(c.Interval),
			Timeout:          durationpb.New(c.Timeout),
			Reminder:         durationpb.New(c.Reminder),
			GoodThreshold:    int32(c.GoodThreshold),
			FailingThreshold: int32(c.FailingThreshold),
			Message:          c.Message,
		}
	}

	return res
}

// convertConfig gives the check's parameters as alerts see them once encoded as JSON, with secrets redacted.
func (s *GrpcServer) convertConfig(check *ScheduledCheck) *structpb.Struct {
	if check.Check == nil {
		return nil
	}

	b, err := json.Marshal(redact(check.Check))
	if err != nil {
		slog.Warn("Unable to encode check config for the API", "check", check.Name, "error", err)
		return nil
	}

	var fields map[string]any
	if err := json.Unmarshal(b, &fields); err != nil || fields == nil {
		return nil
	}

	res, err := structpb.NewStruct(fields)
	if err != nil {
		slog.Warn("Unable to encode check config for the API", "check", check.Name, "error", err)
		return nil
	}
	return res
}

func (s *GrpcServer) convertHistory(name string, history ResultHistory) []*api.Result {
	var res []*api.Result
	for _, r := range history {
		if r == nil {
			continue
		}
		res = append(
			res,
			&api.Result{
				Check:  name,
				Time:   r.Time.Unix(),
				Result: s.convertState(r.State),
				Detail: r.Detail,
				Facts:  s.convertFacts(r.Facts),
			},
		)
	}
	return res
}

func (s *GrpcServer) convertState(state CheckState) api.Status {
	switch state {
	case StateIndeterminate:
		return api.Status_INDETERMINATE
	case StateGood:
		return api.Status_GOOD
	case StateFailing:
		return api.Status_FAILING
	default:
		return api.Status_INDETERMINATE
	}
}

func (s *GrpcServer) convertFacts(facts map[Fact]any) []*api.Fact {
	res := make([]*api.Fact, 0, len(facts))
	for i := range facts {
		res = append(
			res,
			&api.Fact{
				Name:  string(i),
				Value: s.convertFactValue(facts[i]),
			},
		)
	}
	return res
}

func (s *GrpcServer) convertFactValue(i any) api.FactValue {
	switch v := i.(type) {
	case int64:
		return &api.Fact_Int{Int: v}
	case time.Duration:
		return &api.Fact_Int{Int: int64(v)}
	case float64:
		return &api.Fact_Float{Float: v}
	case string:
		return &api.Fact_Str{Str: v}
	default:
		return nil
	}
}
