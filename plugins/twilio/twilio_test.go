package twilio

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func captureForm(t *testing.T) *url.Values {
	t.Helper()

	form := &url.Values{}
	old := client.Transport
	client.Transport = roundTripFunc(
		func(r *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			*form, err = url.ParseQuery(string(body))
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, nil
		},
	)
	t.Cleanup(func() { client.Transport = old })

	return form
}

func TestSmsAlert_AppendsLink(t *testing.T) {
	form := captureForm(t)
	link := "https://example.com/runbook"

	require.NoError(t, SmsAlert{}.Send(goplum.AlertDetails{Text: "alert", Link: link}))

	assert.Equal(t, "alert\n"+link, form.Get("Body"))
}

func TestSmsAlert_KeepsLinkWithinBodyLimit(t *testing.T) {
	form := captureForm(t)
	link := "https://example.com/runbook"

	require.NoError(t, SmsAlert{}.Send(goplum.AlertDetails{Text: strings.Repeat("a", 3000), Link: link}))

	assert.True(t, strings.HasSuffix(form.Get("Body"), "\n"+link))
	assert.Equal(t, 1600, utf8.RuneCountInString(form.Get("Body")))
}

func TestCallAlert_DoesNotReadOutLink(t *testing.T) {
	form := captureForm(t)

	require.NoError(t, CallAlert{}.Send(goplum.AlertDetails{Text: "alert", Link: "https://example.com/runbook"}))

	assert.Contains(t, form.Get("Twiml"), "alert")
	assert.NotContains(t, form.Get("Twiml"), "example.com")
}

func TestCallAlert_KeepsTwimlWithinLimit(t *testing.T) {
	form := captureForm(t)

	require.NoError(t, CallAlert{}.Send(goplum.AlertDetails{Text: strings.Repeat("\"", 5000)}))

	twiml := form.Get("Twiml")
	assert.LessOrEqual(t, utf8.RuneCountInString(twiml), 4000)
	assert.Equal(t, 599, strings.Count(twiml, "&#34;"))
	assert.True(t, strings.HasSuffix(twiml, "…</Say></Response>"), twiml)
}

func TestAlerts_PostToTheirOwnEndpoints(t *testing.T) {
	var got *http.Request
	old := client.Transport
	client.Transport = roundTripFunc(
		func(r *http.Request) (*http.Response, error) {
			got = r
			return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, r.ParseForm()
		},
	)
	defer func() { client.Transport = old }()

	base := BaseAlert{To: "+2", From: "+1", Sid: "sid", Token: "token"}
	for resource, alert := range map[string]goplum.Alert{
		"Messages": SmsAlert{BaseAlert: base},
		"Calls":    CallAlert{BaseAlert: base},
	} {
		require.NoError(t, alert.Send(goplum.AlertDetails{Text: "test"}))

		assert.Equal(t, "https://api.twilio.com/2010-04-01/Accounts/sid/"+resource+".json", got.URL.String())
		assert.Equal(t, "+2", got.PostForm.Get("To"))
		assert.Equal(t, "+1", got.PostForm.Get("From"))
		username, password, _ := got.BasicAuth()
		assert.Equal(t, "sid", username)
		assert.Equal(t, "token", password)
	}
}

func TestAlerts_RejectRedirectToGet(t *testing.T) {
	old := client.Transport
	client.Transport = roundTripFunc(
		func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet {
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}
			return &http.Response{
				StatusCode: http.StatusFound,
				Header: http.Header{
					"Location": []string{"/login"},
				},
				Body: http.NoBody,
			}, nil
		},
	)
	defer func() { client.Transport = old }()

	for name, alert := range map[string]goplum.Alert{
		"sms":  SmsAlert{},
		"call": CallAlert{},
	} {
		require.ErrorContains(t, alert.Send(goplum.AlertDetails{Text: "test"}), "HTTP 302", name)
	}
}
