package infra

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"markpost/internal/domain"
	"markpost/internal/domain/user"
	"markpost/pkg/utils"

	"gorm.io/gorm"
)

// UserRepository provides user data access operations.
type UserRepository struct {
	db            *gorm.DB
	postKeyLength int
}

// NewUserRepository creates a new UserRepository instance.
func NewUserRepository(db *gorm.DB, postKeyLength int) user.Repository {
	return &UserRepository{db: db, postKeyLength: postKeyLength}
}

func (r *UserRepository) ensureEmailUnique(ctx context.Context, email string) error {
	if email == "" {
		return nil
	}
	exists, err := r.existsByEmail(ctx, email)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%s: %w", "Create", domain.ErrEmailTaken)
	}
	return nil
}

func (r *UserRepository) findBy(ctx context.Context, name, field string, value any) (*user.User, error) {
	u, err := findFirst[user.User](ctx, r.db.Where(field+" = ?", value), domain.ErrNotFound)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return u, nil
}

// GetByPostKey retrieves a user by their post key.
func (r *UserRepository) GetByPostKey(ctx context.Context, postKey string) (*user.User, error) {
	return r.findBy(ctx, "GetByPostKey", "post_key", postKey)
}

// GetByID retrieves a user by their ID.
func (r *UserRepository) GetByID(ctx context.Context, id int) (*user.User, error) {
	return r.findBy(ctx, "GetByID", "id", id)
}

// GetByGitHubID retrieves a user by their GitHub ID.
func (r *UserRepository) GetByGitHubID(ctx context.Context, githubID int64) (*user.User, error) {
	return r.findBy(ctx, "GetByGitHubID", "github_id", githubID)
}

// GetByUsername retrieves a user by their username.
func (r *UserRepository) GetByUsername(ctx context.Context, username string) (*user.User, error) {
	return r.findBy(ctx, "GetByUsername", "username", username)
}

// GetByEmail retrieves a user by their email address.
func (r *UserRepository) GetByEmail(ctx context.Context, email string) (*user.User, error) {
	return r.findBy(ctx, "GetByEmail", "email", email)
}

// Create creates a new user with the provided credentials.
func (r *UserRepository) Create(ctx context.Context, email, username, password string) (*user.User, error) {
	if err := r.ensureEmailUnique(ctx, email); err != nil {
		return nil, err
	}

	exists, err := r.existsByUsername(ctx, username)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, fmt.Errorf("%s: %w", "Create", domain.ErrUsernameTaken)
	}

	return r.createWithUniquePostKey(ctx, userSpec{email: email, username: username, password: password}, r.postKeyLength)
}

// CreateFromGitHub creates a new user from GitHub user data.
func (r *UserRepository) CreateFromGitHub(ctx context.Context, githubUser *user.GitHubUser) (*user.User, error) {
	email := githubUser.Email
	if email == "" {
		email = fmt.Sprintf("%d@github.local", githubUser.ID)
	}

	if err := r.ensureEmailUnique(ctx, email); err != nil {
		return nil, err
	}

	return r.createWithUniquePostKey(ctx, userSpec{
		email:     email,
		username:  githubUser.Login,
		githubID:  &githubUser.ID,
		avatarURL: &githubUser.AvatarURL,
	}, r.postKeyLength)
}

// GetOrCreateFromGitHub retrieves or creates a user from GitHub user data.
func (r *UserRepository) GetOrCreateFromGitHub(ctx context.Context, githubUser *user.GitHubUser) (*user.User, error) {
	u, err := r.GetByGitHubID(ctx, githubUser.ID)
	if err == nil {
		return u, nil
	}

	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	return r.CreateFromGitHub(ctx, githubUser)
}

// GetByOIDCSubject retrieves a user by their OpenID Connect identity.
func (r *UserRepository) GetByOIDCSubject(ctx context.Context, issuer, subject string) (*user.User, error) {
	u, err := findFirst[user.User](ctx, r.db.Where("oidc_issuer = ? AND oidc_sub = ?", issuer, subject), domain.ErrNotFound)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", "GetByOIDCSubject", err)
	}
	return u, nil
}

// maxUsernameSuffix caps how many "-2", "-3"… candidates a contested
// username is probed for before the sign-up gives up.
const maxUsernameSuffix = 100

