package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/feature-flag-platform/backend/internal/auth"
	"github.com/feature-flag-platform/backend/internal/cache"
	"github.com/feature-flag-platform/backend/internal/distribution"
	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/evaluator"
	"github.com/feature-flag-platform/backend/internal/metrics"
	"github.com/feature-flag-platform/backend/internal/rollback"
	"github.com/feature-flag-platform/backend/internal/service"
	"github.com/feature-flag-platform/backend/internal/storage"
	"github.com/feature-flag-platform/backend/internal/telemetry"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// ServiceMode controls which endpoint groups a server instance exposes for independent scaling.
type ServiceMode string

const (
	ModeAll          ServiceMode = "all"
	ModeManagement   ServiceMode = "management"
	ModeEvaluation   ServiceMode = "evaluation"
	ModeDistribution ServiceMode = "distribution"
)

// Server wires HTTP handlers for Management, Evaluation, Distribution (SSE), Telemetry, and Rollback APIs.
type Server struct {
	store     storage.Store
	cache     cache.ConfigCache
	eval      *evaluator.Engine
	snapshot  *service.SnapshotService
	hub       *distribution.Hub
	tracker   *telemetry.Tracker
	rollback  *rollback.Engine
	auth      *auth.Manager
	mode      ServiceMode
	mux       *http.ServeMux
}

// NewServer constructs an HTTP handler server configured for the given ServiceMode.
func NewServer(
	store storage.Store,
	c cache.ConfigCache,
	eval *evaluator.Engine,
	snapshot *service.SnapshotService,
	hub *distribution.Hub,
	tracker *telemetry.Tracker,
	rb *rollback.Engine,
	authMgr *auth.Manager,
	mode ServiceMode,
) *Server {
	if mode == "" {
		mode = ModeAll
	}
	s := &Server{
		store:    store,
		cache:    c,
		eval:     eval,
		snapshot: snapshot,
		hub:      hub,
		tracker:  tracker,
		rollback: rb,
		auth:     authMgr,
		mode:     mode,
		mux:      http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// CORS headers for dashboard & browser SDK previews
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-SDK-Key, X-Admin-API-Key, If-None-Match")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Expose-Headers", "ETag, X-Config-Version")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mux.Handle("GET /metrics", promhttp.Handler())

	if s.mode == ModeAll || s.mode == ModeManagement {
		s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
		s.mux.Handle("GET /api/v1/auth/me", s.requireAdmin(http.HandlerFunc(s.handleMe)))

		s.mux.Handle("GET /api/v1/projects", s.requireAdmin(http.HandlerFunc(s.handleListProjects)))
		s.mux.Handle("POST /api/v1/projects", s.requireEditor(http.HandlerFunc(s.handleCreateProject)))
		s.mux.Handle("GET /api/v1/projects/{projectKey}/environments", s.requireAdmin(http.HandlerFunc(s.handleListEnvironments)))

		s.mux.Handle("GET /api/v1/projects/{projectKey}/environments/{envKey}/flags", s.requireAdmin(http.HandlerFunc(s.handleListFlags)))
		s.mux.Handle("POST /api/v1/projects/{projectKey}/flags", s.requireEditor(http.HandlerFunc(s.handleCreateFlag)))
		s.mux.Handle("GET /api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}", s.requireAdmin(http.HandlerFunc(s.handleGetFlag)))
		s.mux.Handle("PATCH /api/v1/projects/{projectKey}/flags/{flagKey}", s.requireEditor(http.HandlerFunc(s.handleUpdateFlag)))
		s.mux.Handle("DELETE /api/v1/projects/{projectKey}/flags/{flagKey}", s.requireEditor(http.HandlerFunc(s.handleDeleteFlag)))

		s.mux.Handle("PATCH /api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/config", s.requireEditor(http.HandlerFunc(s.handleUpdateFlagConfig)))
		s.mux.Handle("GET /api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/versions", s.requireAdmin(http.HandlerFunc(s.handleListFlagVersions)))
		s.mux.Handle("POST /api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/restore", s.requireEditor(http.HandlerFunc(s.handleRestoreFlagVersion)))
		s.mux.Handle("PUT /api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/rollback-policy", s.requireEditor(http.HandlerFunc(s.handleUpsertRollbackPolicy)))
		s.mux.Handle("POST /api/v1/projects/{projectKey}/environments/{envKey}/flags/{flagKey}/rollback", s.requireEditor(http.HandlerFunc(s.handleManualRollback)))

		s.mux.Handle("GET /api/v1/projects/{projectKey}/environments/{envKey}/health", s.requireAdmin(http.HandlerFunc(s.handleEnvironmentHealth)))
		s.mux.Handle("POST /api/v1/projects/{projectKey}/environments/{envKey}/evaluate-preview", s.requireAdmin(http.HandlerFunc(s.handleEvaluatePreview)))
		s.mux.Handle("GET /api/v1/projects/{projectKey}/rollbacks", s.requireAdmin(http.HandlerFunc(s.handleListRollbacks)))
		s.mux.Handle("POST /api/v1/rollbacks/{eventID}/acknowledge", s.requireEditor(http.HandlerFunc(s.handleAcknowledgeRollback)))
		s.mux.Handle("GET /api/v1/audit-logs", s.requireAdmin(http.HandlerFunc(s.handleListAuditLogs)))
	}

	if s.mode == ModeAll || s.mode == ModeEvaluation || s.mode == ModeDistribution {
		s.mux.HandleFunc("GET /api/v1/sdk/snapshot", s.handleSDKSnapshot)
		s.mux.HandleFunc("GET /api/v1/sdk/stream", s.handleSDKStream)
		s.mux.HandleFunc("POST /api/v1/sdk/evaluate", s.handleSDKEvaluate)
		s.mux.HandleFunc("POST /api/v1/sdk/evaluate-all", s.handleSDKEvaluateAll)
		s.mux.HandleFunc("POST /api/v1/sdk/telemetry", s.handleSDKTelemetry)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "ok",
		"mode":   s.mode,
		"time":   time.Now().UTC(),
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.ListProjects(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "store not ready")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"status": "ready"})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractBearerOrKey(r)
		claims, err := s.auth.VerifyToken(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized: "+err.Error())
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithClaims(r.Context(), claims)))
	})
}

