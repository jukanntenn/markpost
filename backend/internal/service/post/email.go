package post

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"regexp"
	"strings"
	"time"

	"markpost/internal/config"
	"markpost/internal/domain"
	"markpost/internal/domain/post"
	"markpost/internal/service"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jhillyerd/enmime/v2"
	"golang.org/x/net/html/charset"
)

// emailExcerptMaxRunes caps the plain-text excerpt stored in an email post's
// Body. The excerpt feeds the Feishu card, the post list and title/body search;
// the full message stays in post_emails.
const emailExcerptMaxRunes = 2000

const emailNoSubject = "(no subject)"

// headerWordDecoder decodes RFC 2047 encoded-words in header values. The
// charset reader covers everything beyond UTF-8 and Latin-1 (GB2312, Shift_JIS,
// ...), which machine mail still sends.
var headerWordDecoder = &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}

var errNotAnEmail = errors.New("not an RFC 5322 message")

var errEmailPostsUnavailable = errors.New("email post repository is not configured")

// emailMessage is what markpost takes from an RFC 5322 message when it is
// ingested.
type emailMessage struct {
	subject     string
	messageID   string
	text        string // the plain-text part, or what enmime converted the HTML part to
	fromName    string
	fromAddress string
	toAddrs     string
	ccAddrs     string
	sentAt      *time.Time
}

// parseEmail reads the header fields and the plain-text body of a message.
func parseEmail(raw []byte) (*emailMessage, error) {
	env, err := readEnvelope(raw)
	if err != nil {
		return nil, err
	}

	msg := &emailMessage{
		subject:   decodeHeaderWord(env.GetHeader("Subject")),
		messageID: strings.Trim(strings.TrimSpace(env.GetHeader("Message-ID")), "<>"),
		text:      normalizeLineBreaks(env.Text),
		toAddrs:   addressListDisplay(env, "To"),
		ccAddrs:   addressListDisplay(env, "Cc"),
	}
	if from, err := env.AddressList("From"); err == nil && len(from) > 0 && from[0] != nil {
		msg.fromName = from[0].Name
		msg.fromAddress = from[0].Address
	} else if raw := strings.TrimSpace(env.GetHeader("From")); raw != "" {
		// A sender that names no address is still shown, as it wrote itself.
		msg.fromName = decodeHeaderWord(raw)
	}
	if sentAt, err := env.Date(); err == nil {
		msg.sentAt = &sentAt
	}
	return msg, nil
}

