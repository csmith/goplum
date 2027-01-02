package discord

import (
	"chameth.com/goplum"
	"chameth.com/goplum/internal"
)

const maxContentLength = 2000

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
		"Discord",
		m.Url,
		struct {
			Content string `json:"content"`
		}{
			details.TextWithLink(maxContentLength),
		},
	)
}

func (m MessageAlert) Validate() error {
	return internal.ValidateHTTPURL(m.Url)
}
