package smtp

import (
	"bufio"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withSendTimeout(t *testing.T, d time.Duration) {
	old := sendTimeout
	sendTimeout = d
	t.Cleanup(func() { sendTimeout = old })
}

func TestSendAlert_TimesOutIfServerNeverResponds(t *testing.T) {
	withSendTimeout(t, 100*time.Millisecond)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Read(make([]byte, 1024))
	}()

	start := time.Now()
	err = SendAlert{
		Server: listener.Addr().String(),
		From:   "a@example.com",
		To:     "b@example.com",
	}.Send(goplum.AlertDetails{
		LastResult: &goplum.Result{},
	})
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	assert.True(t, netErr.Timeout())
	assert.Less(t, time.Since(start), 5*time.Second)
}

type smtpSession struct {
	commands []string
	data     string
}

func startServer(t *testing.T) (string, <-chan smtpSession) {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	sessions := make(chan smtpSession, 1)
	go func() {
		var session smtpSession
		defer func() { sessions <- session }()

		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			session.commands = append(session.commands, line)
			switch {
			case strings.HasPrefix(line, "EHLO"):
				write("250-test")
				write("250 AUTH PLAIN")
			case strings.HasPrefix(line, "AUTH"):
				write("235 ok")
			case line == "DATA":
				write("354 go ahead")
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					session.data += l
				}
				write("250 ok")
			case line == "QUIT":
				write("221 bye")
				return
			default:
				write("250 ok")
			}
		}
	}()

	return listener.Addr().String(), sessions
}

func TestSendAlert_DeliversMessage(t *testing.T) {
	withSendTimeout(t, 5*time.Second)
	addr, sessions := startServer(t)

	err := SendAlert{
		Server:   addr,
		Username: "user",
		Password: "pass",
		From:     "a@example.com",
		To:       "b@example.com",
	}.Send(goplum.AlertDetails{
		LastResult: &goplum.Result{},
	})
	require.NoError(t, err)
	assert.Equal(
		t,
		[]string{
			"EHLO localhost",
			"AUTH PLAIN AHVzZXIAcGFzcw==",
			"MAIL FROM:<a@example.com>",
			"RCPT TO:<b@example.com>",
			"DATA",
			"QUIT",
		},
		(<-sessions).commands,
	)
}

func sendAndParse(t *testing.T, details goplum.AlertDetails) *mail.Message {
	t.Helper()
	withSendTimeout(t, 5*time.Second)
	addr, sessions := startServer(t)

	require.NoError(
		t,
		SendAlert{
			Server:        addr,
			Username:      "user",
			Password:      "pass",
			SubjectPrefix: "Alert: ",
			From:          "a@example.com",
			To:            "b@example.com",
		}.Send(details),
	)

	return parseMessage(t, (<-sessions).data)
}

// parseMessage checks the message is suitable for sending, and returns it with its subject and body decoded.
func parseMessage(t *testing.T, data string) *mail.Message {
	t.Helper()

	assert.NotRegexp(t, `[^\x00-\x7F]`, data)
	for line := range strings.SplitSeq(strings.TrimSuffix(data, "\r\n"), "\r\n") {
		assert.LessOrEqual(t, len(line), 998)
		assert.NotContains(t, line, "\n")
		assert.NotContains(t, line, "\r")
		if strings.Contains(line, "=?utf-8?") {
			assert.LessOrEqual(t, len(line), 76)
		}
	}

	message, err := mail.ReadMessage(strings.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, "1.0", message.Header.Get("MIME-Version"))
	assert.Equal(t, "text/plain; charset=utf-8", message.Header.Get("Content-Type"))
	assert.Equal(t, "quoted-printable", message.Header.Get("Content-Transfer-Encoding"))

	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	require.NoError(t, err)
	message.Header["Subject"] = []string{subject}
	message.Body = quotedprintable.NewReader(message.Body)
	return message
}

func TestSendAlert_KeepsSubjectOnOneLine(t *testing.T) {
	tests := map[string]struct {
		text     string
		expected string
	}{
		"CRLF":      {"one\r\nX-Extra: two\r\n\r\nthree", "Alert: one X-Extra: two  three"},
		"bare LF":   {"one\nX-Extra: two", "Alert: one X-Extra: two"},
		"bare CR":   {"one\rX-Extra: two", "Alert: one X-Extra: two"},
		"no breaks": {"one two", "Alert: one two"},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				message := sendAndParse(
					t,
					goplum.AlertDetails{
						Text:       tt.text,
						LastResult: &goplum.Result{Detail: tt.text},
					},
				)

				assert.Equal(t, tt.expected, message.Header.Get("Subject"))
				assert.Empty(t, message.Header.Get("X-Extra"))
				assert.Equal(t, "a@example.com", message.Header.Get("From"))
				assert.Equal(t, "b@example.com", message.Header.Get("To"))
			},
		)
	}
}

func TestSendAlert_ShortensLongSubjectButNotBody(t *testing.T) {
	detail := strings.Repeat("line of output\n", 100)

	message := sendAndParse(
		t,
		goplum.AlertDetails{
			Text:       detail,
			LastResult: &goplum.Result{Detail: detail},
		},
	)

	subject := message.Header.Get("Subject")
	assert.Len(t, []rune(subject), 200)
	assert.True(t, strings.HasPrefix(subject, "Alert: line of output line of output"), subject)

	body, err := io.ReadAll(message.Body)
	require.NoError(t, err)
	assert.Equal(t, 100, strings.Count(string(body), "line of output"))
}