func (s *Server) requireEditor(next http.Handler) http.Handler {
	return s.requireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := auth.FromContext(r.Context())
		if !ok || (claims.Role != "admin" && claims.Role != "editor") {
			writeError(w, http.StatusForbidden, "forbidden: editor or admin role required")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	user, err := s.store.GetUserByEmail(r.Context(), strings.TrimSpace(req.Email))
	if err != nil || !auth.VerifyPassword(req.Password, user.PasswordHash) {
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	token, err := s.auth.IssueToken(user.ID, user.Email, user.Name, user.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"token": token,
		"user":  user,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.FromContext(r.Context())
	writeJSON(w, http.StatusOK, claims)
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"projects": projects})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key == "" || req.Name == "" {
		writeError(w, http.StatusBadRequest, "key and name are required")
		return
	}
	p, err := s.store.CreateProject(r.Context(), req.Key, req.Name, req.Description)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleListEnvironments(w http.ResponseWriter, r *http.Request) {
	proj, err := s.store.GetProjectByKey(r.Context(), r.PathValue("projectKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	envs, err := s.store.ListEnvironments(r.Context(), proj.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"project": proj, "environments": envs})
}

func (s *Server) resolveProjectEnv(ctx context.Context, projectKey, envKey string) (*domain.Project, *domain.Environment, error) {
	proj, err := s.store.GetProjectByKey(ctx, projectKey)
	if err != nil {
		return nil, nil, err
	}
	env, err := s.store.GetEnvironment(ctx, proj.ID, envKey)
	if err != nil {
		return nil, nil, err
	}
	return proj, env, nil
}

func (s *Server) handleListFlags(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	flags, err := s.store.ListFlags(r.Context(), proj.ID, env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"project":     proj,
		"environment": env,
		"flags":       flags,
	})
}

func (s *Server) handleGetFlag(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	flag, err := s.store.GetFlag(r.Context(), proj.ID, env.ID, r.PathValue("flagKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	stats := s.tracker.GetWindowStats(env.ID, flag.Flag.Key, 60)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"flag":   flag.Flag,
		"config": flag.Config,
		"policy": flag.RollbackPolicy,
		"health": stats,
	})
}

func (s *Server) handleCreateFlag(w http.ResponseWriter, r *http.Request) {
	proj, err := s.store.GetProjectByKey(r.Context(), r.PathValue("projectKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Key                 string             `json:"key"`
		Name                string             `json:"name"`
		Description         string             `json:"description"`
		Type                domain.FlagType    `json:"type"`
		Owner               string             `json:"owner"`
		Tags                []string           `json:"tags"`
		Variations          []domain.Variation `json:"variations"`
		DefaultVariationKey string             `json:"defaultVariationKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if req.Key == "" || req.Name == "" {
		writeError(w, http.StatusBadRequest, "key and name are required")
		return
	}
	if req.Type == "" {
		req.Type = domain.FlagTypeBoolean
	}
	if len(req.Variations) == 0 && req.Type == domain.FlagTypeBoolean {
		req.Variations = []domain.Variation{
			{Key: "on", Name: "On", Value: json.RawMessage(`true`)},
			{Key: "off", Name: "Off", Value: json.RawMessage(`false`)},
		}
		if req.DefaultVariationKey == "" {
			req.DefaultVariationKey = "off"
		}
	}
	if len(req.Variations) == 0 {
		writeError(w, http.StatusBadRequest, "variations are required for non-boolean flags")
		return
	}
	if req.DefaultVariationKey == "" {
		req.DefaultVariationKey = req.Variations[0].Key
	}

	claims, _ := auth.FromContext(r.Context())
	actor := "admin"
	if claims != nil {
		actor = claims.Email
	}

	flag, cfgs, err := s.store.CreateFlag(r.Context(), storage.CreateFlagInput{
		ProjectID:           proj.ID,
		Key:                 req.Key,
		Name:                req.Name,
		Description:         req.Description,
		Type:                req.Type,
		Owner:               req.Owner,
		Tags:                req.Tags,
		Variations:          req.Variations,
		DefaultVariationKey: req.DefaultVariationKey,
		Actor:               actor,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.snapshot.RefreshProjectAndPublish(r.Context(), proj.ID, "flag_created", flag.Key)
	writeJSON(w, http.StatusCreated, map[string]interface{}{"flag": flag, "configs": cfgs})
}

func (s *Server) handleUpdateFlag(w http.ResponseWriter, r *http.Request) {
	proj, err := s.store.GetProjectByKey(r.Context(), r.PathValue("projectKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Name                *string            `json:"name"`
		Description         *string            `json:"description"`
		Owner               *string            `json:"owner"`
		Tags                []string           `json:"tags"`
		Variations          []domain.Variation `json:"variations"`
		DefaultVariationKey *string            `json:"defaultVariationKey"`
		Reason              string             `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	flag, err := s.store.UpdateFlag(r.Context(), proj.ID, r.PathValue("flagKey"), storage.UpdateFlagInput{
		Name:                req.Name,
		Description:         req.Description,
		Owner:               req.Owner,
		Tags:                req.Tags,
		Variations:          req.Variations,
		DefaultVariationKey: req.DefaultVariationKey,
		Actor:               claims.Email,
		Reason:              req.Reason,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.snapshot.RefreshProjectAndPublish(r.Context(), proj.ID, "flag_updated", flag.Key)
	writeJSON(w, http.StatusOK, flag)
}

func (s *Server) handleDeleteFlag(w http.ResponseWriter, r *http.Request) {
	proj, err := s.store.GetProjectByKey(r.Context(), r.PathValue("projectKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	claims, _ := auth.FromContext(r.Context())
	flagKey := r.PathValue("flagKey")
	if err := s.store.DeleteFlag(r.Context(), proj.ID, flagKey, claims.Email); err != nil {
		writeStoreError(w, err)
		return
	}
	s.snapshot.RefreshProjectAndPublish(r.Context(), proj.ID, "flag_deleted", flagKey)
	writeJSON(w, http.StatusOK, map[string]string{"status": "archived"})
}

func (s *Server) handleUpdateFlagConfig(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Enabled                 *bool                  `json:"enabled"`
		OffVariationKey         *string                `json:"offVariationKey"`
		FallthroughVariationKey *string                `json:"fallthroughVariationKey"`
		RolloutPercentage       *float64               `json:"rolloutPercentage"`
		RolloutVariationKey     *string                `json:"rolloutVariationKey"`
		Salt                    *string                `json:"salt"`
		Allowlist               []string               `json:"allowlist"`
		Blocklist               []string               `json:"blocklist"`
		Prerequisites           []domain.Prerequisite  `json:"prerequisites"`
		TargetingRules          []domain.TargetingRule `json:"targetingRules"`
		ExpectedVersion         *int64                 `json:"expectedVersion"`
		Reason                  string                 `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	flagKey := r.PathValue("flagKey")
	updated, envVersion, err := s.store.UpdateFlagConfig(r.Context(), proj.ID, env.ID, flagKey, storage.UpdateFlagConfigInput{
		Enabled:                 req.Enabled,
		OffVariationKey:         req.OffVariationKey,
		FallthroughVariationKey: req.FallthroughVariationKey,
		RolloutPercentage:       req.RolloutPercentage,
		RolloutVariationKey:     req.RolloutVariationKey,
		Salt:                    req.Salt,
		Allowlist:               req.Allowlist,
		Blocklist:               req.Blocklist,
		Prerequisites:           req.Prerequisites,
		TargetingRules:          req.TargetingRules,
		ExpectedVersion:         req.ExpectedVersion,
		ChangeType:              "manual_update",
		Reason:                  req.Reason,
		Actor:                   claims.Email,
		ActorType:               "user",
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	_, _ = s.snapshot.RefreshAndPublish(r.Context(), env.ID, "flag_updated", flagKey)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"flag":       updated.Flag,
		"config":     updated.Config,
		"policy":     updated.RollbackPolicy,
		"envVersion": envVersion,
	})
}

func (s *Server) handleListFlagVersions(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	flag, err := s.store.GetFlag(r.Context(), proj.ID, env.ID, r.PathValue("flagKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	versions, err := s.store.ListFlagVersions(r.Context(), flag.Flag.ID, env.ID, 50)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"versions": versions})
}

func (s *Server) handleRestoreFlagVersion(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Version int64  `json:"version"`
		Reason  string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Version <= 0 {
		writeError(w, http.StatusBadRequest, "valid version is required")
		return
	}
	claims, _ := auth.FromContext(r.Context())
	flagKey := r.PathValue("flagKey")
	updated, envVersion, err := s.store.RestoreFlagVersion(r.Context(), proj.ID, env.ID, flagKey, req.Version, claims.Email, req.Reason)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	_, _ = s.snapshot.RefreshAndPublish(r.Context(), env.ID, "flag_updated", flagKey)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"flag":       updated.Flag,
		"config":     updated.Config,
		"envVersion": envVersion,
	})
}

func (s *Server) handleUpsertRollbackPolicy(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	flag, err := s.store.GetFlag(r.Context(), proj.ID, env.ID, r.PathValue("flagKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req domain.RollbackPolicy
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	req.FlagID = flag.Flag.ID
	req.EnvironmentID = env.ID
	if req.WindowSeconds <= 0 {
		req.WindowSeconds = 60
	}
	if req.MinSamples <= 0 {
		req.MinSamples = 20
	}
	if req.ErrorRateThreshold <= 0 {
		req.ErrorRateThreshold = 0.05
	}
	if req.Action == "" {
		req.Action = domain.RollbackActionDisable
	}
	if req.MaxConsecutiveRollbacks <= 0 {
		req.MaxConsecutiveRollbacks = 3
	}

	claims, _ := auth.FromContext(r.Context())
	saved, err := s.store.UpsertRollbackPolicy(r.Context(), req, claims.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleManualRollback(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	claims, _ := auth.FromContext(r.Context())
	ev, err := s.rollback.TriggerManualRollback(r.Context(), proj.ID, env.ID, r.PathValue("flagKey"), claims.Email, req.Reason)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (s *Server) handleEnvironmentHealth(w http.ResponseWriter, r *http.Request) {
	proj, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	flags, err := s.store.ListFlags(r.Context(), proj.ID, env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	windowSec := 60
	if ws, err := strconv.Atoi(r.URL.Query().Get("windowSeconds")); err == nil && ws > 0 {
		windowSec = ws
	}

	type flagHealth struct {
		FlagKey    string                   `json:"flagKey"`
		FlagName   string                   `json:"flagName"`
		Enabled    bool                     `json:"enabled"`
		RolloutPct float64                  `json:"rolloutPercentage"`
		Policy     *domain.RollbackPolicy   `json:"policy,omitempty"`
		Live       domain.FlagHealthStats   `json:"live"`
		History    []domain.FlagHealthStats `json:"history"`
	}
	var items []flagHealth
	for _, f := range flags {
		live := s.tracker.GetWindowStats(env.ID, f.Flag.Key, windowSec)
		hist, _ := s.store.ListTelemetryBuckets(r.Context(), env.ID, f.Flag.Key, 20)
		items = append(items, flagHealth{
			FlagKey:    f.Flag.Key,
			FlagName:   f.Flag.Name,
			Enabled:    f.Config.Enabled,
			RolloutPct: f.Config.RolloutPercentage,
			Policy:     f.RollbackPolicy,
			Live:       live,
			History:    hist,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"environment": env,
		"flags":       items,
	})
}

func (s *Server) handleEvaluatePreview(w http.ResponseWriter, r *http.Request) {
	_, env, err := s.resolveProjectEnv(r.Context(), r.PathValue("projectKey"), r.PathValue("envKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var req struct {
		FlagKey string             `json:"flagKey"`
		Context domain.EvalContext `json:"context"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	snap, err := s.snapshot.GetSnapshot(r.Context(), env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if req.FlagKey != "" {
		res := s.eval.Evaluate(snap, req.FlagKey, req.Context)
		writeJSON(w, http.StatusOK, res)
		return
	}
	all := s.eval.EvaluateAll(snap, req.Context)
	writeJSON(w, http.StatusOK, map[string]interface{}{"results": all, "version": snap.Version})
}

func (s *Server) handleListRollbacks(w http.ResponseWriter, r *http.Request) {
	proj, err := s.store.GetProjectByKey(r.Context(), r.PathValue("projectKey"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var envID string
	if envKey := r.URL.Query().Get("envKey"); envKey != "" {
		if env, err := s.store.GetEnvironment(r.Context(), proj.ID, envKey); err == nil {
			envID = env.ID
		}
	}
	events, err := s.store.ListRollbackEvents(r.Context(), proj.ID, envID, 100)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"rollbacks": events})
}

func (s *Server) handleAcknowledgeRollback(w http.ResponseWriter, r *http.Request) {
	claims, _ := auth.FromContext(r.Context())
	if err := s.store.AcknowledgeRollback(r.Context(), r.PathValue("eventID"), claims.Email); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "acknowledged"})
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if l, err := strconv.Atoi(q.Get("limit")); err == nil && l > 0 {
		limit = l
	}
	var projID string
	if pk := q.Get("projectKey"); pk != "" {
		if p, err := s.store.GetProjectByKey(r.Context(), pk); err == nil {
			projID = p.ID
		}
	}
	logs, err := s.store.ListAuditLogs(r.Context(), storage.AuditFilter{
		ProjectID:      projID,
		EnvironmentKey: q.Get("envKey"),
		FlagKey:        q.Get("flagKey"),
		Action:         q.Get("action"),
		Limit:          limit,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"auditLogs": logs})
}

// --- SDK / Evaluation / Distribution Handlers ---

func (s *Server) resolveSDKAuth(r *http.Request) (*domain.Environment, *domain.Project, bool) {
	sdkKey := r.Header.Get("X-SDK-Key")
	if sdkKey == "" {
		sdkKey = extractBearerOrKey(r)
	}
	if sdkKey == "" {
		sdkKey = r.URL.Query().Get("sdkKey")
	}
	if sdkKey == "" {
		return nil, nil, false
	}
	env, proj, err := s.snapshot.ResolveSDKKey(r.Context(), sdkKey)
	if err != nil {
		return nil, nil, false
	}
	return env, proj, true
}

func (s *Server) handleSDKSnapshot(w http.ResponseWriter, r *http.Request) {
	env, _, ok := s.resolveSDKAuth(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or missing SDK key")
		return
	}
	snap, err := s.snapshot.GetSnapshot(r.Context(), env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	etag := fmt.Sprintf(`"v%d"`, snap.Version)
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Config-Version", strconv.FormatInt(snap.Version, 10))

	if inm := r.Header.Get("If-None-Match"); inm == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if sinceStr := r.URL.Query().Get("sinceVersion"); sinceStr != "" {
		if sinceVer, err := strconv.ParseInt(sinceStr, 10, 64); err == nil && sinceVer >= snap.Version {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSDKStream(w http.ResponseWriter, r *http.Request) {
	env, _, ok := s.resolveSDKAuth(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or missing SDK key")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	snap, err := s.snapshot.GetSnapshot(r.Context(), env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Send initial full snapshot on connect
	initBytes, _ := json.Marshal(snap)
	_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", initBytes)
	flusher.Flush()

	client, unsub := s.hub.Subscribe(env.ID)
	defer unsub()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-client.Ch:
			if !open {
				return
			}
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "event: config_update\ndata: %s\n\n", b)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprintf(w, ": heartbeat %d\n\n", time.Now().Unix())
			flusher.Flush()
		}
	}
}

func (s *Server) handleSDKEvaluate(w http.ResponseWriter, r *http.Request) {
	env, proj, ok := s.resolveSDKAuth(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or missing SDK key")
		return
	}
	var req struct {
		FlagKey string             `json:"flagKey"`
		Context domain.EvalContext `json:"context"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.FlagKey == "" {
		writeError(w, http.StatusBadRequest, "flagKey is required")
		return
	}

	start := time.Now()
	snap, err := s.snapshot.GetSnapshot(r.Context(), env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	res := s.eval.Evaluate(snap, req.FlagKey, req.Context)
	elapsed := time.Since(start)

	metrics.FlagEvaluationsTotal.WithLabelValues(proj.Key, env.Key, res.FlagKey, res.VariationKey, string(res.Reason)).Inc()
	metrics.FlagEvaluationDuration.WithLabelValues(env.Key).Observe(elapsed.Seconds())
	s.tracker.Record(env.ID, env.Key, domain.TelemetryMetric{
		FlagKey:      res.FlagKey,
		VariationKey: res.VariationKey,
		Count:        1,
		LatencyMs:    float64(elapsed.Microseconds()) / 1000.0,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSDKEvaluateAll(w http.ResponseWriter, r *http.Request) {
	env, proj, ok := s.resolveSDKAuth(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or missing SDK key")
		return
	}
	var req struct {
		Context domain.EvalContext `json:"context"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}

	start := time.Now()
	snap, err := s.snapshot.GetSnapshot(r.Context(), env.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	results := s.eval.EvaluateAll(snap, req.Context)
	elapsed := time.Since(start)

	metrics.FlagEvaluationDuration.WithLabelValues(env.Key).Observe(elapsed.Seconds())
	for _, res := range results {
		metrics.FlagEvaluationsTotal.WithLabelValues(proj.Key, env.Key, res.FlagKey, res.VariationKey, string(res.Reason)).Inc()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version": snap.Version,
		"results": results,
	})
}

func (s *Server) handleSDKTelemetry(w http.ResponseWriter, r *http.Request) {
	env, _, ok := s.resolveSDKAuth(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or missing SDK key")
		return
	}
	var batch domain.TelemetryBatch
	if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid telemetry batch")
		return
	}
	for _, m := range batch.Metrics {
		s.tracker.Record(env.ID, env.Key, m)
	}
	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"accepted": len(batch.Metrics),
	})
}

func extractBearerOrKey(r *http.Request) string {
	if k := r.Header.Get("X-Admin-API-Key"); k != "" {
		return k
	}
	authz := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, storage.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, storage.ErrVersionMismatch):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, storage.ErrCycleDetected):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
