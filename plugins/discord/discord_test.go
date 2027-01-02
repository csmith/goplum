package discord

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSend_KeepsLinkWithinContentLimit(t *testing.T) {
	var payload struct {
		Content string `json:"content"`
	}
	server := httptest.NewServer(
		http.HandlerFunc(
			func(_ http.ResponseWriter, r *http.Request) {
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			},
		),
	)
	defer server.Close()

	link := "https://example.com/runbook"
	require.NoError(
		t,
		MessageAlert{Url: server.URL}.Send(goplum.AlertDetails{Text: strings.Repeat("a", 3000), Link: link}),
	)

	assert.True(t, strings.HasSuffix(payload.Content, "\n"+link))
	assert.Equal(t, 2000, utf8.RuneCountInString(payload.Content))
}

func TestValidate_ChecksURLWithoutRevealingIt(t *testing.T) {
	require.NoError(t, MessageAlert{Url: "https://example.com/hook"}.Validate())

	for _, url := range []string{
		"",
		"example.com/secret-token",
		"ftp://example.com/secret-token",
		"http://bad host/secret-token",
	} {
		err := MessageAlert{Url: url}.Validate()
		require.Error(t, err, url)
		assert.NotContains(t, err.Error(), "secret-token")
	}
}

func TestSend_RejectsRedirectToGet(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("POST /hook", http.RedirectHandler("/login", http.StatusFound))
	mux.HandleFunc("GET /login", func(http.ResponseWriter, *http.Request) {})
	server := httptest.NewServer(mux)
	defer server.Close()

	err := MessageAlert{Url: server.URL + "/hook"}.Send(goplum.AlertDetails{Text: "test"})
	require.ErrorContains(t, err, "bad response from Discord: HTTP 302")
}

func TestSend_ErrorsOmitURL(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()

	for _, url := range []string{server.URL + "/secret-token", "http://bad host/secret-token"} {
		err := MessageAlert{Url: url}.Send(goplum.AlertDetails{Text: "test"})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret-token")
	}
}