func TestSendAlert_IncludesLinkInBodyNotSubject(t *testing.T) {
	message := sendAndParse(
		t,
		goplum.AlertDetails{
			Text:       "alert text",
			LastResult: &goplum.Result{},
			Link:       "https://wiki.example.com/runbook",
		},
	)

	assert.Equal(t, "Alert: alert text", message.Header.Get("Subject"))

	body, err := io.ReadAll(message.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "\r\nLink: https://wiki.example.com/runbook\r\n")
}

func TestSendAlert_OmitsLinkLineWithoutLink(t *testing.T) {
	body, err := io.ReadAll(
		sendAndParse(t, goplum.AlertDetails{
			Text:       "alert text",
			LastResult: &goplum.Result{},
		}).Body,
	)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "Link:")
}

func TestSendAlert_IncludesWholeMessageAndDetailInBody(t *testing.T) {
	text := strings.Repeat("long message ", 50) + "end"

	message := sendAndParse(
		t,
		goplum.AlertDetails{
			Text:       text,
			Message:    text,
			LastResult: &goplum.Result{Detail: "original detail"},
		},
	)

	assert.Len(t, []rune(message.Header.Get("Subject")), 200)
	body, err := io.ReadAll(message.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "\r\nCheck message: "+text+"\r\n")
	assert.Contains(t, string(body), "\r\nCheck detail: original detail\r\n")
}

func TestSendAlert_KeepsWarningWithLongDetail(t *testing.T) {
	const warning = "[GROUP ALERT LIMIT REACHED: web]"
	detail := strings.Repeat("a", 300)

	message := sendAndParse(
		t,
		goplum.AlertDetails{
			Text:       detail + " " + warning,
			Warning:    warning,
			LastResult: &goplum.Result{Detail: detail},
		},
	)

	subject := message.Header.Get("Subject")
	assert.Len(t, []rune(subject), 200)
	assert.True(t, strings.HasSuffix(subject, "… "+warning), subject)

	body, err := io.ReadAll(message.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "\r\n"+warning+"\r\n")
	assert.Contains(t, string(body), detail)
}

func TestSendAlert_EncodesNonASCIIAndLongLines(t *testing.T) {
	text := strings.Repeat("déjà vu 🎉 ", 200)

	message := sendAndParse(
		t,
		goplum.AlertDetails{
			Text:       text,
			LastResult: &goplum.Result{Detail: text + "\nnext\rlast"},
		},
	)

	assert.Equal(t, goplum.Truncate("Alert: "+text, 200), message.Header.Get("Subject"))
	body, err := io.ReadAll(message.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "Check message: "+text+"\r\nnext\r\nlast\r\n")
}

func TestSendAlert_UsesMailboxAddressInEnvelope(t *testing.T) {
	tests := map[string]struct {
		configured string
		envelope   string
		header     string
	}{
		"plain":       {"a@example.com", "a@example.com", "a@example.com"},
		"brackets":    {"<a@example.com>", "a@example.com", "<a@example.com>"},
		"name":        {"Goplum <a@example.com>", "a@example.com", `"Goplum" <a@example.com>`},
		"UTF-8 name":  {"Zoë <a@example.com>", "a@example.com", "=?utf-8?q?Zo=C3=AB?= <a@example.com>"},
		"unparseable": {"a..b@example.com", "a..b@example.com", "a..b@example.com"},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				withSendTimeout(t, 5*time.Second)
				addr, sessions := startServer(t)
				alert := SendAlert{
					Server:   addr,
					Username: "user",
					Password: "pass",
					From:     tt.configured,
					To:       tt.configured,
				}
				require.NoError(t, alert.Validate())
				require.NoError(t, alert.Send(goplum.AlertDetails{
					LastResult: &goplum.Result{},
				}))

				session := <-sessions
				assert.Contains(t, session.commands, "MAIL FROM:<"+tt.envelope+">")
				assert.Contains(t, session.commands, "RCPT TO:<"+tt.envelope+">")
				message := parseMessage(t, session.data)
				assert.Equal(t, tt.header, message.Header.Get("From"))
				assert.Equal(t, tt.header, message.Header.Get("To"))
			},
		)
	}
}

func TestSendAlert_ListsSettingsInBody(t *testing.T) {
	type config struct {
		Query   string
		AtLeast *float64 `config:"at_least"`
		AtMost  *float64 `config:"at_most"`
		Auth    struct {
			Password string
		}
	}
	settings := config{Query: "up", AtLeast: new(0.5)}
	settings.Auth.Password = "[redacted]"

	body, err := io.ReadAll(
		sendAndParse(t, goplum.AlertDetails{
			LastResult: &goplum.Result{},
			Config:     settings,
		}).Body,
	)
	require.NoError(t, err)
	assert.Contains(
		t,
		string(body),
		"Check config:\r\n\tat_least = 0.5\r\n\tauth.password = [redacted]\r\n\tquery = up\r\n\r\n",
	)
}

func TestSendAlert_KeepsWarningWithLongPrefix(t *testing.T) {
	const warning = "[GROUP ALERT LIMIT REACHED: web]"

	subject := SendAlert{SubjectPrefix: strings.Repeat("p", 180)}.subject(
		goplum.AlertDetails{Text: strings.Repeat("a", 300) + " " + warning, Warning: warning},
	)
	assert.Len(t, []rune(subject), 200)
	assert.True(t, strings.HasSuffix(subject, "a… "+warning), subject)
}
