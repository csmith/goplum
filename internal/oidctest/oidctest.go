package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Issuer serves a discovery document and key set, and signs tokens with its key.
type Issuer struct {
	*httptest.Server

	signer jose.Signer
}

// NewIssuer starts an issuer that is shut down when the test ends.
func NewIssuer(t *testing.T) *Issuer {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	signer, err := jose.NewSigner(
		jose.SigningKey{
			Algorithm: jose.RS256,
			Key:       jose.JSONWebKey{Key: key, KeyID: "test"},
		},
		(&jose.SignerOptions{}).WithType("at+jwt"),
	)
	if err != nil {
		t.Fatal(err)
	}

	i := &Issuer{signer: signer}

	mux := http.NewServeMux()
	mux.HandleFunc(
		"GET /.well-known/openid-configuration",
		func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(
				map[string]any{
					"issuer":                                i.URL,
					"jwks_uri":                              i.URL + "/keys",
					"id_token_signing_alg_values_supported": []string{"RS256"},
				},
			)
		},
	)
	mux.HandleFunc(
		"GET /keys",
		func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(
				jose.JSONWebKeySet{
					Keys: []jose.JSONWebKey{
						{Key: key.Public(), KeyID: "test", Algorithm: "RS256", Use: "sig"},
					},
				},
			)
		},
	)

	i.Server = httptest.NewServer(mux)
	t.Cleanup(i.Close)
	return i
}

// Token signs a token from this issuer for the audience, valid for the next hour.
func (i *Issuer) Token(t *testing.T, audience string) string {
	t.Helper()

	now := time.Now()
	return i.Sign(
		t,
		jwt.Claims{
			Issuer:   i.URL,
			Subject:  "user",
			Audience: jwt.Audience{audience},
			IssuedAt: jwt.NewNumericDate(now),
			Expiry:   jwt.NewNumericDate(now.Add(time.Hour)),
		},
	)
}

// Sign signs a token with the given claims.
func (i *Issuer) Sign(t *testing.T, claims jwt.Claims) string {
	t.Helper()

	token, err := jwt.Signed(i.signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}
