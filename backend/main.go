package main

import (
	"context"
	"fmt"
	"meerkat/controllers"
	"meerkat/logger"
	"meerkat/server"
	"meerkat/services"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"time"

	"github.com/go-co-op/gocron"
)

func main() {
	// Initialize logger first
	app, err := server.Setup()
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to initialize server")
	}
	db := app.DB
	cfg := app.Cfg
	clk := app.Clk
	fakeClock := app.FakeClock
	var metricsSrv *http.Server

	logger.Info().Msg("Running scheduler...")
	// Schedule the reminder task daily
	if !cfg.EmailEnabled() {
		logger.Warn().Msg("No emails will be sent: neither Resend nor SMTP is configured")
	}
	s := gocron.NewScheduler(cfg.GetReminderLocation())
	task := func() {
		// Use rate-limited version to prevent duplicate emails during rapid restarts
		if err := services.SendRemindersWithRateLimit(db, *cfg, clk); err != nil {
			logger.Error().Err(err).Msg("Error sending reminders")
		}
	}
	schedule(s.Every(1).Day().At(cfg.ReminderTime).Do(task))
	go task() // Run initially once on startup (rate-limited to prevent duplicates)
	// The delivery outbox (webhook and email retries, and first tries a restart interrupted).
	// Singleton: a run that outlasts the interval must not overlap with the next one.
	schedule(s.Every(1).Minute().SingletonMode().Do(func() {
		services.ProcessWebhookOutbox(db, *cfg)
		services.ProcessEmailOutbox(db, *cfg)
	}))
	schedule(s.Every(1).Hour().Do(func() {
		if fakeClock {
			// Purges delete for good by age: a clock set into the future would erase real data
			logger.Warn().Msg("FAKE_NOW is set: skipping the outbox purge jobs")
			return
		}
		now := clk.Now()
		if n, err := services.PurgeEmailOutbox(db, now); err != nil {
			logger.Error().Err(err).Msg("Error purging the email outbox")
		} else if n > 0 {
			logger.Info().Int64("emails", n).Msg("Purged old emails from the outbox")
		}
		if n, err := services.PurgeWebhookDeliveries(db, now); err != nil {
			logger.Error().Err(err).Msg("Error purging webhook deliveries")
		} else if n > 0 {
			logger.Info().Int64("deliveries", n).Msg("Purged old webhook deliveries")
		}
	}))
	schedule(s.Every(10).Minutes().Do(controllers.CleanupImportSessions))
	// Sync calendar subscriptions regularly (rate-limited via job lock).
	// Interval jobs also run once when the scheduler starts, so unlike the daily
	// reminder task above they need no separate startup call.
	calendarSyncTask := func() {
		services.SyncCalendarsWithRateLimit(db, *cfg, clk)
	}
	schedule(s.Every(cfg.CalDAVSyncIntervalHours).Hours().Do(calendarSyncTask))
	// Sync CardDAV contact connections regularly (rate-limited via job lock)
	contactSyncTask := func() {
		services.SyncContactsWithRateLimit(db, *cfg, clk)
	}
	schedule(s.Every(cfg.CardDAVSyncIntervalHours).Hours().Do(contactSyncTask))
	// LinkedIn sync for newly added contacts (rate-limited via job lock to daily).
	schedule(s.Every(1).Hour().Do(func() {
		services.SyncLinkedInWithRateLimit(db, *cfg, clk)
	}))
	go s.StartBlocking()

	r := app.Router

	// Create HTTP server with timeout configuration
	srv := &http.Server{
		Addr:         fmt.Sprintf(":%s", cfg.Port),
		Handler:      r,
		ReadTimeout:  time.Duration(cfg.ReadTimeout) * time.Second,
		WriteTimeout: time.Duration(cfg.WriteTimeout) * time.Second,
		IdleTimeout:  time.Duration(cfg.IdleTimeout) * time.Second,
	}

	logger.Info().
		Str("port", cfg.Port).
		Int("read_timeout", cfg.ReadTimeout).
		Int("write_timeout", cfg.WriteTimeout).
		Int("idle_timeout", cfg.IdleTimeout).
		Msg("Starting server")

	// Graceful shutdown handling
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	// Start server in a goroutine
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatal().Err(err).Msg("Failed to run server")
		}
	}()

	if metricsSrv != nil {
		// Bind before serving: a typo or a busy port must stop the start, not leave the
		// operator with metrics that silently never appear.
		ln, err := net.Listen("tcp", metricsSrv.Addr)
		if err != nil {
			logger.Fatal().Err(err).Str("addr", metricsSrv.Addr).Msg("Failed to listen for metrics (METRICS_ADDR)")
		}
		go func() {
			logger.Info().Str("addr", ln.Addr().String()).Msg("Serving metrics on a separate listener")
			if err := metricsSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
				logger.Error().Err(err).Msg("Metrics listener failed")
			}
		}()
	}

	logger.Info().Msg("Server is ready to handle requests")

	// Block until we receive a shutdown signal
	<-quit
	logger.Info().Msg("Shutting down server...")

	// Stop the scheduler first to prevent new jobs from starting
	logger.Info().Msg("Stopping scheduler...")
	s.Stop()

	// Create a deadline to wait for active requests to complete
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Attempt graceful shutdown of HTTP server
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error().Err(err).Msg("Server forced to shutdown")
	}

	if metricsSrv != nil {
		metricsCtx, metricsCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer metricsCancel()
		if err := metricsSrv.Shutdown(metricsCtx); err != nil {
			logger.Error().Err(err).Msg("Metrics listener forced to shutdown")
		}
	}

	// Close database connection
	logger.Info().Msg("Closing database connection...")
	sqlDB, err := db.DB()
	if err == nil {
		if err := sqlDB.Close(); err != nil {
			logger.Error().Err(err).Msg("Error closing database connection")
		}
	}

	logger.Info().Msg("Server exited gracefully")
}

// schedule logs a failure to register a scheduled job.
func schedule(_ *gocron.Job, err error) {
	if err != nil {
		logger.Error().Err(err).Msg("Failed to schedule job")
	}
}
