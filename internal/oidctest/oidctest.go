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

	signer   jose.Signer
	idSigner jose.Signer
}

// NewIssuer starts an issuer that is shut down when the test ends.
func NewIssuer(t *testing.T) *Issuer {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	newSigner := func(typ jose.ContentType) jose.Signer {
		signer, err := jose.NewSigner(
			jose.SigningKey{
				Algorithm: jose.RS256,
				Key:       jose.JSONWebKey{Key: key, KeyID: "test"},
			},
			(&jose.SignerOptions{}).WithType(typ),
		)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}

	i := &Issuer{signer: newSigner("at+jwt"), idSigner: newSigner("JWT")}

	mux := http.NewServeMux()
	mux.HandleFunc(
		"GET /.well-known/openid-configuration",
		func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(
				t,
				w,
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
			writeJSON(
				t,
				w,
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

func writeJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()

	b, err := json.Marshal(value)
	if err != nil {
		t.Errorf("unable to encode response: %v", err)
		return
	}
	_, _ = w.Write(b)
}

// Token signs an access token from this issuer for the audience, valid for the next hour.
func (i *Issuer) Token(t *testing.T, audience string) string {
	t.Helper()
	return i.Sign(t, validClaims(i.URL, audience))
}

// IDToken signs an ID token from this issuer for the audience, valid for the next hour.
func (i *Issuer) IDToken(t *testing.T, audience string) string {
	t.Helper()
	return sign(t, i.idSigner, validClaims(i.URL, audience))
}

func validClaims(issuer, audience string) jwt.Claims {
	now := time.Now()
	return jwt.Claims{
		Issuer:   issuer,
		Subject:  "user",
		Audience: jwt.Audience{audience},
		IssuedAt: jwt.NewNumericDate(now),
		Expiry:   jwt.NewNumericDate(now.Add(time.Hour)),
	}
}

// Sign signs an access token with the given claims.
func (i *Issuer) Sign(t *testing.T, claims jwt.Claims) string {
	t.Helper()
	return sign(t, i.signer, claims)
}

func sign(t *testing.T, signer jose.Signer, claims jwt.Claims) string {
	t.Helper()

	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}
