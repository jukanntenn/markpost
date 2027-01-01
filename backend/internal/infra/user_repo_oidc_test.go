package infra

import (
	"context"
	"errors"
	"testing"

	"markpost/internal/domain"
	"markpost/internal/domain/user"
)

func TestUserRepository_OIDC(t *testing.T) {
	db := SetupTestDB(t)
	repo := NewUserRepository(db, 16)
	ctx := context.Background()

	identity := func(subject, username, email string) *user.OIDCIdentity {
		return &user.OIDCIdentity{
			Issuer: "https://id.example.com", Subject: subject,
			Username: username, Email: email, EmailVerified: true,
			Name: "Alice Example", AvatarURL: "https://id.example.com/a.png",
		}
	}

	t.Run("creates a user bound to the identity", func(t *testing.T) {
		u, err := repo.CreateFromOIDC(ctx, identity("sub-1", "alice", "alice@example.com"))
		if err != nil {
			t.Fatalf("CreateFromOIDC: %v", err)
		}
		if u.Username != "alice" || u.Email != "alice@example.com" || u.Name != "Alice Example" {
			t.Errorf("user = %+v", u)
		}
		if u.Password != "" {
			t.Error("a provider account must carry no password hash")
		}
		if u.AvatarURL == nil || *u.AvatarURL != "https://id.example.com/a.png" {
			t.Errorf("avatar = %v", u.AvatarURL)
		}
		if u.OIDCIssuer == nil || *u.OIDCIssuer != "https://id.example.com" || u.OIDCSub == nil || *u.OIDCSub != "sub-1" {
			t.Errorf("identity columns = %v / %v", u.OIDCIssuer, u.OIDCSub)
		}
		if u.PostKey == "" || !u.IsActive {
			t.Errorf("new account must be active with a post key: %+v", u)
		}

		got, err := repo.GetByOIDCSubject(ctx, "https://id.example.com", "sub-1")
		if err != nil {
			t.Fatalf("GetByOIDCSubject: %v", err)
		}
		if got.ID != u.ID {
			t.Fatalf("lookup returned user %d, want %d", got.ID, u.ID)
		}
	})

	t.Run("looks up by issuer and subject together", func(t *testing.T) {
		_, _ = repo.CreateFromOIDC(ctx, identity("sub-2", "bob", "bob@example.com"))
		if _, err := repo.GetByOIDCSubject(ctx, "https://other.example.com", "sub-2"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("the same subject under another issuer must not resolve, got %v", err)
		}
	})

	t.Run("the same identity cannot be bound twice", func(t *testing.T) {
		_, _ = repo.CreateFromOIDC(ctx, identity("sub-3", "carol", "carol@example.com"))
		second, err := repo.CreateFromOIDC(ctx, identity("sub-3", "carol-again", "carol@example.com"))
		if err != nil {
			t.Fatalf("CreateFromOIDC: %v", err)
		}
		first, _ := repo.GetByOIDCSubject(ctx, "https://id.example.com", "sub-3")
		if second.ID != first.ID {
			t.Fatalf("a repeated sign-up created user %d beside %d", second.ID, first.ID)
		}
	})

	t.Run("an unrelated account holding the username gets the new user a suffix", func(t *testing.T) {
		_, _ = repo.Create(ctx, "dave@example.com", "dave", "password123")
		u, err := repo.CreateFromOIDC(ctx, identity("sub-4", "dave", "dave.idp@example.com"))
		if err != nil {
			t.Fatalf("CreateFromOIDC: %v", err)
		}
		if u.Username != "dave-2" {
			t.Fatalf("username = %q, want dave-2", u.Username)
		}
		if u.Email != "dave.idp@example.com" {
			t.Fatalf("the identity's own email must be kept: %q", u.Email)
		}
	})

	t.Run("an email held by another account is left off instead of failing", func(t *testing.T) {
		_, _ = repo.Create(ctx, "erin@example.com", "erin", "password123")
		u, err := repo.CreateFromOIDC(ctx, identity("sub-5", "erin.idp", "erin@example.com"))
		if err != nil {
			t.Fatalf("CreateFromOIDC: %v", err)
		}
		if u.Email != "" {
			t.Fatalf("email = %q, want it left off", u.Email)
		}
		reloaded, _ := repo.GetByOIDCSubject(ctx, "https://id.example.com", "sub-5")
		if reloaded.Email != "" {
			t.Fatalf("persisted email = %q, want empty", reloaded.Email)
		}
	})

	t.Run("links an identity to an existing account without overwriting set fields", func(t *testing.T) {
		local, _ := repo.Create(ctx, "frank@example.com", "frank", "password123")
		ident := identity("sub-6", "frank", "someone-else@example.com")
		ident.AvatarURL = "https://id.example.com/frank.png"

		if err := repo.LinkOIDCSubject(ctx, local.ID, ident); err != nil {
			t.Fatalf("LinkOIDCSubject: %v", err)
		}
		got, _ := repo.GetByID(ctx, local.ID)
		if got.Email != "frank@example.com" {
			t.Errorf("email = %q, want the account's own", got.Email)
		}
		if got.AvatarURL == nil || *got.AvatarURL != "https://id.example.com/frank.png" {
			t.Errorf("avatar = %v, want the identity's picture filling the empty slot", got.AvatarURL)
		}
		if got.Password == "" {
			t.Error("linking must keep the account's password")
		}
		bySub, err := repo.GetByOIDCSubject(ctx, "https://id.example.com", "sub-6")
		if err != nil || bySub.ID != local.ID {
			t.Fatalf("linked account not found by identity: %v %v", bySub, err)
		}
	})

	t.Run("link fills an empty email and skips an empty picture", func(t *testing.T) {
		local, _ := repo.Create(ctx, "", "grace", "password123")
		ident := identity("sub-7", "grace", "grace@example.com")
		ident.AvatarURL = ""

		if err := repo.LinkOIDCSubject(ctx, local.ID, ident); err != nil {
			t.Fatalf("LinkOIDCSubject: %v", err)
		}
		got, _ := repo.GetByID(ctx, local.ID)
		if got.Email != "grace@example.com" {
			t.Errorf("email = %q, want the identity's email filling the empty slot", got.Email)
		}
		if got.AvatarURL != nil {
			t.Errorf("avatar = %v, want nil kept", got.AvatarURL)
		}
	})

	t.Run("linking an unknown user is not-found", func(t *testing.T) {
		if err := repo.LinkOIDCSubject(ctx, 99999, identity("sub-8", "x", "")); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
}

// The migration must keep the identity pair unique only where it is set:
// password-only and GitHub-only accounts all carry NULL and coexist.
func TestUserRepository_OIDCUniqueIndexIsPartial(t *testing.T) {
	db := SetupTestDB(t)
	repo := NewUserRepository(db, 16)
	ctx := context.Background()

	for _, name := range []string{"p1", "p2"} {
		if _, err := repo.Create(ctx, name+"@example.com", name, "password123"); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	if _, err := repo.CreateFromGitHub(ctx, &user.GitHubUser{ID: 42, Login: "ghuser", Email: "gh@example.com"}); err != nil {
		t.Fatalf("create github user: %v", err)
	}

	var nulls int64
	if err := db.Raw("SELECT count(*) FROM users WHERE oidc_sub IS NULL").Scan(&nulls).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if nulls != 3 {
		t.Fatalf("oidc_sub IS NULL rows = %d, want 3", nulls)
	}
}
