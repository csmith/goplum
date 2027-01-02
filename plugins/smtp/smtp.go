package smtp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"chameth.com/goplum"
	xsmtp "chameth.com/x/smtp"
	"github.com/go-viper/mapstructure/v2"
)

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	switch kind {
	case "send":
		return SendAlert{
			SubjectPrefix: "Goplum alert: ",
		}
	default:
		return nil
	}
}

func (p Plugin) Check(_ string) goplum.Check {
	return nil
}

type SendAlert struct {
	Server        string
	Username      string
	Password      string
	SubjectPrefix string `config:"subject_prefix"`
	From          string
	To            string
}

func (s SendAlert) Send(details goplum.AlertDetails) error {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()

	message, err := s.message(details)
	if err != nil {
		return err
	}

	_, fromAddress := mailbox(s.From)
	_, toAddress := mailbox(s.To)
	host, _, _ := net.SplitHostPort(s.Server)
	return xsmtp.SendMail(ctx,
		s.Server,
		smtp.PlainAuth("", s.Username, s.Password, host),
		fromAddress,
		[]string{toAddress},
		message,
	)
}

var sendTimeout = 20 * time.Second

var basicEmailRegex = regexp.MustCompile(`^[^@]+@[^@]+$`)

func (s SendAlert) Validate() error {
	if _, _, err := net.SplitHostPort(s.Server); err != nil {
		return fmt.Errorf("invalid server: %v", err)
	}

	if !basicEmailRegex.MatchString(s.From) {
		return errors.New("invalid from address")
	}

	if !basicEmailRegex.MatchString(s.To) {
		return errors.New("invalid to address")
	}

	return nil
}

func (s SendAlert) message(details goplum.AlertDetails) ([]byte, error) {
	from, _ := mailbox(s.From)
	to, _ := mailbox(s.To)

	var b bytes.Buffer
	fmt.Fprintf(
		&b,
		"To:%s\r\nSubject:%s\r\nFrom:%s\r\n",
		fold(to),
		fold(mime.QEncoding.Encode("utf-8", s.subject(details))),
		fold(from),
	)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")

	w := quotedprintable.NewWriter(&b)
	if _, err := io.WriteString(w, s.body(details)+"\r\n"); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// fold puts each encoded word of a header's value on its own line, as lines that have them are limited to 76 characters
// and a word may take up 75. Values that aren't encoded are short enough to stay on one line.
func fold(value string) string {
	if !strings.HasPrefix(value, "=?") {
		return " " + value
	}
	return "\r\n " + strings.ReplaceAll(value, "?= =?", "?=\r\n =?")
}

// mailbox returns an address as it should appear in a header, and as it should appear in the envelope. Addresses that
// can't be parsed are used as they are, as some servers may accept them.
func mailbox(configured string) (header, envelope string) {
	address, err := mail.ParseAddress(configured)
	if err != nil {
		return configured, configured
	}
	if address.Name == "" {
		return configured, address.Address
	}
	return address.String(), address.Address
}

const (
	maxSubjectLength = 200
	minSubjectText   = 100 // even if a long prefix means it's then cut off
)

var lineBreaks = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")

// subject fits on a single header line. The full check detail is still available in the message body.
func (s SendAlert) subject(details goplum.AlertDetails) string {
	return goplum.Truncate(
		lineBreaks.Replace(
			s.SubjectPrefix+
				details.ShortText(max(maxSubjectLength-utf8.RuneCountInString(s.SubjectPrefix), minSubjectText)),
		),
		maxSubjectLength,
	)
}

func (s SendAlert) body(details goplum.AlertDetails) string {
	settings := make(map[string]any)
	dec, _ := mapstructure.NewDecoder(
		&mapstructure.DecoderConfig{
			TagName:          "config",
			Result:           &settings,
			WeaklyTypedInput: true,
		},
	)
	_ = dec.Decode(details.Config)

	config := strings.Builder{}
	for k, v := range settings {
		config.WriteString(fmt.Sprintf("\t%s = %v\r\n", k, v))
	}

	link := ""
	if details.Link != "" {
		link = fmt.Sprintf("Link: %s\r\n\r\n", details.Link)
	}

	warning := ""
	if details.Warning != "" {
		warning = details.Warning + "\r\n\r\n"
	}

	message, detail := details.LastResult.Detail, ""
	if details.Message != "" {
		message = details.Message
		if details.LastResult.Detail != "" {
			detail = fmt.Sprintf("Check detail: %s\r\n\r\n", details.LastResult.Detail)
		}
	}

	return fmt.Sprintf(
		"Check '%s' (type %s) is now %s (was: %s).\r\n\r\n%sCheck message: %s\r\n\r\n%s%sCheck config:\r\n%s\r\n",
		details.Name,
		details.Type,
		details.NewState,
		details.PreviousState,
		warning,
		message,
		detail,
		link,
		config.String(),
	)
}
