package controllers

import (
	"context"
	"net/http"
	"time"

	apperrors "meerkat/errors"
	"meerkat/middleware"
	"meerkat/models"
	"meerkat/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SyncLinkedIn runs one bounded new-contacts-only LinkedIn sync (the same
// work as the daily job) and reports counts synchronously. It is capped by
// LINKEDIN_SYNC_DAILY_LIMIT and a 45s request context so it returns within
// the serverless function budget; anything left stays unstamped for the
// next run. The shared job lock prevents concurrent runs.
func SyncLinkedIn(c *gin.Context) {
	db := c.MustGet("db").(*gorm.DB)
	cfg := currentConfig(c)
	if cfg.HarvestAPIKey == "" {
		apperrors.AbortWithError(c, apperrors.ErrExternal("LinkedIn", "sync is not configured (HARVEST_API_KEY missing)"))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	sum, started, err := services.RunLinkedInSyncNow(ctx, db, cfg, middleware.RequestClock(c))
	if err != nil {
		apperrors.AbortWithError(c, apperrors.ErrInternal("LinkedIn sync failed"))
		return
	}
	if !started {
		apperrors.AbortWithError(c, apperrors.ErrConflict("a LinkedIn sync is already running"))
		return
	}

	days := cfg.LinkedinFindWindowDays
	if days <= 0 {
		days = 7
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	var remaining int64
	db.Model(&models.Contact{}).
		Where("linkedin_synced_at IS NULL AND (urls LIKE ? OR created_at > ?)", "%linkedin.com/in/%", cutoff).
		Count(&remaining)

	processed := sum.Counts["synced"] + sum.Counts["no_entries"] + sum.Counts["not_found"]
	c.JSON(http.StatusOK, gin.H{
		"synced":       sum.Counts["synced"],
		"no_entries":   sum.Counts["no_entries"],
		"not_found":    sum.Counts["not_found"],
		"fetch_failed": sum.Counts["fetch_failed"],
		"processed":    processed,
		"remaining":    remaining,
		"cost":         sum.Cost,
	})
}
