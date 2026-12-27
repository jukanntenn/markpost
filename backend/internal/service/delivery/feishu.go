// Package delivery provides delivery channel business logic and services.
package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/template"
	"time"

	"markpost/internal/domain/delivery"
	"markpost/internal/domain/post"
)

// FeishuClient sends messages to Feishu webhook URLs.
type FeishuClient struct {
	httpClient *http.Client
}

// NewFeishuClient creates a FeishuClient with the given request timeout.
func NewFeishuClient(timeout time.Duration) *FeishuClient {
	return &FeishuClient{
		httpClient: &http.Client{Timeout: timeout},
	}
}

type feishuCardPayload struct {
	Schema string `json:"schema"`
	Config struct {
		UpdateMulti bool               `json:"update_multi"`
		Summary     *feishuCardSummary `json:"summary,omitempty"`
	} `json:"config"`
	CardLink *feishuCardLink  `json:"card_link,omitempty"`
	Header   feishuCardHeader `json:"header"`
	Body     feishuCardBody   `json:"body"`
}

// feishuCardSummary is the preview a chat list shows for the card.
type feishuCardSummary struct {
	Content string `json:"content"`
}

type feishuCardLink struct {
	URL string `json:"url"`
}

type feishuCardHeader struct {
	Title    feishuCardTitle  `json:"title"`
	Subtitle *feishuCardTitle `json:"subtitle,omitempty"`
	// Template is the header's colour theme.
	Template string `json:"template,omitempty"`
	// Icon is the picture before the title, and TextTagList the labels after it.
	Icon        *feishuCardIcon     `json:"icon,omitempty"`
	TextTagList []feishuCardTextTag `json:"text_tag_list,omitempty"`
}

type feishuCardTitle struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

// feishuCardIcon is a picture from Feishu's icon library, in one of its colours.
type feishuCardIcon struct {
	Tag   string `json:"tag"`
	Token string `json:"token"`
	Color string `json:"color,omitempty"`
}

// feishuCardTextTag is a label in a small coloured box after the title.
type feishuCardTextTag struct {
	Tag   string          `json:"tag"`
	Text  feishuCardTitle `json:"text"`
	Color string          `json:"color"`
}

type feishuCardBody struct {
	Elements []feishuCardElement `json:"elements"`
}

type feishuCardElement struct {
	Tag        string              `json:"tag"`
	Content    string              `json:"content,omitempty"`
	Text       *feishuCardTextElem `json:"text,omitempty"`
	URL        string              `json:"url,omitempty"`
	ButtonType string              `json:"type,omitempty"`
	Width      string              `json:"width,omitempty"`
	// Fields is a div's two-column grid of short texts.
	Fields []feishuCardField `json:"fields,omitempty"`
}

// feishuCardField is one cell of a div's two-column grid. A short field takes
// half a row, so two of them share one.
type feishuCardField struct {
	IsShort bool               `json:"is_short"`
	Text    feishuCardTextElem `json:"text"`
}

type feishuCardTextElem struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
	// Lines caps the lines a plain_text div shows; what runs past is ellipsized.
	Lines     int    `json:"lines,omitempty"`
	TextSize  string `json:"text_size,omitempty"`
	TextColor string `json:"text_color,omitempty"`
	TextAlign string `json:"text_align,omitempty"`
}

// SendText posts a text message to the given Feishu webhook URL.
func (c *FeishuClient) SendText(ctx context.Context, webhookURL string, text string) error {
	payload := map[string]any{
		"msg_type": "text",
		"content": map[string]any{
			"text": text,
		},
	}
	return c.sendRequest(ctx, webhookURL, payload)
}

// CardDeliveryParams holds the parameters for sending a Feishu card message.
type CardDeliveryParams struct {
	WebhookURL  string
	CardLinkURL string
	PostURL     string
	PostTitle   string
	BodyPreview string
	PostQID     string
	// SiteURL is where the card's signature links: the deployment's public
	// address, or the project's repository.
	SiteURL string
	// Email is set for an email post, and changes the card into the form an
	// email notification takes: the sender under the subject, the excerpt as
	// plain text, and the header colour of the message's notify type.
	Email *EmailCardParams
}

