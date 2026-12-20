package post

import (
	"context"
	"time"
)

// NotifyType is the severity an email arrived with. It comes from the sender
// (mailrise derives it from the recipient address) and only decides the colour
// of the Feishu card header.
type NotifyType string

const (
	NotifyTypeInfo    NotifyType = "info"
	NotifyTypeSuccess NotifyType = "success"
	NotifyTypeWarning NotifyType = "warning"
	NotifyTypeFailure NotifyType = "failure"
)

// ParseNotifyType returns the NotifyType named by s; anything but the four
// known names is NotifyTypeInfo, so an absent or unknown value never fails a
// request.
func ParseNotifyType(s string) NotifyType {
	switch NotifyType(s) {
	case NotifyTypeSuccess:
		return NotifyTypeSuccess
	case NotifyTypeWarning:
		return NotifyTypeWarning
	case NotifyTypeFailure:
		return NotifyTypeFailure
	default:
		return NotifyTypeInfo
	}
}

// Email is the email half of an email-kind post: a 1:1 row holding the
// original message and the header fields its page and Feishu card show. The
// subject and the plain-text excerpt live on the post itself (Title, Body), so
// lists, search and keyword filters treat an email like any other post.
type Email struct {
	PostID      int        `json:"post_id" gorm:"primaryKey;column:post_id"`
	UserID      int        `json:"user_id" gorm:"not null;column:user_id"`
	MessageID   string     `json:"message_id" gorm:"not null;default:'';column:message_id"`
	RawMIME     []byte     `json:"-" gorm:"not null;column:raw_mime"`
	Subject     string     `json:"subject" gorm:"not null;default:'';column:subject"`
	FromName    string     `json:"from_name" gorm:"not null;default:'';column:from_name"`
	FromAddress string     `json:"from_address" gorm:"not null;default:'';column:from_address"`
	ToAddrs     string     `json:"to_addrs" gorm:"not null;default:'';column:to_addrs"`
	CcAddrs     string     `json:"cc_addrs" gorm:"not null;default:'';column:cc_addrs"`
	SentAt      *time.Time `json:"sent_at" gorm:"column:sent_at"`
	NotifyType  NotifyType `json:"notify_type" gorm:"not null;default:info;column:notify_type"`
	CreatedAt   time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt   time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName overrides GORM's default plural.
func (Email) TableName() string { return "post_emails" }

// EmailRepository persists email-kind posts. It is separate from Repository so
// a post store that never sees email needs none of these methods.
type EmailRepository interface {
	// CreateEmail inserts the post and its email half in one transaction. The
	// post's QID and ID, and the email's PostID, are filled in on success.
	CreateEmail(ctx context.Context, p *Post, e *Email) error
	// GetEmailByPostID returns the email half of a post; ErrNotFound when the
	// post is not an email post.
	GetEmailByPostID(ctx context.Context, postID int) (*Email, error)
	// FindEmailQIDByMessageID returns the QID of the user's post that already
	// holds the message; ErrNotFound when there is none.
	FindEmailQIDByMessageID(ctx context.Context, userID int, messageID string) (string, error)
}
