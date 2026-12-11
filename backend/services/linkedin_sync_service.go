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
	acquired, err := acquireJobLock(db, models.JobNameLinkedinSync, 23*time.Hour, clk.Now())
	if err != nil {
		logger.Error().Err(err).Msg("Error checking linkedin sync job lock")
		return
	}
	if !acquired {
		logger.Info().Msg("Skipping linkedin sync job - rate limited")
		return
	}

	sqlDB, err := db.DB()
	if err != nil {
		logger.Error().Err(err).Msg("Error getting sql DB for linkedin sync")
		return
	}
	sum, err := linkedin.SyncContacts(context.Background(), sqlDB, linkedin.Options{
		APIKey: cfg.HarvestAPIKey,
		Limit:  cfg.LinkedinSyncDailyLimit,
		Apply:  true,
	})
	if err != nil {
		logger.Error().Err(err).Msg("Error running linkedin sync")
		_ = releaseJobLock(db, models.JobNameLinkedinSync, false, clk.Now())
		return
	}
	if err := releaseJobLock(db, models.JobNameLinkedinSync, true, clk.Now()); err != nil {
		logger.Error().Err(err).Msg("Error releasing linkedin sync job lock")
	}
	logger.Info().Int("synced", sum.Counts["synced"]).Int("not_found", sum.Counts["not_found"]).Float64("cost", sum.Cost).Msg("LinkedIn sync complete")
}