// EmailCardParams is what an email post's card shows beyond the post itself.
type EmailCardParams struct {
	FromName    string
	FromAddress string
	ToAddrs     string
	CcAddrs     string
	NotifyType  post.NotifyType
}

// emailCardPreviewLines caps the excerpt an email card shows.
const emailCardPreviewLines = 5

// emailCardIconToken is the envelope of Feishu's card icon library.
const emailCardIconToken = "mail_outlined"

// emailCardStyle is how a notify type colours an email card: the header theme
// — the same colours mailrise's own Feishu cards use — and the label that
// names the type in words, for a reader who cannot tell the colours apart.
type emailCardStyle struct {
	template string
	label    string
}

var emailCardStyles = map[post.NotifyType]emailCardStyle{
	post.NotifyTypeInfo:    {template: "blue", label: "INFO"},
	post.NotifyTypeSuccess: {template: "green", label: "SUCCESS"},
	post.NotifyTypeWarning: {template: "orange", label: "WARNING"},
	post.NotifyTypeFailure: {template: "red", label: "FAILURE"},
}

const emailCardSummaryMaxRunes = 80

// SendCard posts an interactive card message to the given Feishu webhook URL.
func (c *FeishuClient) SendCard(ctx context.Context, params CardDeliveryParams) error {
	resolvedCardLinkURL := resolveCardLinkURL(params)

	var elements []feishuCardElement
	var summary *feishuCardSummary
	header := feishuCardHeader{
		Title: feishuCardTitle{
			Tag:     "plain_text",
			Content: params.PostTitle,
		},
	}

	if email := params.Email; email != nil {
		style := emailCardStyles[email.NotifyType]
		sender := email.FromAddress
		if email.FromName != "" {
			sender = email.FromName
			if email.FromAddress != "" {
				sender += " · " + email.FromAddress
			}
		}
		header.Subtitle = &feishuCardTitle{Tag: "plain_text", Content: sender}
		header.Template = style.template
		header.Icon = &feishuCardIcon{Tag: "standard_icon", Token: emailCardIconToken, Color: style.template}
		header.TextTagList = []feishuCardTextTag{{
			Tag:   "text_tag",
			Text:  feishuCardTitle{Tag: "plain_text", Content: style.label},
			Color: style.template,
		}}
		elements = emailCardElements(params, *email)

		lead := truncateRunes(email.FromName, emailCardSummaryMaxRunes)
		if lead == "" {
			lead = truncateRunes(email.FromAddress, emailCardSummaryMaxRunes)
		}
		summary = &feishuCardSummary{Content: truncateRunes(lead+": "+params.PostTitle, emailCardSummaryMaxRunes)}
	} else {
		elements = make([]feishuCardElement, 0)
		if params.BodyPreview != "" {
			elements = append(elements, feishuCardElement{
				Tag:     "markdown",
				Content: params.BodyPreview,
			})
		}
		// A card that is itself the link needs no second way out of it.
		if resolvedCardLinkURL != params.PostURL && params.PostURL != "" {
			elements = append(elements, feishuCardElement{
				Tag: "button",
				Text: &feishuCardTextElem{
					Tag:     "plain_text",
					Content: "View Post",
				},
				URL:        params.PostURL,
				ButtonType: "primary",
			})
		}
	}

	card := feishuCardPayload{
		Schema: "2.0",
		Config: struct {
			UpdateMulti bool               `json:"update_multi"`
			Summary     *feishuCardSummary `json:"summary,omitempty"`
		}{UpdateMulti: true, Summary: summary},
		Header: header,
		Body: feishuCardBody{
			Elements: elements,
		},
	}

	if resolvedCardLinkURL != "" {
		card.CardLink = &feishuCardLink{URL: resolvedCardLinkURL}
	}

	payload := map[string]any{
		"msg_type": "interactive",
		"card":     card,
	}
	return c.sendRequest(ctx, params.WebhookURL, payload)
}

