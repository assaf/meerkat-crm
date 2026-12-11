package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"meerkat/clock"
	"meerkat/config"
	"meerkat/controllers"
	"meerkat/database"
	apperrors "meerkat/errors"
	"meerkat/i18n"
	"meerkat/logger"
	"meerkat/metrics"
	"meerkat/middleware"
	"meerkat/routes"
	"meerkat/services"
	"net/http"
	"os"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"gorm.io/gorm"
)

// App is a fully wired Meerkat server: database, config, clock, and router.
// main() serves it over TCP with the gocron scheduler; the Vercel function
// entrypoint serves the same router and drives RunDueTasks from Vercel Cron.
type App struct {
	Router    *gin.Engine
	DB        *gorm.DB
	Cfg       *config.Config
	Clk       clock.Clock
	FakeClock bool
}

// Setup loads configuration, connects the database (Postgres when
// DATABASE_URL is set, SQLite otherwise), runs migrations, and builds the
// HTTP router with all middleware and routes registered.
func Setup() (*App, error) {
	serverless := os.Getenv("VERCEL") != ""
	release := serverless || os.Getenv("GIN_MODE") == "release"
	if release {
		gin.SetMode(gin.ReleaseMode)
	}
	logLevel := os.Getenv("LOG_LEVEL")
	if logLevel == "" {
		logLevel = "info"
	}
	prettyLog := false
	switch os.Getenv("LOG_PRETTY") {
	case "true", "1":
		prettyLog = true
	case "false", "0":
		prettyLog = false
	default:
		prettyLog = !release
	}
	logger.InitLogger(logger.Config{Level: logLevel, Pretty: prettyLog})

	cfg := config.LoadConfig()
	if errs := cfg.Validate(); len(errs) > 0 {
		return nil, fmt.Errorf("invalid configuration: %v", errs)
	}
	if weak := cfg.WeakJWTSecret(); weak != "" {
		log.Printf("WARNING: %s\n    Make a new value with: openssl rand -base64 32\n    Changing JWT_SECRET_KEY signs everyone out. Do not change ENCRYPTION_KEY.", weak)
	}

	clk, fakeClock, err := clock.FromEnv(cfg.FakeNow)
	if err != nil {
		return nil, fmt.Errorf("invalid FAKE_NOW: %w", err)
	}
	if fakeClock {
		logger.Warn().Str("fake_now", cfg.FakeNow).Msg("FAKE_NOW is set: the clock started at this time. Do not use this on a real instance")
	}

	if err := i18n.Init(); err != nil {
		return nil, fmt.Errorf("initializing i18n: %w", err)
	}

	var db *gorm.DB
	if os.Getenv("DATABASE_URL") != "" {
		if serverless {
			// Cold-start path: one schema-version query instead of full
			// migration setup; OpenPostgres migrates only if behind.
			db, err = database.OpenPostgres(os.Getenv("DATABASE_URL"))
		} else {
			db, err = database.InitDBPostgres(os.Getenv("DATABASE_URL"))
		}
	} else {
		db, err = database.InitDB(cfg.DBPath)
	}
	if err != nil {
		return nil, fmt.Errorf("initializing database: %w", err)
	}
	db.NowFunc = clk.Now
	jwt.TimeFunc = clk.Now

	prepareEncryptionKey(db, cfg)

	app := &App{DB: db, Cfg: cfg, Clk: clk, FakeClock: fakeClock}
	app.Router = buildRouter(app)
	return app, nil
}

func buildRouter(app *App) *gin.Engine {
	cfg, db, clk := app.Cfg, app.DB, app.Clk

	if cfg.MetricsEnabled {
		services.RegisterJobMetrics(metrics.Default, db)
		services.RegisterOutboxMetrics(metrics.Default, db)
	}

	r := gin.Default()
	// Vercel puts the OIDC token in the x-vercel-oidc-token request header;
	// photo storage exchanges it for S3 credentials (see controllers).
	r.Use(func(c *gin.Context) {
		if tok := c.GetHeader("x-vercel-oidc-token"); tok != "" {
			c.Request = c.Request.WithContext(controllers.WithOIDCToken(c.Request.Context(), tok))
		}
		c.Next()
	})
	if cfg.MetricsEnabled {
		r.Use(metrics.DefaultHTTP().Middleware())
	}
	r.MaxMultipartMemory = 10 << 20 // 10 MB

	// For production, set FRONTEND_URL to specific origin(s) like "https://yourdomain.com"
	corsConfig := cors.Config{
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "PROPFIND", "REPORT", "MKCOL", "COPY", "MOVE"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "Depth", "If-Match", "If-None-Match"},
		ExposeHeaders:    []string{"Content-Length", "ETag", "Content-Disposition"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour, // Cache preflight for 12 hours
	}
	if cfg.FrontendURL == "*" {
		corsConfig.AllowOriginFunc = func(origin string) bool { return true }
	} else {
		corsConfig.AllowOrigins = []string{cfg.FrontendURL}
	}
	r.Use(cors.New(corsConfig))
	r.Use(middleware.SecurityHeadersMiddleware(cfg.CookieSecure))
	r.Use(middleware.DefaultBodySizeLimitMiddleware())
	r.Use(middleware.RequestIDMiddleware())
	controllers.SetImportClock(clk)
	r.Use(middleware.ClockMiddleware(clk))
	r.Use(middleware.LoggingMiddleware())
	r.Use(apperrors.ErrorHandlerMiddleware())
	if err := r.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		logger.Error().Err(err).Strs("proxies", cfg.TrustedProxies).Msg("Failed to set trusted proxies")
	}
	r.Use(func(c *gin.Context) {
		c.Set("db", db)
		c.Set("cfg", *cfg)
		c.Next()
	})

	var oidcProvider *services.OIDCProvider
	if cfg.OIDC.Enabled {
		oidcCtx, oidcCancel := context.WithTimeout(context.Background(), 30*time.Second)
		var oidcErr error
		oidcProvider, oidcErr = services.InitOIDCProvider(oidcCtx, cfg)
		oidcCancel()
		if oidcErr != nil {
			logger.Fatal().Err(oidcErr).Msg("Failed to initialize OIDC provider")
		}
	}

	routes.RegisterRoutes(r, cfg, db, oidcProvider)

	// Vercel Cron entrypoint: one invocation per minute runs whatever is due.
	tick := func(c *gin.Context) {
		secret := os.Getenv("CRON_SECRET")
		if secret == "" || c.GetHeader("Authorization") != "Bearer "+secret {
			c.Status(http.StatusUnauthorized)
			return
		}
		RunDueTasks(app, app.Clk.Now())
		c.Status(http.StatusNoContent)
	}
	r.GET("/api/cron/tick", tick)
	r.POST("/api/cron/tick", tick)

	return r
}

