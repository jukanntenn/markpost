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
}

type feishuCardTitle struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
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
}

type feishuCardTextElem struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
	// Lines caps the lines a plain_text div shows; what runs past is ellipsized.
	Lines     int    `json:"lines,omitempty"`
	TextSize  string `json:"text_size,omitempty"`
	TextColor string `json:"text_color,omitempty"`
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
	NotifyType  post.NotifyType
}

// emailCardPreviewLines caps the excerpt an email card shows.
const emailCardPreviewLines = 5

// feishuCardTemplates are the header colours of the notify types, the same
// ones mailrise's own Feishu cards use.
var feishuCardTemplates = map[post.NotifyType]string{
	post.NotifyTypeInfo:    "blue",
	post.NotifyTypeSuccess: "green",
	post.NotifyTypeWarning: "orange",
	post.NotifyTypeFailure: "red",
}

const emailCardSummaryMaxRunes = 80

// SendCard posts an interactive card message to the given Feishu webhook URL.
func (c *FeishuClient) SendCard(ctx context.Context, params CardDeliveryParams) error {
	resolvedCardLinkURL := resolveCardLinkURL(params)
	showFooter := resolvedCardLinkURL != params.PostURL && params.PostURL != ""

	var elements []feishuCardElement
	var summary *feishuCardSummary
	header := feishuCardHeader{
		Title: feishuCardTitle{
			Tag:     "plain_text",
			Content: params.PostTitle,
		},
	}
	buttonLabel := "View Post"

	if email := params.Email; email != nil {
		elements = emailCardElements(params, *email)
		sender := email.FromAddress
		if email.FromName != "" {
			sender = email.FromName
			if email.FromAddress != "" {
				sender += " · " + email.FromAddress
			}
		}
		header.Subtitle = &feishuCardTitle{Tag: "plain_text", Content: sender}
		header.Template = feishuCardTemplates[email.NotifyType]
		buttonLabel = "View Email"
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
	}

	if showFooter {
		if params.Email != nil {
			// The rule separates the message from what leads out of it.
			elements = append(elements, feishuCardElement{Tag: "hr"})
		}
		button := feishuCardElement{
			Tag: "button",
			Text: &feishuCardTextElem{
				Tag:     "plain_text",
				Content: buttonLabel,
			},
			URL:        params.PostURL,
			ButtonType: "primary",
		}
		if params.Email != nil {
			button.Width = "fill"
		}
		elements = append(elements, button)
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

// emailCardElements is the body of an email card: its excerpt, then who the
// message was sent to. Every text is a plain_text div: the excerpt and the
// addresses come from the message, and lark_md would read markup out of them.
// The chat already shows when the card arrived, so the card carries no time.
func emailCardElements(params CardDeliveryParams, email EmailCardParams) []feishuCardElement {
	elements := make([]feishuCardElement, 0, 3)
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
	if to := strings.TrimSpace(email.ToAddrs); to != "" {
		elements = append(elements, feishuCardElement{
			Tag: "div",
			Text: &feishuCardTextElem{
				Tag:       "plain_text",
				Content:   "to " + to,
				TextSize:  "notation",
				TextColor: "grey",
			},
		})
	}
	return elements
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
