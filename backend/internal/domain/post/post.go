// Package post provides domain models for posts.
package post

import (
	"time"

	"markpost/internal/domain/user"
)

// Kind is the content format of a post: a Markdown document, or an email
// received through the API.
type Kind string

const (
	KindMarkdown Kind = "markdown"
	KindEmail    Kind = "email"
)

// Post represents a user post.
type Post struct {
	ID        int       `json:"id" gorm:"primaryKey;autoIncrement"`
	QID       string    `json:"qid" gorm:"unique;not null;column:qid"`
	Title     string    `json:"title" gorm:"not null"`
	Body      string    `json:"body" gorm:"not null;type:text"`
	Kind      Kind      `json:"kind" gorm:"not null;default:markdown"`
	CreatedAt time.Time `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt time.Time `json:"updated_at" gorm:"autoUpdateTime"`
	UserID    int       `json:"user_id" gorm:"index;not null;column:user_id"`
	User      user.User `json:"user" gorm:"constraint:OnDelete:CASCADE"`
	// Email is the email half of an email post. A repository loads it where a
	// reader needs the sender; it is absent otherwise.
	Email *Email `json:"email,omitempty" gorm:"foreignKey:PostID;references:ID"`
}

// ParseKind returns the Kind named by s, and whether s names one.
func ParseKind(s string) (Kind, bool) {
	switch Kind(s) {
	case KindMarkdown:
		return KindMarkdown, true
	case KindEmail:
		return KindEmail, true
	}
	return Kind(""), false
}
