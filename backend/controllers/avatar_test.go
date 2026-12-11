package controllers

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"meerkat/config"
	"meerkat/models"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gravatarTestServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.RGBA{200, 50, 50, 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	pngBytes := buf.Bytes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func withGravatarServer(t *testing.T, status int) string {
	t.Helper()
	srv := gravatarTestServer(t, status)
	old := gravatarBaseURL
	gravatarBaseURL = srv.URL
	t.Cleanup(func() { gravatarBaseURL = old })
	return srv.URL
}

func TestFetchAndStoreGravatarFound(t *testing.T) {
	withGravatarServer(t, http.StatusOK)
	cfg := &config.Config{ProfilePhotoDir: t.TempDir(), GravatarAvatarFetch: true}

	photoKey, thumbKey, found, err := fetchAndStoreGravatar(context.Background(), cfg, "Test@Example.COM")
	require.NoError(t, err)
	assert.True(t, found)
	assert.NotEmpty(t, photoKey)
	assert.NotEmpty(t, thumbKey)
	for _, key := range []string{photoKey, thumbKey} {
		_, err := os.Stat(filepath.Join(cfg.ProfilePhotoDir, key))
		assert.NoError(t, err, key)
	}
}

func TestFetchAndStoreGravatarNotFound(t *testing.T) {
	withGravatarServer(t, http.StatusNotFound)
	cfg := &config.Config{ProfilePhotoDir: t.TempDir(), GravatarAvatarFetch: true}

	photoKey, thumbKey, found, err := fetchAndStoreGravatar(context.Background(), cfg, "nobody@example.com")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, photoKey)
	assert.Empty(t, thumbKey)
}

func TestBackfillGravatarAvatars(t *testing.T) {
	withGravatarServer(t, http.StatusOK)
	db := newTestDB(t)
	user := newTestUser(t, db, "owner", false)
	contact := newTestContact(t, db, user.ID, "Mine")
	contact.Email = "someone@example.com"
	require.NoError(t, db.Save(&contact).Error)

	cfg := &config.Config{ProfilePhotoDir: t.TempDir(), GravatarAvatarFetch: true}
	BackfillGravatarAvatars(context.Background(), db, cfg)

	var after models.Contact
	require.NoError(t, db.First(&after, contact.ID).Error)
	assert.NotEmpty(t, after.Photo)
	_, err := os.Stat(filepath.Join(cfg.ProfilePhotoDir, after.Photo))
	assert.NoError(t, err)
}
