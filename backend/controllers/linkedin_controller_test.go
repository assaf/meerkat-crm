package controllers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSyncLinkedInNotConfigured verifies the manual LinkedIn sync trigger
// fails cleanly (503) instead of calling HarvestAPI without a key when none
// is configured. The success path is covered by the linkedin package unit
// tests and the live APPLY pilot; it must not burn API credits in CI.
func TestSyncLinkedInNotConfigured(t *testing.T) {
	_, router := setupRouter()
	router.POST("/linkedin/sync", SyncLinkedIn)

	req, _ := http.NewRequest("POST", "/linkedin/sync", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "HARVEST_API_KEY")
}
