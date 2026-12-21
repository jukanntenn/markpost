package jobs

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"markpost/internal/config"
	"markpost/internal/infra"
)

// The shared postgres testcontainer outlives individual tests, so the package
// has to tear it down itself. See infra.RunTestMain.
func TestMain(m *testing.M) {
	os.Exit(infra.RunTestMain(m))
}

const healthchecksURL = "https://hc.example.com/ping/key/retention"

func newSweeper(db *gorm.DB, rec *recorder) *Scheduler {
	cfg := config.Config{}
	cfg.Post.RetentionDays = 7
	cfg.Delivery.HistoryRetention = 168 * time.Hour
	cfg.Retention.BatchSize = 1000
	cfg.Retention.HealthchecksURL = healthchecksURL
	return &Scheduler{
		cfg:           cfg,
		db:            db,
		client:        rec.client(),
		retentionPing: newHealthchecks(healthchecksURL, rec.client()),
	}
}

func TestSweepPrunesAndReportsSuccess(t *testing.T) {
	db := infra.SetupTestDB(t)
	ctx := context.Background()
	u, err := infra.NewUserRepository(db, 16).Create(ctx, "sweep@example.com", "sweeper", "password")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	posts := infra.NewPostRepository(db)
	old, err := posts.Create(ctx, "Old Post", "Body", u.ID)
	if err != nil {
		t.Fatalf("create old post: %v", err)
	}
	if err := db.Model(&old).Update("created_at", time.Now().AddDate(0, 0, -10)).Error; err != nil {
		t.Fatalf("age old post: %v", err)
	}
	if _, err := posts.Create(ctx, "New Post", "Body", u.ID); err != nil {
		t.Fatalf("create new post: %v", err)
	}
	rec := &recorder{}

	if err := newSweeper(db, rec).sweep(ctx); err != nil {
		t.Fatalf("sweep = %v, want nil", err)
	}

	if count, _ := posts.CountAll(ctx, "", ""); count != 1 {
		t.Errorf("posts left = %d, want 1", count)
	}
	want := []string{
		"GET hc.example.com/ping/key/retention/start? []",
		"POST hc.example.com/ping/key/retention? [posts deleted=1 history deleted=0]",
	}
	if got := rec.calls(); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("pings = %q, want %q", got, want)
	}
}

// Both passes must run and the failure must reach Healthchecks as a /fail.
func TestSweepReportsFailure(t *testing.T) {
	db := infra.SetupTestDB(t)
	pool, err := db.DB()
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("close pool: %v", err)
	}
	rec := &recorder{}

	err = newSweeper(db, rec).sweep(context.Background())
	if err == nil {
		t.Fatal("sweep = nil, want an error")
	}
	for _, pass := range []string{"expired posts", "delivery history"} {
		if !strings.Contains(err.Error(), pass) {
			t.Errorf("error %q does not name the %s pass", err, pass)
		}
	}

	calls := rec.calls()
	if len(calls) != 2 || calls[0] != "GET hc.example.com/ping/key/retention/start? []" {
		t.Fatalf("pings = %q, want start then fail", calls)
	}
	if !strings.HasPrefix(calls[1], "POST hc.example.com/ping/key/retention/fail? [") ||
		!strings.Contains(calls[1], "posts deleted=0 history deleted=0") {
		t.Errorf("fail ping = %q, want the error and the counts", calls[1])
	}
}
