package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"markpost/internal/infra"
)

// PruneExpiredPosts deletes the posts past their effective retention and
// returns how many were deleted.
func PruneExpiredPosts(ctx context.Context, db *gorm.DB, retentionDays, batchSize int) (int, error) {
	pruned, err := infra.NewPostRepository(db).PruneExpired(ctx, retentionDays, batchSize)
	if err != nil {
		return 0, fmt.Errorf("failed to cleanup expired posts: %w", err)
	}
	return len(pruned), nil
}

// PruneDeliveryHistory deletes the delivery_history rows past their effective
// retention and returns how many were deleted.
func PruneDeliveryHistory(ctx context.Context, db *gorm.DB, retention time.Duration, batchSize int) (int64, error) {
	deleted, err := infra.NewAttemptRepository(db).PruneHistory(ctx, retention, batchSize)
	if err != nil {
		return 0, fmt.Errorf("failed to prune delivery history: %w", err)
	}
	return deleted, nil
}

// sweep runs both prune passes and reports the outcome to Healthchecks. The
// history pass runs even when the posts pass fails: each is independent, and
// one failing must not leave the other's rows behind.
func (s *Scheduler) sweep(ctx context.Context) error {
	s.retentionPing.start(ctx)

	var errs []error
	posts, err := PruneExpiredPosts(ctx, s.db, s.cfg.Post.RetentionDays, s.cfg.Retention.BatchSize)
	if err != nil {
		errs = append(errs, err)
	}
	history, err := PruneDeliveryHistory(ctx, s.db, s.cfg.Delivery.HistoryRetention, s.cfg.Retention.BatchSize)
	if err != nil {
		errs = append(errs, err)
	}
	summary := fmt.Sprintf("posts deleted=%d history deleted=%d", posts, history)

	if err := errors.Join(errs...); err != nil {
		slog.Error("retention sweep failed", "posts", posts, "history", history, "error", err)
		s.retentionPing.fail(ctx, err.Error()+"\n"+summary)
		return err
	}
	slog.Info("retention sweep completed", "posts", posts, "history", history)
	s.retentionPing.success(ctx, summary)
	return nil
}