// readEnvelope parses a message. Anything that is not a message at all —
// empty bytes, a JSON document, text without a header block — is
// errNotAnEmail; a message with damaged parts still parses, with what could
// be read.
func readEnvelope(raw []byte) (*enmime.Envelope, error) {
	env, err := enmime.ReadEnvelope(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if len(env.GetHeaderKeys()) == 0 || !hasEnvelopeHeader(env) {
		return nil, errNotAnEmail
	}
	return env, nil
}

// hasEnvelopeHeader reports whether the header block carries a field only an
// email message has. enmime accepts an empty or arbitrary header block as a
// message, so this is what tells a message from a request that is not one.
func hasEnvelopeHeader(env *enmime.Envelope) bool {
	for _, key := range []string{"From", "Sender", "Reply-To", "To", "Cc", "Subject", "Date"} {
		if env.GetHeader(key) != "" {
			return true
		}
	}
	return false
}

// decodeHeaderWord decodes RFC 2047 encoded-words, leaving a value that does
// not decode as it was sent.
func decodeHeaderWord(value string) string {
	decoded, err := headerWordDecoder.DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

// normalizeLineBreaks turns the CRLF of a message into the newlines the rest
// of markpost stores.
func normalizeLineBreaks(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

// addressListDisplay renders an address header as the page and the card show
// it: a display name and its address where there is a name, the address alone
// where there is none. A header that lists no address — one that does not
// parse, or a group with no members — is shown verbatim.
func addressListDisplay(env *enmime.Envelope, key string) string {
	addrs, err := env.AddressList(key)
	if err != nil || len(addrs) == 0 {
		return strings.TrimSpace(env.GetHeader(key))
	}
	parts := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		switch {
		case addr == nil:
		case addr.Name == "":
			parts = append(parts, addr.Address)
		default:
			parts = append(parts, addr.String())
		}
	}
	return strings.Join(parts, ", ")
}

// emailTitle is the post title of an email: its subject, within the post title
// limit, with a placeholder where the subject is empty.
func emailTitle(subject string, maxLength int) string {
	title := strings.TrimSpace(subject)
	if title == "" {
		return emailNoSubject
	}
	return truncateRunes(title, maxLength)
}

// truncateRunes cuts s to at most max runes; a limit of zero or less means
// unlimited.
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// excerptRuleRe matches a run of characters a text rendering of HTML draws
// table borders and rules with. They are layout, not words.
var excerptRuleRe = regexp.MustCompile(`^[-=*_|~]+$`)

// emailExcerpt is the plain-text excerpt of a message: a single paragraph, so
// it reads as a preview wherever it is shown. enmime's HTML conversion puts
// every block on its own line and draws table borders with runs of dashes;
// the lines are joined and the borders left out.
func emailExcerpt(text string) string {
	words := strings.Fields(text)
	kept := words[:0]
	for _, word := range words {
		if len([]rune(word)) >= 3 && excerptRuleRe.MatchString(word) {
			continue
		}
		kept = append(kept, word)
	}
	excerpt := strings.Join(kept, " ")
	if truncated := truncateRunes(excerpt, emailExcerptMaxRunes); truncated != excerpt {
		return truncated + "…"
	}
	return excerpt
}

// CreateEmailPost stores an RFC 5322 message as an email post and enqueues it
// for delivery. A message the user already holds is not stored again: its
// existing QID is returned, and nothing is delivered twice. An SMTP relay
// retries after any failure, so the same message can arrive more than once.
func (s *Service) CreateEmailPost(ctx context.Context, raw []byte, notifyType post.NotifyType, userID int) (string, error) {
	if s.emailRepo == nil {
		return "", service.Wrap(service.ErrInternal, "create email post failed", errEmailPostsUnavailable)
	}

	msg, err := parseEmail(raw)
	if err != nil {
		return "", service.NewValidation([]service.FieldDetail{{Field: "raw", Code: ErrEmailUnparseable}})
	}

	if msg.messageID != "" {
		qid, err := s.emailRepo.FindEmailQIDByMessageID(ctx, userID, msg.messageID)
		if err == nil {
			return qid, nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return "", service.Wrap(service.ErrInternal, "create email post failed", err)
		}
	}

	p := &post.Post{
		Title:  emailTitle(msg.subject, config.Get().Post.TitleMaxLength),
		Body:   emailExcerpt(msg.text),
		Kind:   post.KindEmail,
		UserID: userID,
	}
	e := &post.Email{
		UserID:      userID,
		MessageID:   msg.messageID,
		RawMIME:     raw,
		Subject:     msg.subject,
		FromName:    msg.fromName,
		FromAddress: msg.fromAddress,
		ToAddrs:     msg.toAddrs,
		CcAddrs:     msg.ccAddrs,
		SentAt:      msg.sentAt,
		NotifyType:  post.ParseNotifyType(string(notifyType)),
	}
	if err := s.emailRepo.CreateEmail(ctx, p, e); err != nil {
		// Two deliveries of one message racing past the lookup above: the
		// unique index admits the first, and the second resolves to it.
		if msg.messageID != "" && isUniqueViolation(err) {
			if qid, lookupErr := s.emailRepo.FindEmailQIDByMessageID(ctx, userID, msg.messageID); lookupErr == nil {
				return qid, nil
			}
		}
		return "", service.Wrap(service.ErrInternal, "create email post failed", err)
	}

	s.announceCreated(ctx, p)
	return p.QID, nil
}

// isUniqueViolation reports whether err is PostgreSQL's unique-constraint
// error (SQLSTATE 23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
