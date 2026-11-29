package goplum

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"testing"
	"time"

	"chameth.com/goplum/internal/oidctest"
	xoidc "chameth.com/x/oidc"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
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

func newTestAuthenticator(t *testing.T, issuer string) *apiAuthenticator {
	t.Helper()

	tokens, err := xoidc.NewBearerVerifier(xoidc.BearerConfig{Issuer: issuer, Audience: testAudience})
	require.NoError(t, err)
	return &apiAuthenticator{tokens: tokens}
}