// RunDueTasks runs every periodic job that is due at now. The TCP server in
// main() schedules the same work with gocron; on serverless platforms a
// per-minute cron invocation calls this instead.
func RunDueTasks(app *App, now time.Time) {
	db, cfg, clk := app.DB, app.Cfg, app.Clk

	// Delivery outbox: webhook and email retries.
	services.ProcessWebhookOutbox(db, *cfg)
	services.ProcessEmailOutbox(db, *cfg)

	if now.Minute()%10 == 0 {
		controllers.CleanupImportSessions()
	}

	if now.Minute() == 0 {
		if !app.FakeClock {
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
		}
		if cfg.CalDAVSyncIntervalHours > 0 && now.Hour()%cfg.CalDAVSyncIntervalHours == 0 {
			services.SyncCalendarsWithRateLimit(db, *cfg, clk)
		}
		if cfg.CardDAVSyncIntervalHours > 0 && now.Hour()%cfg.CardDAVSyncIntervalHours == 0 {
			services.SyncContactsWithRateLimit(db, *cfg, clk)
		}
		if cfg.GravatarAvatarFetch {
			controllers.BackfillGravatarAvatars(context.Background(), db, cfg)
		}
		services.SyncLinkedInWithRateLimit(db, *cfg, clk)
	}

	if now.In(cfg.GetReminderLocation()).Format("15:04") == cfg.ReminderTime {
		if err := services.SendRemindersWithRateLimit(db, *cfg, clk); err != nil {
			logger.Error().Err(err).Msg("Error sending reminders")
		}
	}
}

// prepareEncryptionKey stops the server when ENCRYPTION_KEY does not fit the database, and
// moves the passwords from before it to it (docs/deployment.md#encryption-key).
func prepareEncryptionKey(db *gorm.DB, cfg *config.Config) {
	moved, err := services.PrepareCredentialKeys(db, services.CredentialKeysOf(*cfg), cfg.EncryptionKeyReset)
	switch {
	case errors.Is(err, services.ErrEncryptionKeyNeeded), errors.Is(err, services.ErrEncryptionKeyWrong):
		log.Printf("❌ %v.\n"+
			"    To fix this, set ENCRYPTION_KEY to the value this database was encrypted with and\n"+
			"    restart Meerkat. If you restored a backup, use the key from the time of the backup.\n"+
			"    If the key is lost: set a new ENCRYPTION_KEY (openssl rand -base64 32) and\n"+
			"    ENCRYPTION_KEY_RESET=true, start Meerkat once, then remove ENCRYPTION_KEY_RESET.\n"+
			"    This deletes the stored CardDAV and calendar passwords; users must enter them again.\n"+
			"    See docs/deployment.md#encryption-key.", err)
		logger.Fatal().Msg("ENCRYPTION_KEY does not fit the database")
	case err != nil:
		logger.Fatal().Err(err).Msg("Failed to prepare ENCRYPTION_KEY")
	case cfg.EncryptionKeyBytes() == nil:
		log.Printf("❌ ENCRYPTION_KEY is not set. Meerkat starts and keeps the stored CardDAV and calendar\n"+
			"    passwords encrypted with a key derived from JWT_SECRET_KEY, but a future version will\n"+
			"    not start without it.\n%s", config.EncryptionKeySteps)
	}
	switch {
	case moved.Reset:
		log.Printf("❌ ENCRYPTION_KEY_RESET: the values of the lost key were deleted. Stored CardDAV and\n" +
			"    calendar passwords must be entered again. Remove ENCRYPTION_KEY_RESET now.")
	case cfg.EncryptionKeyReset:
		logger.Warn().Msg("ENCRYPTION_KEY_RESET is set, but ENCRYPTION_KEY fits the database: nothing was reset. Remove ENCRYPTION_KEY_RESET")
	}
	if moved.Moved > 0 {
		logger.Info().Int("passwords", moved.Moved).Msg("Moved stored CardDAV and calendar passwords to ENCRYPTION_KEY")
	}
	if moved.Failed > 0 {
		logger.Warn().Int("passwords", moved.Failed).Msg("Stored CardDAV or calendar passwords could not be decrypted and stay unchanged; their users must enter them again")
	}
}
