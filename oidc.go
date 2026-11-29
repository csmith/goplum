package goplum

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// oidcDiscoveryTimeout limits how long fetching the issuer's discovery document can hold up an API call.
const oidcDiscoveryTimeout = 10 * time.Second

// tokenVerifier checks OIDC access tokens against an issuer's published keys. The issuer's discovery document is
// fetched on first use, and again on later calls if that fails, so goplum can start while the issuer is unreachable.
type tokenVerifier struct {
	issuer   string
	audience string

	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
}

func newTokenVerifier(issuer, audience string) *tokenVerifier {
	return &tokenVerifier{issuer: issuer, audience: audience}
}

// Verify checks the token's signature, issuer, audience and expiry.
func (v *tokenVerifier) Verify(ctx context.Context, token string) error {
	verifier, err := v.load(ctx)
	if err != nil {
		return err
	}

	_, err = verifier.Verify(ctx, token)
	return err
}

func (v *tokenVerifier) load(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.verifier != nil {
		return v.verifier, nil
	}

	ctx, cancel := context.WithTimeout(ctx, oidcDiscoveryTimeout)
	defer cancel()

	provider, err := oidc.NewProvider(ctx, v.issuer)
	if err != nil {
		slog.Warn("Unable to fetch OIDC discovery document", "issuer", v.issuer, "error", err)
		return nil, fmt.Errorf("unable to discover OIDC issuer: %w", err)
	}

	v.verifier = provider.Verifier(&oidc.Config{ClientID: v.audience})
	return v.verifier, nil
}

// apiAuthenticator decides whether an API call may proceed. Calls from clients that presented a certificate verified
// against the CA are allowed; otherwise the call needs a valid bearer token.
type apiAuthenticator struct {
	tokens *tokenVerifier
}

func (a *apiAuthenticator) authenticate(ctx context.Context) error {
	if p, ok := peer.FromContext(ctx); ok {
		if info, ok := p.AuthInfo.(credentials.TLSInfo); ok && len(info.State.VerifiedChains) > 0 {
			return nil
		}
	}

	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get("authorization")
	if len(values) != 1 {
		return status.Error(codes.Unauthenticated, "missing bearer token")
	}

	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "bearer") || token == "" {
		return status.Error(codes.Unauthenticated, "missing bearer token")
	}

	if err := a.tokens.Verify(ctx, token); err != nil {
		slog.Debug("Rejected API token", "error", err)
		return status.Error(codes.Unauthenticated, "invalid bearer token")
	}

	return nil
}

func (a *apiAuthenticator) unary(
	ctx context.Context,
	req any,
	_ *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	if err := a.authenticate(ctx); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

func (a *apiAuthenticator) stream(
	srv any,
	ss grpc.ServerStream,
	_ *grpc.StreamServerInfo,
	handler grpc.StreamHandler,
) error {
	if err := a.authenticate(ss.Context()); err != nil {
		return err
	}
	return handler(srv, ss)
}

// serverOptions returns the TLS config and interceptors for an API that accepts OIDC tokens and, if clientCAs is
// given, client certificates as well.
func (a *apiAuthenticator) serverOptions(tlsConfig *tls.Config) []grpc.ServerOption {
	if tlsConfig.ClientCAs != nil {
		tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
	} else {
		tlsConfig.ClientAuth = tls.NoClientCert
	}

	return []grpc.ServerOption{
		grpc.Creds(credentials.NewTLS(tlsConfig)),
		grpc.ChainUnaryInterceptor(a.unary),
		grpc.ChainStreamInterceptor(a.stream),
	}
}
