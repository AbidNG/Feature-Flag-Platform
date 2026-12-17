package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/feature-flag-platform/backend/internal/api"
	"github.com/feature-flag-platform/backend/internal/auth"
	"github.com/feature-flag-platform/backend/internal/cache"
	"github.com/feature-flag-platform/backend/internal/distribution"
	"github.com/feature-flag-platform/backend/internal/evaluator"
	"github.com/feature-flag-platform/backend/internal/rollback"
	"github.com/feature-flag-platform/backend/internal/service"
	"github.com/feature-flag-platform/backend/internal/storage"
	"github.com/feature-flag-platform/backend/internal/storage/memory"
	"github.com/feature-flag-platform/backend/internal/storage/postgres"
	"github.com/feature-flag-platform/backend/internal/telemetry"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	port := envOr("PORT", "8080")
	mode := api.ServiceMode(envOr("SERVICE_MODE", string(api.ModeAll)))
	storageMode := envOr("STORAGE_MODE", "auto")
	pgDSN := os.Getenv("POSTGRES_DSN")
	redisAddr := os.Getenv("REDIS_ADDR")
	redisPassword := os.Getenv("REDIS_PASSWORD")
	jwtSecret := envOr("JWT_SECRET", "ffp-dev-jwt-secret-key")
	adminAPIKey := envOr("ADMIN_API_KEY", "ffp-admin-key-dev")
	adminEmail := envOr("ADMIN_EMAIL", "admin@featureflags.dev")
	adminPassword := envOr("ADMIN_PASSWORD", "admin123")

	var store storage.Store
	if storageMode == "postgres" || (storageMode == "auto" && pgDSN != "") {
		pgStore, err := postgres.New(ctx, pgDSN)
		if err != nil {
			log.Fatalf("failed to connect to postgres: %v", err)
		}
		if err := pgStore.RunMigrations(ctx); err != nil {
			log.Fatalf("failed to run migrations: %v", err)
		}
		store = pgStore
		log.Printf("[startup] connected to PostgreSQL and applied migrations")
	} else {
		store = memory.New()
		log.Printf("[startup] using in-memory store (set POSTGRES_DSN for PostgreSQL)")
	}
	defer store.Close()

	if err := storage.SeedDemoData(ctx, store, auth.HashPassword(adminPassword)); err != nil {
		log.Printf("[startup] seed warning: %v", err)
	}
	if adminEmail != "admin@featureflags.dev" {
		_ = store.EnsureDefaultAdmin(ctx, adminEmail, "Platform Admin", auth.HashPassword(adminPassword))
	}

	var cfgCache cache.ConfigCache
	if redisAddr != "" {
		rc, err := cache.NewRedis(ctx, redisAddr, redisPassword, 0)
		if err != nil {
			log.Printf("[startup] redis connection failed (%v), falling back to in-memory cache", err)
			cfgCache = cache.NewMemory()
		} else {
			cfgCache = rc
			log.Printf("[startup] connected to Redis at %s (L1+L2+PubSub enabled)", redisAddr)
		}
	} else {
		cfgCache = cache.NewMemory()
		log.Printf("[startup] using in-memory cache & pubsub (set REDIS_ADDR for Redis)")
	}
	defer cfgCache.Close()

	evalEngine := evaluator.New()
	snapshotSvc := service.NewSnapshotService(store, cfgCache)
	hub := distribution.NewHub(cfgCache)
	hub.Start(ctx)

	var tracker *telemetry.Tracker
	if dm, ok := cfgCache.(telemetry.DistributedMetrics); ok {
		tracker = telemetry.NewTracker(store, dm)
	} else {
		tracker = telemetry.NewTracker(store)
	}
	tracker.StartFlusher(ctx, 15*time.Second)

	rbIntervalMs := 2000
	if v, err := strconv.Atoi(os.Getenv("ROLLBACK_INTERVAL_MS")); err == nil && v >= 200 {
		rbIntervalMs = v
	}
	rbEngine := rollback.NewEngine(store, tracker, snapshotSvc, time.Duration(rbIntervalMs)*time.Millisecond)
	if mode == api.ModeAll || mode == "rollback" {
		rbEngine.Start(ctx)
		log.Printf("[startup] automated rollback engine started (interval=%dms)", rbIntervalMs)
	}

	authMgr := auth.NewManager(jwtSecret, adminAPIKey)
	srv := api.NewServer(store, cfgCache, evalEngine, snapshotSvc, hub, tracker, rbEngine, authMgr, mode)

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("[startup] Feature Flag Platform listening on :%s (mode=%s)", port, mode)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("[shutdown] draining server...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}
