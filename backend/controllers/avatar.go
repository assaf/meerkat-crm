package controllers

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"meerkat/config"
	"meerkat/logger"
	"meerkat/models"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// gravatarBaseURL is a variable so tests can point it at a local server.
var gravatarBaseURL = "https://www.gravatar.com"

var gravatarClient = &http.Client{Timeout: 10 * time.Second}

// fetchAndStoreGravatar downloads the Gravatar for an email address (if the
// owner has one) and stores it through the same processing/storage path as
// an uploaded photo. found is false when no Gravatar exists for the address.
func fetchAndStoreGravatar(ctx context.Context, cfg *config.Config, email string) (string, string, bool, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", "", false, nil
	}
	sum := md5.Sum([]byte(email))
	url := gravatarBaseURL + "/avatar/" + hex.EncodeToString(sum[:]) + "?s=800&d=404"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", false, err
	}
	req.Header.Set("User-Agent", "MeerkatCRM/1.0 gravatar-fetch")
	resp, err := gravatarClient.Do(req)
	if err != nil {
		return "", "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", false, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", "", false, err
	}
	img, err := decodeImage(bytes.NewReader(data))
	if err != nil {
		return "", "", false, fmt.Errorf("decode gravatar for %s: %w", email, err)
	}
	img = cropToSquare(img)
	photoKey, thumbKey, err := storeProcessedPhoto(ctx, cfg, img)
	if err != nil {
		return "", "", false, err
	}
	return photoKey, thumbKey, true, nil
}

// maybeFetchGravatar fills contact.Photo from Gravatar when the feature is
// enabled and the contact has an email but no photo. Best-effort: failures
// are logged and never fail the request.
func maybeFetchGravatar(c *gin.Context, cfg *config.Config, contact *models.Contact) {
	if !cfg.GravatarAvatarFetch || contact.Photo != "" {
		return
	}
	photoKey, thumbKey, found, err := fetchAndStoreGravatar(c.Request.Context(), cfg, contact.Email)
	if err != nil {
		logger.FromContext(c).Warn().Err(err).Int64("contact_id", int64(contact.ID)).Msg("Gravatar fetch failed")
		return
	}
	if !found {
		return
	}
	contact.Photo = photoKey
	contact.PhotoThumbnailFile = thumbKey
	contact.LegacyThumbnail = ""
	db := c.MustGet("db").(*gorm.DB)
	if err := db.Model(contact).Select("photo", "photo_thumbnail_file", "photo_thumbnail").Updates(map[string]any{
		"photo": contact.Photo, "photo_thumbnail_file": contact.PhotoThumbnailFile, "photo_thumbnail": contact.LegacyThumbnail,
	}).Error; err != nil {
		logger.FromContext(c).Warn().Err(err).Int64("contact_id", int64(contact.ID)).Msg("Saving Gravatar photo failed")
	}
}

// BackfillGravatarAvatars fills missing photos from Gravatar for up to 50
// contacts per call. Called hourly by the scheduler/cron tick when enabled;
// contacts already filled (or without a Gravatar) are skipped next call by
// the photo check / not rewritten, so repeated calls are safe.
func BackfillGravatarAvatars(ctx context.Context, db *gorm.DB, cfg *config.Config) {
	if !cfg.GravatarAvatarFetch {
		return
	}
	var contacts []models.Contact
	if err := db.Where("deleted_at IS NULL AND (photo IS NULL OR photo = '') AND email IS NOT NULL AND email <> ''").
		Limit(50).Find(&contacts).Error; err != nil {
		logger.Error().Err(err).Msg("Gravatar backfill query failed")
		return
	}
	filled := 0
	for i := range contacts {
		contact := &contacts[i]
		photoKey, thumbKey, found, err := fetchAndStoreGravatar(ctx, cfg, contact.Email)
		if err != nil || !found {
			continue
		}
		contact.Photo = photoKey
		contact.PhotoThumbnailFile = thumbKey
		contact.LegacyThumbnail = ""
		if err := db.Model(contact).Select("photo", "photo_thumbnail_file", "photo_thumbnail").Updates(map[string]any{
			"photo": contact.Photo, "photo_thumbnail_file": contact.PhotoThumbnailFile, "photo_thumbnail": contact.LegacyThumbnail,
		}).Error; err != nil {
			logger.Error().Err(err).Int64("contact_id", int64(contact.ID)).Msg("Saving Gravatar photo failed")
			continue
		}
		filled++
	}
	if filled > 0 {
		logger.Info().Int("filled", filled).Msg("Gravatar backfill filled contact photos")
	}
}
