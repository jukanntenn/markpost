// Package delivery provides delivery channel business logic and services.
package delivery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"markpost/internal/config"
	"markpost/internal/domain/delivery"
	"markpost/internal/domain/post"
)

// PostDeliveryService is the Sender implementation for Feishu channels: it
// builds the card payload from the post + channel and issues the webhook call.
// Channel matching/filtering happens at enqueue time (in Dispatcher.Enqueue),
// so Send only handles a single already-resolved channel.
type PostDeliveryService struct {
	feishu *FeishuClient
	emails post.EmailReader
}

// NewPostDeliveryService creates a PostDeliveryService using the configured
// Feishu request timeout.
func NewPostDeliveryService() *PostDeliveryService {
	cfg := config.Get()
	return &PostDeliveryService{
		feishu: NewFeishuClient(cfg.Delivery.RequestTimeout),
	}
}

// WithEmailReader injects the reader an email post's card is built from.
func (s *PostDeliveryService) WithEmailReader(r post.EmailReader) *PostDeliveryService {
	s.emails = r
	return s
}

// Send dispatches a Feishu card for the given post to the given channel. Any
// non-nil error causes the dispatcher to apply backoff or fail the attempt.
func (s *PostDeliveryService) Send(ctx context.Context, p *post.Post, channel *delivery.Channel) error {
	switch channel.Kind {
	case delivery.ChannelKindFeishu:
		cfg := config.Get()
		postURL := buildPostURL(cfg.Server.PublicURL, cfg.Server.Host, cfg.Server.Port, p.QID)
		params := CardDeliveryParams{
			WebhookURL:  feishuWebhookFromChannel(*channel),
			CardLinkURL: feishuCardLinkURLFromChannel(*channel),
			PostURL:     postURL,
			PostTitle:   p.Title,
			BodyPreview: buildBodyPreview(p.Body, cfg.Delivery.BodyPreviewChars),
			PostQID:     p.QID,
			SiteURL:     config.SiteURL(),
		}
		if p.Kind == post.KindEmail {
			email, err := s.emailCardParams(ctx, p)
			if err != nil {
				return err
			}
			params.Email = email
		}
		return s.feishu.SendCard(ctx, params)
	default:
		return errUnsupportedChannelKind{kind: string(channel.Kind)}
	}
}

// emailCardParams reads what an email post's card shows beyond the post.
func (s *PostDeliveryService) emailCardParams(ctx context.Context, p *post.Post) (*EmailCardParams, error) {
	if s.emails == nil {
		return nil, newDeliveryError(CategoryInternal, false, errNoEmailReader)
	}
	e, err := s.emails.GetEmailByPostID(ctx, p.ID)
	if err != nil {
		return nil, newDeliveryError(CategoryInternal, false, fmt.Errorf("get email of post id=%d: %w", p.ID, err))
	}
	return &EmailCardParams{
		FromName:    e.FromName,
		FromAddress: e.FromAddress,
		ToAddrs:     e.ToAddrs,
		CcAddrs:     e.CcAddrs,
		NotifyType:  post.ParseNotifyType(string(e.NotifyType)),
	}, nil
}

// SendTest sends a fixed diagnostic card to the channel so the user can verify
// the webhook configuration is working without publishing a post. It is
// fire-and-forget: it does not enter the retry queue and does not write a
// delivery_history row.
func (s *PostDeliveryService) SendTest(ctx context.Context, channel *delivery.Channel) error {
	switch channel.Kind {
	case delivery.ChannelKindFeishu:
		return s.feishu.SendCard(ctx, CardDeliveryParams{
			WebhookURL:  feishuWebhookFromChannel(*channel),
			CardLinkURL: feishuCardLinkURLFromChannel(*channel),
			PostTitle:   testCardTitle,
			BodyPreview: testCardBody,
		})
	default:
		return errUnsupportedChannelKind{kind: string(channel.Kind)}
	}
}

const (
	testCardTitle = "Markpost test message"
	testCardBody  = "This is a test delivery from Markpost to confirm the channel is configured correctly."
)

var errNoEmailReader = errors.New("email posts have no email reader")

type errUnsupportedChannelKind struct{ kind string }

func (e errUnsupportedChannelKind) Error() string { return "unsupported channel kind: " + e.kind }

func buildBodyPreview(body string, maxChars int) string {
	full := stripImages(strings.TrimSpace(body))
	preview := truncateRunes(full, maxChars)
	if preview != "" && preview != full {
		preview += "…"
	}
	return preview
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}

	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func buildPostURL(publicURL string, host string, port uint16, qid string) string {
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if base == "" {
		h := strings.TrimSpace(host)
		if h == "" || h == "0.0.0.0" {
			h = "127.0.0.1"
		}
		base = "http://" + net.JoinHostPort(h, strconv.Itoa(int(port)))
	}

	if strings.TrimSpace(qid) == "" {
		return base
	}
	return base + "/" + strings.TrimLeft(qid, "/")
}
