// Package user defines the user domain model and repository interface.
package user

import (
	"time"
)

// Role represents a user role.
type Role string

const (
	// RoleAdmin represents an admin user role.
	RoleAdmin Role = "admin"
	// RoleUser represents a regular user role.
	RoleUser Role = "user"
)

// GitHubUser represents a GitHub user.
type GitHubUser struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
	Name      string `json:"name"`
}

// OIDCIdentity is the verified identity an OpenID Connect provider asserted
// for a sign-in: (Issuer, Subject) is the stable key, the rest are profile
// attributes that may change between sign-ins. EmailVerified is the
// provider's own claim — the only thing that lets an email adopt an
// existing local account.
type OIDCIdentity struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Username      string // preferred_username claim
	Name          string // name claim
	AvatarURL     string // picture claim
}

// User represents a user entity.
type User struct {
	ID        int     `json:"id" gorm:"primaryKey;autoIncrement"`
	Email     string  `json:"email" gorm:"unique;not null;default:''"`
	Username  string  `json:"username" gorm:"unique;not null"`
	Name      string  `json:"name"`
	Password  string  `json:"-" gorm:"column:password_hash"`
	AvatarURL *string `json:"avatar_url"`
	PostKey   string  `json:"post_key" gorm:"unique;not null"`
	GitHubID  *int64  `json:"github_id" gorm:"unique;column:github_id"`
	// OIDCIssuer/OIDCSub bind the OpenID Connect identity that signs in as
	// this user; nil on password-only and GitHub-only accounts.
	OIDCIssuer      *string `json:"oidc_issuer" gorm:"column:oidc_issuer"`
	OIDCSub         *string `json:"oidc_sub" gorm:"column:oidc_sub"`
	Role            Role    `json:"role" gorm:"not null;default:'user'"`
	IsActive        bool    `json:"is_active" gorm:"default:true"`
	IsEmailVerified bool    `json:"is_email_verified" gorm:"default:false"`
	// VIP is the durable per-user honorific granted by the GitHub-login
	// strategy and admin-manageable afterwards; it carries no authority
	// (MRFC 2026-08-23-user-vip-flag).
	VIP bool `json:"vip" gorm:"column:vip;not null;default:false"`
	// RetentionDays is the per-user history retention policy (MRFC
	// 2026-08-31-per-user-history-retention-policy): nil inherits each
	// table's global config, 0 keeps forever (reusing [post]
	// retention_days' 0 = never encoding), 1–3650 keeps N days. One value
	// drives both the posts and delivery_history prune windows.
	RetentionDays *int       `json:"retention_days" gorm:"column:retention_days"`
	LastLoginAt   *time.Time `json:"last_login_at"`
	TokenVersion  int64      `json:"-" gorm:"not null;default:0"`
	CreatedAt     time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt     time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
}

// IsAdmin returns true if the user has the admin role.
func (u User) IsAdmin() bool {
	return u.Role == RoleAdmin
}
