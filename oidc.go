package goplum

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"strings"
	"time"

	xoidc "chameth.com/x/oidc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// apiAuthenticator decides whether an API call may proceed. Calls from clients that presented a certificate verified
// against the CA are allowed; otherwise the call needs a valid bearer token.
type apiAuthenticator struct {
	tokens *xoidc.BearerVerifier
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

	if _, err := a.tokens.Verify(ctx, token); errors.Is(err, xoidc.ErrBearerUnavailable) {
		slog.Warn("Unable to verify API token", "error", err)
		return status.Error(codes.Unavailable, "token verification is unavailable")
	} else if err != nil {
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

const (
	maxAPIConnections = 64
	maxAPIStreams     = 32       // per connection
	maxAPIHeaderSize  = 32 << 10 // per call, including the token
	maxAPIRequestSize = 64 << 10 // requests hold at most the name of a check
	apiWindowSize     = 64 << 10 // the smallest gRPC allows
)

// serverOptions returns the TLS config, interceptors and limits for an API that accepts OIDC tokens and, if clientCAs
// is given, client certificates as well. The listener must be limited to maxAPIConnections separately.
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
		// Tokens are only checked once a call's request has arrived, so these limit what anonymous clients can hold open.
		grpc.MaxConcurrentStreams(maxAPIStreams),
		grpc.MaxHeaderListSize(maxAPIHeaderSize),
		grpc.MaxRecvMsgSize(maxAPIRequestSize),
		grpc.StaticStreamWindowSize(apiWindowSize),
		grpc.StaticConnWindowSize(apiWindowSize),
		grpc.ConnectionTimeout(20 * time.Second),
		// Free up connections that are unused or whose client has gone away. Neither affects streams that are in use.
		grpc.KeepaliveParams(
			keepalive.ServerParameters{
				MaxConnectionIdle: 5 * time.Minute,
				Time:              time.Minute,
				Timeout:           20 * time.Second,
			},
		),
	}
}
