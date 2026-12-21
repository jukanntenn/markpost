// Package cmd provides CLI commands for the application.
package cmd

import (
	"context"
	"fmt"

	"markpost/internal/config"
	"markpost/internal/infra"
	"markpost/internal/jobs"
)

// RunPruneExpiredPosts prunes expired posts from the database on demand; the
// server schedules the same pass on its own.
func RunPruneExpiredPosts(configPath string, dryRun bool, batchSize int) error {
	if err := config.Load(configPath); err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	cfg := config.Get()

	dbInstance, err := infra.New(cfg.DB.DSN, cfg.DB.Timezone)
	if err != nil {
		return fmt.Errorf("failed to initialize database: %w", err)
	}

	retentionDays := cfg.Post.RetentionDays

	postRepo := infra.NewPostRepository(dbInstance.DB())

	if dryRun {
		count, err := postRepo.CountExpired(context.Background(), retentionDays)
		if err != nil {
			return fmt.Errorf("failed to count expired posts: %w", err)
		}

		fmt.Printf("Dry run: %d posts past their effective retention would be deleted\n", count)
		return nil
	}

	deleted, err := jobs.PruneExpiredPosts(context.Background(), dbInstance.DB(), retentionDays, batchSize)
	if err != nil {
		return err
	}

	fmt.Printf("Pruning expired posts completed (%d deleted)\n", deleted)
	return nil
}
