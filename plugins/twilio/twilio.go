package twilio

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"chameth.com/goplum"
	"chameth.com/goplum/internal"
)

var client = http.Client{Timeout: 20 * time.Second, CheckRedirect: internal.FollowPOSTRedirects}

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	switch kind {
	case "sms":
		return SmsAlert{}
	case "call":
		return CallAlert{}
	default:
		return nil
	}
}

func (p Plugin) Check(_ string) goplum.Check {
	return nil
}

type BaseAlert struct {
	To    string
	From  string
	Sid   string
	Token string
}

func (b BaseAlert) Validate() error {
	if len(b.To) == 0 {
		return errors.New("missing required argument: to")
	}

	if len(b.From) == 0 {
		return errors.New("missing required argument: from")
	}

	if len(b.Sid) == 0 {
		return errors.New("missing required argument: sid")
	}

	if len(b.Token) == 0 {
		return errors.New("missing required argument: token")
	}

	return nil
}

func (b BaseAlert) post(resource string, values url.Values) error {
	values.Set("To", b.To)
	values.Set("From", b.From)

	req, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		fmt.Sprintf("https://api.twilio.com/2010-04-01/Accounts/%s/%s.json", b.Sid, resource),
		strings.NewReader(values.Encode()),
	)
	if err != nil {
		return err
	}

	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(b.Sid, b.Token)
	res, err := client.Do(req)
	if err != nil {
		return internal.WithoutURL(err)
	}

	defer res.Body.Close()

	if res.StatusCode >= 300 {
		return fmt.Errorf("bad response from Twilio: HTTP %d", res.StatusCode)
	}

	return nil
}

const maxSmsLength = 1600

type SmsAlert struct {
	BaseAlert `config:",squash"`
}

func (s SmsAlert) Send(details goplum.AlertDetails) error {
	return s.post("Messages", url.Values{
		"Body": []string{details.TextWithLink(maxSmsLength)},
	})
}

// maxCallLength keeps calls to a reasonable length. It's also well within Twilio's limit of 4000 characters of TwiML,
// even if every character needs escaping.
const maxCallLength = 600

type CallAlert struct {
	BaseAlert `config:",squash"`
}

func (c CallAlert) Send(details goplum.AlertDetails) error {
	var b bytes.Buffer
	if err := xml.EscapeText(&b, []byte(details.ShortText(maxCallLength))); err != nil {
		return err
	}

	return c.post(
		"Calls",
		url.Values{
			"Twiml": []string{fmt.Sprintf("<Response><Say>Go plum alert: %s</Say></Response>", b.String())},
		},
	)
}
