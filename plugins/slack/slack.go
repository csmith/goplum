package slack

import (
	"chameth.com/goplum"
	"chameth.com/goplum/internal"
)

const maxTextLength = 40000

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	switch kind {
	case "message":
		return MessageAlert{}
	default:
		return nil
	}
}

func (p Plugin) Check(_ string) goplum.Check {
	return nil
}

type MessageAlert struct {
	Url string
}

func (m MessageAlert) Send(details goplum.AlertDetails) error {
	return internal.PostJSON(
		"Slack",
		m.Url,
		struct {
			Text string `json:"text"`
		}{
			details.TextWithLink(maxTextLength),
		},
	)
}

func (m MessageAlert) Validate() error {
	return internal.ValidateHTTPURL(m.Url)
}
