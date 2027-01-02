package goplum

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"chameth.com/goplum/api"
	"chameth.com/goplum/internal/oidctest"
	xoidc "chameth.com/x/oidc"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/netutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const testAudience = "goplum"

func withAuthorization(value string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", value))
}

func TestApiAuthenticator(t *testing.T) {
	issuer := oidctest.NewIssuer(t)
	other := oidctest.NewIssuer(t)
	now := time.Now()

	tests := []struct {
		name  string
		ctx   context.Context
		valid bool
	}{
		{
			"valid token",
			withAuthorization("Bearer " + issuer.Token(t, testAudience)),
			true,
		},
		{
			"lowercase scheme",
			withAuthorization("bearer " + issuer.Token(t, testAudience)),
			true,
		},
		{
			"no metadata",
			context.Background(),
			false,
		},
		{
			"empty token",
			withAuthorization("Bearer "),
			false,
		},
		{
			"other scheme",
			withAuthorization("Basic " + issuer.Token(t, testAudience)),
			false,
		},
		{
			"garbage",
			withAuthorization("Bearer not-a-token"),
			false,
		},
		{
			"ID token",
			withAuthorization("Bearer " + issuer.IDToken(t, testAudience)),
			false,
		},
		{
			"wrong audience",
			withAuthorization("Bearer " + issuer.Token(t, "something-else")),
			false,
		},
		{
			"expired",
			withAuthorization(
				"Bearer " + issuer.Sign(
					t,
					jwt.Claims{
						Issuer:   issuer.URL,
						Audience: jwt.Audience{testAudience},
						Expiry:   jwt.NewNumericDate(now.Add(-time.Minute)),
					},
				),
			),
			false,
		},
		{
			"other issuer",
			withAuthorization("Bearer " + other.Token(t, testAudience)),
			false,
		},
		{
			"signed by another key",
			withAuthorization(
				"Bearer " + other.Sign(
					t,
					jwt.Claims{
						Issuer:   issuer.URL,
						Audience: jwt.Audience{testAudience},
						Expiry:   jwt.NewNumericDate(now.Add(time.Hour)),
					},
				),
			),
			false,
		},
		{
			"verified client certificate",
			peer.NewContext(
				context.Background(),
				&peer.Peer{
					AuthInfo: credentials.TLSInfo{
						State: tls.ConnectionState{
							VerifiedChains: [][]*x509.Certificate{
								{
									{},
								},
							},
						},
					},
				},
			),
			true,
		},
		{
			"unverified TLS connection",
			peer.NewContext(context.Background(), &peer.Peer{
				AuthInfo: credentials.TLSInfo{},
			}),
			false,
		},
	}

	a := newTestAuthenticator(t, issuer.URL)
	for _, tt := range tests {
		t.Run(
			tt.name,
			func(t *testing.T) {
				err := a.authenticate(tt.ctx)
				if tt.valid {
					assert.NoError(t, err)
				} else {
					assert.Equal(t, codes.Unauthenticated, status.Code(err))
				}
			},
		)
	}
}

func TestApiAuthenticator_IssuerUnavailable(t *testing.T) {
	issuer := oidctest.NewIssuer(t)
	token := issuer.Token(t, testAudience)
	issuer.Close()

	assert.Equal(
		t,
		codes.Unavailable,
		status.Code(newTestAuthenticator(t, issuer.URL).authenticate(withAuthorization("Bearer "+token))),
	)
}

func TestApiAuthenticator_LimitsUnauthenticatedClients(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			dir := t.TempDir()
			certPath, keyPath := filepath.Join(dir, "goplum.crt"), filepath.Join(dir, "goplum.key")
			writeTestCertificate(t, certPath, keyPath, 1)
			certs, pool, err := api.LoadCertificates(certPath, keyPath, certPath)
			require.NoError(t, err)

			p := NewPlum()
			lis := bufconn.Listen(1024 * 1024)
			server := grpc.NewServer(
				newTestAuthenticator(t, "https://issuer.example.com").serverOptions(
					&tls.Config{Certificates: certs, ClientCAs: pool, MinVersion: tls.VersionTLS13},
				)...,
			)
			api.RegisterGoPlumServer(server, NewGrpcServer(p))
			served := make(chan error, 1)
			go func() { served <- server.Serve(netutil.LimitListener(lis, maxAPIConnections)) }()

			connect := func(certs []tls.Certificate) *grpc.ClientConn {
				conn, err := grpc.NewClient(
					"passthrough:///goplum",
					grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
						return lis.DialContext(ctx)
					}),
					grpc.WithTransportCredentials(
						credentials.NewTLS(
							&tls.Config{
								ServerName:   "localhost",
								Certificates: certs,
								RootCAs:      pool,
								MinVersion:   tls.VersionTLS13,
							},
						),
					),
				)
				require.NoError(t, err)
				t.Cleanup(func() { _ = conn.Close() })
				return conn
			}
			// Opens a call without sending its request, so the server never gets as far as checking for a token.
			openCall := func(conn *grpc.ClientConn) error {
				opened := make(chan error, 1)
				go func() {
					_, err := conn.NewStream(
						t.Context(),
						&grpc.StreamDesc{ClientStreams: true},
						api.GoPlum_GetChecks_FullMethodName,
					)
					opened <- err
				}()
				select {
				case err := <-opened:
					return err
				case <-time.After(time.Second):
					return context.DeadlineExceeded
				}
			}

			results, err := api.NewGoPlumClient(connect(certs)).Results(t.Context(), &api.Empty{})
			require.NoError(t, err)

			attackers := make([]*grpc.ClientConn, maxAPIConnections-1)
			for i := range attackers {
				attackers[i] = connect(nil)
				require.NoError(t, openCall(attackers[i]))
			}
			for range maxAPIStreams - 1 {
				require.NoError(t, openCall(attackers[0]))
			}
			require.ErrorIs(t, openCall(attackers[0]), context.DeadlineExceeded, "too many calls on one connection")

			client := api.NewGoPlumClient(connect(certs))
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err = client.GetChecks(ctx, &api.Empty{})
			require.Equal(t, codes.DeadlineExceeded, status.Code(err), "too many connections")

			time.Sleep(10 * time.Minute)
			p.RunCheck(&ScheduledCheck{
				Name:   "web",
				Check:  goodCheck{},
				Config: &CheckSettings{Timeout: time.Second},
			})
			res, err := results.Recv()
			require.NoError(t, err)
			assert.Equal(t, "web", res.GetCheck())

			require.NoError(t, attackers[0].Close())
			_, err = client.GetChecks(t.Context(), &api.Empty{}, grpc.WaitForReady(true))
			require.NoError(t, err, "a closed connection should make room for another")

			server.Stop()
			require.NoError(t, <-served)
		},
	)
}

func newTestAuthenticator(t *testing.T, issuer string) *apiAuthenticator {
	t.Helper()

	tokens, err := xoidc.NewBearerVerifier(xoidc.BearerConfig{Issuer: issuer, Audience: testAudience})
	require.NoError(t, err)
	return &apiAuthenticator{tokens: tokens}
}
