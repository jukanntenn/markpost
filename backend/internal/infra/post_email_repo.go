package infra

import (
	"context"
	"fmt"

	"markpost/internal/domain"
	"markpost/internal/domain/post"

	"gorm.io/gorm"
)

// PostEmailRepository provides email-post data access operations.
type PostEmailRepository struct {
	db *gorm.DB
}

// NewPostEmailRepository creates a new PostEmailRepository instance.
func NewPostEmailRepository(db *gorm.DB) post.EmailRepository {
	return &PostEmailRepository{db: db}
}

// CreateEmail inserts the post and its email half in one transaction, so
// neither row can exist without the other. The post's QID and ID, and the
// email's PostID, are filled in on success.
func (r *PostEmailRepository) CreateEmail(ctx context.Context, p *post.Post, e *post.Email) error {
	qid, err := newPostQID()
	if err != nil {
		return err
	}
	p.QID = qid

	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(p).Error; err != nil {
			return err
		}
		e.PostID = p.ID
		return tx.Create(e).Error
	})
	if err != nil {
		return fmt.Errorf("CreateEmail: %w", err)
	}

	return nil
}

// GetEmailByPostID returns the email half of a post.
func (r *PostEmailRepository) GetEmailByPostID(ctx context.Context, postID int) (*post.Email, error) {
	return findFirst[post.Email](ctx, r.db.Where("post_id = ?", postID), domain.ErrNotFound)
}

type postQIDRow struct {
	QID string `gorm:"column:qid"`
}

// FindEmailQIDByMessageID returns the QID of the user's post holding a message.
func (r *PostEmailRepository) FindEmailQIDByMessageID(ctx context.Context, userID int, messageID string) (string, error) {
	query := r.db.Table("posts").Select("posts.qid").
		Joins("JOIN post_emails ON post_emails.post_id = posts.id").
		Where("post_emails.user_id = ? AND post_emails.message_id = ?", userID, messageID)
	row, err := findFirst[postQIDRow](ctx, query, domain.ErrNotFound)
	if err != nil {
		return "", err
	}
	return row.QID, nil
}
