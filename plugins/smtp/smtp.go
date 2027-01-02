package smtp

import (
	"context"
	"errors"
	"fmt"
	"net"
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

	host, _, _ := net.SplitHostPort(s.Server)
	return xsmtp.SendMail(ctx,
		s.Server,
		smtp.PlainAuth("", s.Username, s.Password, host),
		s.From,
		[]string{s.To},
		[]byte(
			fmt.Sprintf(
				"To: %s\r\nSubject: %s\r\nFrom: %s\r\n\r\n%s\r\n",
				s.To,
				s.subject(details),
				s.From,
				s.body(details),
			),
		),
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
