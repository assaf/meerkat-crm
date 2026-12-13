package services

import (
	"context"
	"time"

	"meerkat/clock"
	"meerkat/config"
	"meerkat/linkedin"
	"meerkat/logger"
	"meerkat/models"

	"gorm.io/gorm"
)

// SyncLinkedInWithRateLimit runs the daily HarvestAPI LinkedIn sync for new
// contacts (linkedin_synced_at IS NULL), bounded by
// cfg.LinkedinSyncDailyLimit. It is a no-op without an API key. The job lock
// (23h) makes the hourly cron tick run it at most once a day; stamped
// contacts (synced, not-found, or no-experience) are not retried until a
// manual -refresh backfill. Photos are intentionally not fetched here (the
// scheduled context has no per-request OIDC token for S3); the manual
// linkedinbackfill command covers photos with APPLY=1.
func SyncLinkedInWithRateLimit(db *gorm.DB, cfg config.Config, clk clock.Clock) {
	if cfg.HarvestAPIKey == "" {
		return
	}
	sum, acquired, err := runLinkedInSync(context.Background(), db, cfg, clk, 23*time.Hour)
	if err != nil {
		logger.Error().Err(err).Msg("Error running linkedin sync")
		return
	}
	if !acquired {
		logger.Info().Msg("Skipping linkedin sync job - rate limited")
		return
	}
	logger.Info().Int("synced", sum.Counts["synced"]).Int("not_found", sum.Counts["not_found"]).Float64("cost", sum.Cost).Msg("LinkedIn sync complete")
}

// RunLinkedInSyncNow runs one new-contacts LinkedIn sync immediately (manual
// button trigger). The job lock is taken with no minimum interval, so a
// second trigger while a sync is running reports started=false; a successful
// manual run also resets the daily job's 23h timer.
func RunLinkedInSyncNow(ctx context.Context, db *gorm.DB, cfg config.Config, clk clock.Clock) (linkedin.Summary, bool, error) {
	return runLinkedInSync(ctx, db, cfg, clk, 0)
}

func runLinkedInSync(ctx context.Context, db *gorm.DB, cfg config.Config, clk clock.Clock, minInterval time.Duration) (linkedin.Summary, bool, error) {
	acquired, err := acquireJobLock(db, models.JobNameLinkedinSync, minInterval, clk.Now())
	if err != nil {
		return linkedin.Summary{}, false, err
	}
	if !acquired {
		return linkedin.Summary{}, false, nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		_ = releaseJobLock(db, models.JobNameLinkedinSync, false, clk.Now())
		return linkedin.Summary{}, true, err
	}
	sum, err := linkedin.SyncContacts(ctx, sqlDB, linkedin.Options{
		APIKey:         cfg.HarvestAPIKey,
		Limit:          cfg.LinkedinSyncDailyLimit,
		FindWindowDays: cfg.LinkedinFindWindowDays,
		Apply:          true,
	})
	if err := releaseJobLock(db, models.JobNameLinkedinSync, err == nil, clk.Now()); err != nil {
		logger.Error().Err(err).Msg("Error releasing linkedin sync job lock")
	}
	return sum, true, err
}