// emailCardElements is the body of an email card: its excerpt, who received
// the message, the way into the full message, and the signature. The excerpt
// and the addresses are plain_text: they come from the message, and lark_md
// would read markup out of them. The chat already shows when the card arrived,
// so the card carries no time.
func emailCardElements(params CardDeliveryParams, email EmailCardParams) []feishuCardElement {
	elements := make([]feishuCardElement, 0, 5)
	if preview := strings.TrimSpace(params.BodyPreview); preview != "" {
		elements = append(elements, feishuCardElement{
			Tag: "div",
			Text: &feishuCardTextElem{
				Tag:     "plain_text",
				Content: preview,
				Lines:   emailCardPreviewLines,
			},
		})
	}
	if fields := recipientFields(email); len(fields) > 0 {
		elements = append(elements, feishuCardElement{Tag: "div", Fields: fields})
	}
	// The card itself may link elsewhere, so the way to the message is spelled
	// out: a whole card that links is not something a reader can see.
	elements = append(elements,
		feishuCardElement{
			Tag: "button",
			Text: &feishuCardTextElem{
				Tag:     "plain_text",
				Content: "View full email",
			},
			URL:        params.PostURL,
			ButtonType: "primary",
			Width:      "fill",
		},
		feishuCardElement{Tag: "hr"},
		feishuCardElement{
			Tag: "div",
			Text: &feishuCardTextElem{
				Tag:       "lark_md",
				Content:   "Powered by [Markpost](" + params.SiteURL + ")",
				TextSize:  "notation",
				TextColor: "grey",
				TextAlign: "center",
			},
		},
	)
	return elements
}

// recipientFields is the grid of who received the message: TO, and CC where the
// message names any. Each takes half a row.
func recipientFields(email EmailCardParams) []feishuCardField {
	var fields []feishuCardField
	for _, recipients := range []struct{ label, addrs string }{
		{"TO    ", email.ToAddrs},
		{"CC    ", email.CcAddrs},
	} {
		if addrs := strings.TrimSpace(recipients.addrs); addrs != "" {
			fields = append(fields, feishuCardField{
				IsShort: true,
				Text:    feishuCardTextElem{Tag: "plain_text", Content: recipients.label + addrs},
			})
		}
	}
	return fields
}

func resolveCardLinkURL(params CardDeliveryParams) string {
	if strings.TrimSpace(params.CardLinkURL) == "" {
		return params.PostURL
	}
	tmpl, err := template.New("card_link").Parse(params.CardLinkURL)
	if err != nil {
		return params.PostURL
	}
	var buf bytes.Buffer
	data := map[string]string{"QID": params.PostQID}
	if err := tmpl.Execute(&buf, data); err != nil {
		return params.PostURL
	}
	return buf.String()
}

func (c *FeishuClient) sendRequest(ctx context.Context, webhookURL string, payload any) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return newDeliveryError(CategoryInternal, false, fmt.Errorf("feishu marshal payload: %w", err))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return newDeliveryError(CategoryInternal, false, fmt.Errorf("feishu create request: %w", err))
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return newDeliveryError(CategoryNetwork, true, fmt.Errorf("feishu request failed: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		cat, retry := classifyHTTPStatus(resp.StatusCode)
		return newDeliveryError(cat, retry, fmt.Errorf("feishu webhook status=%d body=%s", resp.StatusCode, string(b)))
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return newDeliveryError(CategoryNetwork, true, fmt.Errorf("feishu read response: %w", err))
	}

	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if json.Unmarshal(respBody, &result) == nil && result.Code != 0 {
		cat, retry := classifyFeishuCode(result.Code)
		return newDeliveryError(cat, retry, fmt.Errorf("feishu api code=%d msg=%s", result.Code, result.Msg))
	}

	return nil
}

func feishuWebhookFromChannel(ch delivery.Channel) string {
	return ch.Configuration.Feishu().WebhookURL
}

func feishuCardLinkURLFromChannel(ch delivery.Channel) string {
	return ch.Configuration.Feishu().CardLinkURL
}
