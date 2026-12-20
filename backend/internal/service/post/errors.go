package post

import (
	"strconv"

	"markpost/internal/config"
	"markpost/internal/service"

	"github.com/nicksnyder/go-i18n/v2/i18n"
)

// Post-domain error codes. Title/body size codes use ParamProvider to surface
// the runtime-configured limits (config.Post.TitleMaxLength /
// BodyMaxBytes) in i18n messages, since the titlesize/bodysize custom
// validators return an empty Param().

var (
	ErrTitleSize = &service.ErrCode{
		Value:       "title_too_long",
		HTTP:        422,
		Message:     &i18n.Message{ID: "error.validation_titlesize", Other: "{{.Field}} exceeds the maximum of {{.Max}} characters"},
		Placeholder: "Max",
		ParamProvider: func() string {
			return strconv.Itoa(config.Get().Post.TitleMaxLength)
		},
	}
	// ErrEmailUnparseable: the submitted bytes are not an RFC 5322 message.
	ErrEmailUnparseable = &service.ErrCode{
		Value:   "email_unparseable",
		HTTP:    422,
		Message: &i18n.Message{ID: "error.validation_email_unparseable", Other: "{{.Field}} is not an RFC 5322 message"},
	}
	// ErrEmailSize bounds the decoded size of a submitted message
	// (config.Post.EmailMaxBytes).
	ErrEmailSize = &service.ErrCode{
		Value:   "email_too_large",
		HTTP:    422,
		Message: &i18n.Message{ID: "error.validation_emailsize", Other: "{{.Field}} exceeds the maximum of {{.Max}} bytes"},
		// Placeholder, ParamProvider — like ErrBodySize, the emailsize validator
		// returns an empty Param().
		Placeholder: "Max",
		ParamProvider: func() string {
			return strconv.FormatInt(int64(config.Get().Post.EmailMaxBytes), 10)
		},
	}
	ErrBodySize = &service.ErrCode{
		Value:       "body_too_large",
		HTTP:        422,
		Message:     &i18n.Message{ID: "error.validation_bodysize", Other: "{{.Field}} exceeds the maximum of {{.Max}} bytes"},
		Placeholder: "Max",
		ParamProvider: func() string {
			return strconv.Itoa(config.Get().Post.BodyMaxBytes)
		},
	}
)