// CreateFromOIDC provisions a user for a verified OpenID Connect identity.
// An unrelated account already holding the preferred username gets the new
// user a numeric suffix. An email another account holds is left off rather
// than failing the sign-in: the provider did not vouch for it (or the
// account was not linkable), and the unique index keeps it that way.
func (r *UserRepository) CreateFromOIDC(ctx context.Context, identity *user.OIDCIdentity) (*user.User, error) {
	email := identity.Email
	if err := r.ensureEmailUnique(ctx, email); err != nil {
		if !errors.Is(err, domain.ErrEmailTaken) {
			return nil, err
		}
		slog.WarnContext(ctx, "oidc sign-up: email is held by another account; provisioning without it",
			"email", email, "oidc_issuer", identity.Issuer, "oidc_sub", identity.Subject)
		email = ""
	}

	for attempt := 0; ; attempt++ {
		username := identity.Username
		if attempt > 0 {
			username = fmt.Sprintf("%s-%d", identity.Username, attempt+1)
		}
		exists, err := r.existsByUsername(ctx, username)
		if err != nil {
			return nil, err
		}
		if exists {
			if attempt >= maxUsernameSuffix {
				return nil, fmt.Errorf("CreateFromOIDC: no free username within %d suffixes of %q", maxUsernameSuffix, identity.Username)
			}
			continue
		}

		issuer, subject := identity.Issuer, identity.Subject
		spec := userSpec{
			email:      email,
			username:   username,
			name:       identity.Name,
			oidcIssuer: &issuer,
			oidcSub:    &subject,
		}
		if identity.AvatarURL != "" {
			spec.avatarURL = &identity.AvatarURL
		}
		u, err := r.createWithUniquePostKey(ctx, spec, r.postKeyLength)
		if err == nil {
			return u, nil
		}
		// A concurrent sign-up took the candidate between the check and
		// the insert: the same identity landing twice resolves to the row
		// that won, a username race moves on to the next suffix.
		if current, gerr := r.GetByOIDCSubject(ctx, identity.Issuer, identity.Subject); gerr == nil {
			return current, nil
		}
		if !isUniqueViolation(err) {
			return nil, err
		}
	}
}

