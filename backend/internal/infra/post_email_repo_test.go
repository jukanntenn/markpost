package infra

import (
	"context"
	"errors"
	"testing"

	"markpost/internal/domain"
	"markpost/internal/domain/post"

	"github.com/jackc/pgx/v5/pgconn"
)

func newEmailPost(userID int, messageID string) (*post.Post, *post.Email) {
	p := &post.Post{Title: "Alert", Body: "excerpt", Kind: post.KindEmail, UserID: userID}
	e := &post.Email{
		UserID:      userID,
		MessageID:   messageID,
		RawMIME:     []byte("From: Grafana <grafana@example.com>\r\nSubject: Alert\r\n\r\nbody\r\n"),
		Subject:     "Alert",
		FromName:    "Grafana",
		FromAddress: "grafana@example.com",
		ToAddrs:     "grafana@mailrise.xyz",
		NotifyType:  post.NotifyTypeFailure,
	}
	return p, e
}

func TestPostEmailRepository(t *testing.T) {
	ctx := context.Background()

	t.Run("CreateEmail inserts the post and its email half together", func(t *testing.T) {
		db := SetupTestDB(t)
		uid := createTestUser(t, db)
		repo := NewPostEmailRepository(db)
		p, e := newEmailPost(uid, "m1@example.com")

		if err := repo.CreateEmail(ctx, p, e); err != nil {
			t.Fatalf("CreateEmail: %v", err)
		}
		if p.QID == "" || p.ID == 0 || e.PostID != p.ID {
			t.Errorf("QID = %q, ID = %d, PostID = %d; want the post's keys filled in", p.QID, p.ID, e.PostID)
		}

		stored, err := repo.GetEmailByPostID(ctx, p.ID)
		if err != nil {
			t.Fatalf("GetEmailByPostID: %v", err)
		}
		if stored.MessageID != "m1@example.com" || stored.FromAddress != "grafana@example.com" || stored.NotifyType != post.NotifyTypeFailure {
			t.Errorf("stored = %+v", stored)
		}
		if string(stored.RawMIME) != string(e.RawMIME) {
			t.Errorf("RawMIME = %q, want the message as submitted", stored.RawMIME)
		}

		byQID, err := NewPostRepository(db).GetByQID(ctx, p.QID)
		if err != nil {
			t.Fatalf("GetByQID: %v", err)
		}
		if byQID.Kind != post.KindEmail || byQID.Title != "Alert" {
			t.Errorf("post = kind %q, title %q; want the email post", byQID.Kind, byQID.Title)
		}
	})

	t.Run("CreateEmail leaves no post behind when the email half is refused", func(t *testing.T) {
		db := SetupTestDB(t)
		uid := createTestUser(t, db)
		p, e := newEmailPost(uid, "m1@example.com")
		e.NotifyType = "fatal"

		if err := NewPostEmailRepository(db).CreateEmail(ctx, p, e); err == nil {
			t.Fatal("CreateEmail accepted a notify_type outside the four levels")
		}
		var count int64
		db.Model(&post.Post{}).Count(&count)
		if count != 0 {
			t.Errorf("%d posts stored, want none: neither row exists without the other", count)
		}
	})

	t.Run("GetEmailByPostID returns ErrNotFound for a markdown post", func(t *testing.T) {
		db := SetupTestDB(t)
		uid := createTestUser(t, db)
		p, _ := NewPostRepository(db).Create(ctx, "Notes", "body", uid)

		_, err := NewPostEmailRepository(db).GetEmailByPostID(ctx, p.ID)
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("FindEmailQIDByMessageID returns the user's post for the message", func(t *testing.T) {
		db := SetupTestDB(t)
		repo := NewPostEmailRepository(db)
		uid := createTestUser(t, db, 1)
		p, e := newEmailPost(uid, "m1@example.com")
		if err := repo.CreateEmail(ctx, p, e); err != nil {
			t.Fatalf("CreateEmail: %v", err)
		}

		qid, err := repo.FindEmailQIDByMessageID(ctx, uid, "m1@example.com")
		if err != nil || qid != p.QID {
			t.Errorf("QID = %q, %v; want %q", qid, err, p.QID)
		}

		for name, tc := range map[string]struct {
			user    int
			message string
		}{
			"another user's":     {createTestUser(t, db, 2), "m1@example.com"},
			"an unknown message": {uid, "m2@example.com"},
			"no message at all":  {uid, ""},
		} {
			if _, err := repo.FindEmailQIDByMessageID(ctx, tc.user, tc.message); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s: err = %v, want ErrNotFound", name, err)
			}
		}
	})
}

func TestPostEmailSchema(t *testing.T) {
	ctx := context.Background()

	t.Run("a post is markdown unless said otherwise", func(t *testing.T) {
		db := SetupTestDB(t)
		uid := createTestUser(t, db)
		p, err := NewPostRepository(db).Create(ctx, "Notes", "body", uid)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if p.Kind != post.KindMarkdown {
			t.Errorf("Kind = %q, want markdown", p.Kind)
		}
		// So is a row inserted without the column.
		if err := db.Exec("INSERT INTO posts (qid, title, body, user_id) VALUES (?, ?, ?, ?)", "p-legacy", "t", "b", uid).Error; err != nil {
			t.Fatalf("insert without kind: %v", err)
		}
		var kind post.Kind
		db.Raw("SELECT kind FROM posts WHERE qid = ?", "p-legacy").Scan(&kind)
		if kind != post.KindMarkdown {
			t.Errorf("kind = %q, want markdown", kind)
		}
	})

	t.Run("posts.kind admits markdown and email only", func(t *testing.T) {
		db := SetupTestDB(t)
		p := &post.Post{QID: "p-1", Title: "t", Body: "b", UserID: createTestUser(t, db)}
		if err := db.Create(p).Error; err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := db.Model(p).Update("kind", "letter").Error; err == nil {
			t.Error("a post was stored with a kind outside the two")
		}
	})

	t.Run("a message is stored once per user", func(t *testing.T) {
		db := SetupTestDB(t)
		repo := NewPostEmailRepository(db)
		alice, bob := createTestUser(t, db, 1), createTestUser(t, db, 2)
		a, e := newEmailPost(alice, "m1@example.com")
		if err := repo.CreateEmail(ctx, a, e); err != nil {
			t.Fatalf("first: %v", err)
		}
		b, e2 := newEmailPost(bob, "m1@example.com")
		if err := repo.CreateEmail(ctx, b, e2); err != nil {
			t.Fatalf("another user: %v", err)
		}
		again, e3 := newEmailPost(alice, "m1@example.com")
		err := repo.CreateEmail(ctx, again, e3)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
			t.Errorf("second delivery for one user: err = %v, want a unique violation", err)
		}

		// A message without a Message-ID cannot be recognised, and is stored.
		for range 2 {
			p, e := newEmailPost(alice, "")
			if err := repo.CreateEmail(ctx, p, e); err != nil {
				t.Errorf("CreateEmail without a Message-ID: %v", err)
			}
		}
	})

	t.Run("notify_type admits the four levels", func(t *testing.T) {
		db := SetupTestDB(t)
		repo := NewPostEmailRepository(db)
		uid := createTestUser(t, db)
		for _, level := range []post.NotifyType{post.NotifyTypeInfo, post.NotifyTypeSuccess, post.NotifyTypeWarning, post.NotifyTypeFailure} {
			p, e := newEmailPost(uid, "")
			e.NotifyType = level
			if err := repo.CreateEmail(ctx, p, e); err != nil {
				t.Errorf("CreateEmail with notify_type %q: %v", level, err)
			}
		}
		p, e := newEmailPost(uid, "")
		e.NotifyType = "critical"
		if err := repo.CreateEmail(ctx, p, e); err == nil {
			t.Error("CreateEmail accepted a notify_type outside the four levels")
		}
	})

	t.Run("the email half goes with its post", func(t *testing.T) {
		db := SetupTestDB(t)
		repo := NewPostEmailRepository(db)
		p, e := newEmailPost(createTestUser(t, db), "m1@example.com")
		if err := repo.CreateEmail(ctx, p, e); err != nil {
			t.Fatalf("CreateEmail: %v", err)
		}
		if err := db.Delete(p).Error; err != nil {
			t.Fatalf("delete post: %v", err)
		}
		var count int64
		db.Model(&post.Email{}).Where("post_id = ?", p.ID).Count(&count)
		if count != 0 {
			t.Errorf("%d email rows outlive their post", count)
		}
	})
}