// LinkOIDCSubject binds the OpenID Connect identity to an existing account,
// filling in the account's email and avatar only where they are empty so a
// link never overwrites what the user or an admin set.
func (r *UserRepository) LinkOIDCSubject(ctx context.Context, userID int, identity *user.OIDCIdentity) error {
	changes := map[string]any{
		"oidc_issuer": identity.Issuer,
		"oidc_sub":    identity.Subject,
		"email":       gorm.Expr("CASE WHEN email = '' THEN ? ELSE email END", identity.Email),
	}
	if identity.AvatarURL != "" {
		changes["avatar_url"] = gorm.Expr("COALESCE(avatar_url, ?)", identity.AvatarURL)
	}
	result := r.db.WithContext(ctx).Model(&user.User{}).Where("id = ?", userID).Updates(changes)
	if result.Error != nil {
		return fmt.Errorf("LinkOIDCSubject: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("LinkOIDCSubject: %w", domain.ErrNotFound)
	}
	return nil
}

// ValidatePassword validates a user's password and returns the user if valid.
func (r *UserRepository) ValidatePassword(ctx context.Context, username, password string) (*user.User, error) {
	u, err := r.GetByUsername(ctx, username)
	if err != nil {
		return nil, err
	}

	if u.Password == "" {
		return nil, fmt.Errorf("%s: %w", "ValidatePassword", domain.ErrNoPassword)
	}

	ok, err := utils.CheckPassword(password, u.Password)
	if err != nil {
		return nil, fmt.Errorf("validate user %s password: %w", username, err)
	}
	if !ok {
		return nil, fmt.Errorf("%s: %w", "ValidatePassword", domain.ErrBadPassword)
	}

	return u, nil
}

// SetPassword updates a user's password.
func (r *UserRepository) SetPassword(ctx context.Context, userID int, password string) error {
	hashed, err := utils.HashPassword(password)
	if err != nil {
		return err
	}
	return updateByID[user.User](ctx, r.db, userID, map[string]any{"password_hash": hashed}, "SetPassword")
}

// BumpTokenVersion increments a user's token_version — the single primitive
// behind instant invalidation of all existing access/refresh tokens
// (C2.6: 改密/强制下线/封禁).
func (r *UserRepository) BumpTokenVersion(ctx context.Context, userID int) error {
	return updateByID[user.User](ctx, r.db, userID,
		map[string]any{"token_version": gorm.Expr("token_version + 1")}, "BumpTokenVersion")
}

// UpdatePostKey rotates a user's post key (C2.5). Returns domain.ErrNotFound
// when the user does not exist.
func (r *UserRepository) UpdatePostKey(ctx context.Context, userID int, postKey string) error {
	return updateByID[user.User](ctx, r.db, userID, map[string]any{"post_key": postKey}, "UpdatePostKey")
}

// RotatePostKey generates a fresh unique post key and stores it on the user
// (C2.5 user self-service rotation). The old key stops resolving immediately.
func (r *UserRepository) RotatePostKey(ctx context.Context, userID int) (string, error) {
	const maxRetries = 10
	for range maxRetries {
		key, err := utils.GeneratePostKey(r.postKeyLength)
		if err != nil {
			return "", err
		}
		exists, err := r.existsByPostKey(ctx, key)
		if err != nil {
			return "", err
		}
		if exists {
			continue
		}
		if err := r.UpdatePostKey(ctx, userID, key); err != nil {
			return "", err
		}
		return key, nil
	}
	return "", fmt.Errorf("RotatePostKey: failed to generate a unique post key after %d attempts", maxRetries)
}

// SetRole updates a user's role.
func (r *UserRepository) SetRole(ctx context.Context, userID int, role user.Role) error {
	return updateByID[user.User](ctx, r.db, userID, map[string]any{"role": role}, "SetRole")
}

// SetActive updates a user's active status.
func (r *UserRepository) SetActive(ctx context.Context, userID int, active bool) error {
	return updateByID[user.User](ctx, r.db, userID, map[string]any{"is_active": active}, "SetActive")
}

// SetUserVIP writes the durable VIP honorific (MRFC 2026-08-23-user-vip-flag).
// The COALESCE materializes retentionIfUnset only while the user still
// inherits (NULL), so an explicit policy survives grant and revoke alike.
func (r *UserRepository) SetUserVIP(ctx context.Context, userID int, vip bool, retentionIfUnset *int) error {
	result := r.db.WithContext(ctx).Model(&user.User{}).Where("id = ?", userID).Updates(map[string]any{
		"vip":            vip,
		"retention_days": gorm.Expr("COALESCE(retention_days, ?)", retentionIfUnset),
	})
	if result.Error != nil {
		return fmt.Errorf("SetUserVIP: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("SetUserVIP: %w", domain.ErrNotFound)
	}
	return nil
}

// SetUserRetention writes one user's retention policy (nil = inherit).
func (r *UserRepository) SetUserRetention(ctx context.Context, userID int, days *int) error {
	return updateByID[user.User](ctx, r.db, userID, map[string]any{"retention_days": days}, "SetUserRetention")
}

// SetUserRetentionBatch writes the policy onto explicit user ids.
func (r *UserRepository) SetUserRetentionBatch(ctx context.Context, userIDs []int, days *int) (int64, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	result := r.db.WithContext(ctx).Model(&user.User{}).Where("id IN ?", userIDs).
		Update("retention_days", days)
	if result.Error != nil {
		return 0, fmt.Errorf("SetUserRetentionBatch: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// SetVIPUsersRetention writes the policy onto every VIP user.
func (r *UserRepository) SetVIPUsersRetention(ctx context.Context, days *int) (int64, error) {
	result := r.db.WithContext(ctx).Model(&user.User{}).Where("vip = ?", true).
		Update("retention_days", days)
	if result.Error != nil {
		return 0, fmt.Errorf("SetVIPUsersRetention: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// CountVIP counts users carrying the VIP flag.
func (r *UserRepository) CountVIP(ctx context.Context) (int64, error) {
	return countQuery(ctx, r.db.Model(&user.User{}).Where("vip = ?", true), "CountVIP")
}

// DeleteByID deletes a user by their ID.
func (r *UserRepository) DeleteByID(ctx context.Context, userID int) (int64, error) {
	return deleteWhere[user.User](ctx, r.db.Where("id = ?", userID))
}

// GetAll retrieves all users with pagination.
func (r *UserRepository) GetAll(ctx context.Context, offset, limit int) ([]user.User, error) {
	return findMany[user.User](ctx, r.db.Order("id asc"), offset, limit, "GetAll")
}

// Search returns users whose username matches the LIKE pattern (admin user
// list search, D3.1), ordered by id.
func (r *UserRepository) Search(ctx context.Context, search string, offset, limit int) ([]user.User, error) {
	q := r.db.Order("id asc")
	if search != "" {
		q = q.Where("username ILIKE ?", "%"+escapeLike(search)+"%")
	}
	return findMany[user.User](ctx, q, offset, limit, "Search")
}

// CountSearch returns the total users matching the search pattern.
func (r *UserRepository) CountSearch(ctx context.Context, search string) (int64, error) {
	q := r.db.Model(&user.User{})
	if search != "" {
		q = q.Where("username ILIKE ?", "%"+escapeLike(search)+"%")
	}
	return countQuery(ctx, q, "CountSearch")
}

// Count returns the total number of users.
func (r *UserRepository) Count(ctx context.Context) (int64, error) {
	return countQuery(ctx, r.db.Model(&user.User{}), "Count")
}

// CountByRole counts users with the given role (last-admin guard, K.7 D3-3).
func (r *UserRepository) CountByRole(ctx context.Context, role user.Role) (int64, error) {
	return countQuery(ctx, r.db.Model(&user.User{}).Where("role = ?", role), "CountByRole")
}

// CountBanned counts disabled users (admin 需要关注, D2.1).
func (r *UserRepository) CountBanned(ctx context.Context) (int64, error) {
	return countQuery(ctx, r.db.Model(&user.User{}).Where("is_active = ?", false), "CountBanned")
}

// CountSince counts users created at or after since (stats week delta, D2.4).
func (r *UserRepository) CountSince(ctx context.Context, since time.Time) (int64, error) {
	return countQuery(ctx, r.db.Model(&user.User{}).Where("created_at >= ?", since), "CountSince")
}

// UpdateLastLoginAt updates the last login timestamp for a user.
func (r *UserRepository) UpdateLastLoginAt(ctx context.Context, userID int, lastLoginAt time.Time) error {
	return updateByID[user.User](ctx, r.db, userID, map[string]any{"last_login_at": lastLoginAt}, "UpdateLastLoginAt")
}

func (r *UserRepository) existsByEmail(ctx context.Context, email string) (bool, error) {
	return existsBy[user.User](ctx, r.db, "email", email, "existsByEmail")
}

func (r *UserRepository) existsByUsername(ctx context.Context, username string) (bool, error) {
	return existsBy[user.User](ctx, r.db, "username", username, "existsByUsername")
}

func (r *UserRepository) existsByPostKey(ctx context.Context, postKey string) (bool, error) {
	return existsBy[user.User](ctx, r.db, "post_key", postKey, "existsByPostKey")
}

// userSpec is the creation input shared by every provisioning path; the
// identity pointers stay nil for a password-only account.
type userSpec struct {
	email, username, password, name string
	githubID                        *int64
	oidcIssuer, oidcSub             *string
	avatarURL                       *string
}

func (r *UserRepository) createWithUniquePostKey(ctx context.Context, spec userSpec, postKeyLength int) (*user.User, error) {
	const maxRetries = 10

	for range maxRetries {
		u, err := makeUser(spec, postKeyLength)
		if err != nil {
			return nil, err
		}

		exists, err := r.existsByPostKey(ctx, u.PostKey)
		if err != nil {
			return nil, err
		}
		if exists {
			continue
		}

		if err = r.db.WithContext(ctx).Create(u).Error; err == nil {
			return u, nil
		}

		return nil, err
	}
	return nil, fmt.Errorf("createWithUniquePostKey: failed to generate unique post key after %d attempts", maxRetries)
}

func makeUser(spec userSpec, postKeyLength int) (*user.User, error) {
	postKey, err := utils.GeneratePostKey(postKeyLength)
	if err != nil {
		return nil, err
	}

	var hash string
	if spec.password != "" {
		hash, err = utils.HashPassword(spec.password)
		if err != nil {
			return nil, err
		}
	}

	u := user.User{
		Email:      spec.email,
		Username:   spec.username,
		Name:       spec.name,
		Password:   hash,
		PostKey:    postKey,
		GitHubID:   spec.githubID,
		OIDCIssuer: spec.oidcIssuer,
		OIDCSub:    spec.oidcSub,
		AvatarURL:  spec.avatarURL,
		IsActive:   true,
	}

	return &u, nil
}