func TestPostRepository_EmailSenderInLists(t *testing.T) {
	ctx := context.Background()
	db := SetupTestDB(t)
	uid := createTestUser(t, db)
	repo := NewPostRepository(db)
	markdown, err := repo.Create(ctx, "Notes", "body", uid)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	emailPost, e := newEmailPost(uid, "m1@example.com")
	if err := NewPostEmailRepository(db).CreateEmail(ctx, emailPost, e); err != nil {
		t.Fatalf("CreateEmail: %v", err)
	}

	for name, list := range map[string]func() ([]post.Post, error){
		"GetByUserID": func() ([]post.Post, error) { return repo.GetByUserID(ctx, uid, "", 0, 10) },
		"ListAll":     func() ([]post.Post, error) { return repo.ListAll(ctx, "", "", 0, 10) },
	} {
		t.Run(name, func(t *testing.T) {
			posts, err := list()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if len(posts) != 2 {
				t.Fatalf("%s returned %d posts, want 2", name, len(posts))
			}
			byQID := map[string]post.Post{}
			for _, p := range posts {
				byQID[p.QID] = p
			}

			m := byQID[markdown.QID]
			if m.Kind != post.KindMarkdown || m.Email != nil {
				t.Errorf("markdown post = kind %q, Email %v; want markdown and no email half", m.Kind, m.Email)
			}
			e := byQID[emailPost.QID]
			if e.Kind != post.KindEmail || e.Email == nil || e.Email.FromName != "Grafana" || e.Email.FromAddress != "grafana@example.com" {
				t.Errorf("email post = kind %q, Email %+v; want the sender loaded", e.Kind, e.Email)
			}
			if e.Email != nil && len(e.Email.RawMIME) != 0 {
				t.Errorf("the list loaded the %d-byte message", len(e.Email.RawMIME))
			}
		})
	}
}
