package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/evaluator"
	"github.com/feature-flag-platform/backend/internal/storage"
	"github.com/google/uuid"
)

// Store is a thread-safe in-memory implementation of storage.Store for tests and local runs.
type Store struct {
	mu              sync.RWMutex
	projects        map[string]domain.Project
	environments    map[string]domain.Environment
	flags           map[string]domain.Flag
	configs         map[string]domain.FlagConfig // key: flagID + ":" + envID
	versions        map[string][]domain.FlagVersion
	policies        map[string]domain.RollbackPolicy // key: flagID + ":" + envID
	rollbackEvents  []domain.RollbackEvent
	auditLogs       []domain.AuditLog
	telemetry       map[string][]domain.FlagHealthStats // key: envID + ":" + flagKey
	users           map[string]domain.User
}

// New creates a new empty memory Store.
func New() *Store {
	return &Store{
		projects:     make(map[string]domain.Project),
		environments: make(map[string]domain.Environment),
		flags:        make(map[string]domain.Flag),
		configs:      make(map[string]domain.FlagConfig),
		versions:     make(map[string][]domain.FlagVersion),
		policies:     make(map[string]domain.RollbackPolicy),
		telemetry:    make(map[string][]domain.FlagHealthStats),
		users:        make(map[string]domain.User),
	}
}

func (s *Store) Close() {}

func cfgKey(flagID, envID string) string {
	return flagID + ":" + envID
}

func (s *Store) ListProjects(_ context.Context) ([]domain.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Project, 0, len(s.projects))
	for _, p := range s.projects {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *Store) GetProjectByKey(_ context.Context, key string) (*domain.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.projects {
		if p.Key == key {
			cp := p
			return &cp, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s *Store) CreateProject(_ context.Context, key, name, description string) (*domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.projects {
		if p.Key == key {
			return nil, storage.ErrConflict
		}
	}
	now := time.Now().UTC()
	p := domain.Project{
		ID:          uuid.NewString(),
		Key:         key,
		Name:        name,
		Description: description,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.projects[p.ID] = p

	for _, envDef := range []struct{ key, name string }{
		{"development", "Development"},
		{"staging", "Staging"},
		{"production", "Production"},
	} {
		env := domain.Environment{
			ID:            uuid.NewString(),
			ProjectID:     p.ID,
			Key:           envDef.key,
			Name:          envDef.name,
			SDKKey:        fmt.Sprintf("sdk_%s_%s_%s", envDef.key[:3], key, uuid.NewString()[:8]),
			ConfigVersion: 1,
			CreatedAt:     now,
		}
		s.environments[env.ID] = env
	}
	cp := p
	return &cp, nil
}

// CreateProjectWithDeterministicKeys seeds predictable SDK keys for local/demo environments.
func (s *Store) CreateProjectWithDeterministicKeys(_ context.Context, key, name, description string, sdkKeys map[string]string) (*domain.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.projects {
		if p.Key == key {
			cp := p
			return &cp, nil
		}
	}
	now := time.Now().UTC()
	p := domain.Project{
		ID:          uuid.NewString(),
		Key:         key,
		Name:        name,
		Description: description,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.projects[p.ID] = p

	for _, envDef := range []struct{ key, name string }{
		{"development", "Development"},
		{"staging", "Staging"},
		{"production", "Production"},
	} {
		sdkKey := sdkKeys[envDef.key]
		if sdkKey == "" {
			sdkKey = fmt.Sprintf("sdk_%s_%s_%s", envDef.key[:3], key, uuid.NewString()[:8])
		}
		env := domain.Environment{
			ID:            uuid.NewString(),
			ProjectID:     p.ID,
			Key:           envDef.key,
			Name:          envDef.name,
			SDKKey:        sdkKey,
			ConfigVersion: 1,
			CreatedAt:     now,
		}
		s.environments[env.ID] = env
	}
	cp := p
	return &cp, nil
}

func (s *Store) ListEnvironments(_ context.Context, projectID string) ([]domain.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Environment
	for _, e := range s.environments {
		if e.ProjectID == projectID {
			out = append(out, e)
		}
	}
	order := map[string]int{"development": 1, "staging": 2, "production": 3}
	sort.Slice(out, func(i, j int) bool { return order[out[i].Key] < order[out[j].Key] })
	return out, nil
}

func (s *Store) GetEnvironment(_ context.Context, projectID, envKey string) (*domain.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.environments {
		if e.ProjectID == projectID && e.Key == envKey {
			cp := e
			return &cp, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s *Store) GetEnvironmentByID(_ context.Context, envID string) (*domain.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.environments[envID]
	if !ok {
		return nil, storage.ErrNotFound
	}
	cp := e
	return &cp, nil
}

func (s *Store) GetEnvironmentBySDKKey(_ context.Context, sdkKey string) (*domain.Environment, *domain.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range s.environments {
		if e.SDKKey == sdkKey {
			p := s.projects[e.ProjectID]
			ec, pc := e, p
			return &ec, &pc, nil
		}
	}
	return nil, nil, storage.ErrNotFound
}

func (s *Store) ListFlags(_ context.Context, projectID, envID string) ([]domain.FlagWithConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.FlagWithConfig
	for _, f := range s.flags {
		if f.ProjectID != projectID || f.Archived {
			continue
		}
		cfg, ok := s.configs[cfgKey(f.ID, envID)]
		if !ok {
			continue
		}
		item := domain.FlagWithConfig{Flag: f, Config: cfg}
		if pol, ok := s.policies[cfgKey(f.ID, envID)]; ok {
			pcp := pol
			item.RollbackPolicy = &pcp
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Flag.Key < out[j].Flag.Key })
	return out, nil
}

func (s *Store) GetFlag(_ context.Context, projectID, envID, flagKey string) (*domain.FlagWithConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, f := range s.flags {
		if f.ProjectID == projectID && f.Key == flagKey && !f.Archived {
			cfg, ok := s.configs[cfgKey(f.ID, envID)]
			if !ok {
				return nil, storage.ErrNotFound
			}
			item := &domain.FlagWithConfig{Flag: f, Config: cfg}
			if pol, ok := s.policies[cfgKey(f.ID, envID)]; ok {
				pcp := pol
				item.RollbackPolicy = &pcp
			}
			return item, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s *Store) CreateFlag(_ context.Context, in storage.CreateFlagInput) (*domain.Flag, []domain.FlagConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.flags {
		if f.ProjectID == in.ProjectID && f.Key == in.Key && !f.Archived {
			return nil, nil, storage.ErrConflict
		}
	}
	if _, ok := s.projects[in.ProjectID]; !ok {
		return nil, nil, storage.ErrNotFound
	}
	now := time.Now().UTC()
	owner := in.Owner
	if owner == "" {
		owner = "platform-team"
	}
	tags := in.Tags
	if tags == nil {
		tags = []string{}
	}
	flag := domain.Flag{
		ID:                  uuid.NewString(),
		ProjectID:           in.ProjectID,
		Key:                 in.Key,
		Name:                in.Name,
		Description:         in.Description,
		Type:                in.Type,
		Owner:               owner,
		Tags:                tags,
		Variations:          in.Variations,
		DefaultVariationKey: in.DefaultVariationKey,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	s.flags[flag.ID] = flag

	offKey := in.DefaultVariationKey
	rolloutKey := in.DefaultVariationKey
	if len(in.Variations) > 0 {
		rolloutKey = in.Variations[0].Key
		for _, v := range in.Variations {
			if v.Key != offKey {
				rolloutKey = v.Key
				break
			}
		}
	}

	var cfgs []domain.FlagConfig
	for id, env := range s.environments {
		if env.ProjectID != in.ProjectID {
			continue
		}
		env.ConfigVersion++
		s.environments[id] = env

		cfg := domain.FlagConfig{
			ID:                      uuid.NewString(),
			FlagID:                  flag.ID,
			EnvironmentID:           env.ID,
			Enabled:                 false,
			OffVariationKey:         offKey,
			FallthroughVariationKey: offKey,
			RolloutPercentage:       0,
			RolloutVariationKey:     rolloutKey,
			Salt:                    uuid.NewString()[:12],
			Allowlist:               []string{},
			Blocklist:               []string{},
			Prerequisites:           []domain.Prerequisite{},
			TargetingRules:          []domain.TargetingRule{},
			Version:                 1,
			UpdatedBy:               in.Actor,
			UpdatedAt:               now,
		}
		k := cfgKey(flag.ID, env.ID)
		s.configs[k] = cfg
		cfgs = append(cfgs, cfg)

		s.versions[k] = append(s.versions[k], domain.FlagVersion{
			ID:            uuid.NewString(),
			FlagID:        flag.ID,
			EnvironmentID: env.ID,
			Version:       1,
			Snapshot:      cfg,
			ChangeType:    "create",
			Reason:        "Flag created",
			ChangedBy:     in.Actor,
			CreatedAt:     now,
		})

		s.policies[k] = domain.RollbackPolicy{
			ID:                      uuid.NewString(),
			FlagID:                  flag.ID,
			EnvironmentID:           env.ID,
			Enabled:                 true,
			ErrorRateThreshold:      0.05,
			LatencyP95ThresholdMs:   0,
			WindowSeconds:           60,
			MinSamples:              20,
			CooldownSeconds:         300,
			Action:                  domain.RollbackActionDisable,
			MaxConsecutiveRollbacks: 3,
			UpdatedAt:               now,
		}
	}

	curJSON, _ := json.Marshal(flag)
	s.auditLogs = append([]domain.AuditLog{{
		ID:           uuid.NewString(),
		ProjectID:    in.ProjectID,
		FlagID:       flag.ID,
		FlagKey:      flag.Key,
		Actor:        in.Actor,
		ActorType:    "user",
		Action:       "flag.created",
		Reason:       "Flag created across environments",
		CurrentValue: curJSON,
		CreatedAt:    now,
	}}, s.auditLogs...)

	fcp := flag
	return &fcp, cfgs, nil
}

func (s *Store) UpdateFlag(_ context.Context, projectID, flagKey string, in storage.UpdateFlagInput) (*domain.Flag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, f := range s.flags {
		if f.ProjectID == projectID && f.Key == flagKey && !f.Archived {
			prevJSON, _ := json.Marshal(f)
			if in.Name != nil {
				f.Name = *in.Name
			}
			if in.Description != nil {
				f.Description = *in.Description
			}
			if in.Owner != nil {
				f.Owner = *in.Owner
			}
			if in.Tags != nil {
				f.Tags = in.Tags
			}
			if in.Variations != nil {
				f.Variations = in.Variations
			}
			if in.DefaultVariationKey != nil {
				f.DefaultVariationKey = *in.DefaultVariationKey
			}
			if in.Archived != nil {
				f.Archived = *in.Archived
			}
			f.UpdatedAt = time.Now().UTC()
			s.flags[id] = f

			for envID, env := range s.environments {
				if env.ProjectID == projectID {
					env.ConfigVersion++
					s.environments[envID] = env
				}
			}

			curJSON, _ := json.Marshal(f)
			s.auditLogs = append([]domain.AuditLog{{
				ID:            uuid.NewString(),
				ProjectID:     projectID,
				FlagID:        f.ID,
				FlagKey:       f.Key,
				Actor:         in.Actor,
				ActorType:     "user",
				Action:        "flag.updated",
				Reason:        in.Reason,
				PreviousValue: prevJSON,
				CurrentValue:  curJSON,
				CreatedAt:     f.UpdatedAt,
			}}, s.auditLogs...)

			fcp := f
			return &fcp, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s *Store) UpdateFlagConfig(_ context.Context, projectID, envID, flagKey string, in storage.UpdateFlagConfigInput) (*domain.FlagWithConfig, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var targetFlag *domain.Flag
	for _, f := range s.flags {
		if f.ProjectID == projectID && f.Key == flagKey && !f.Archived {
			cp := f
			targetFlag = &cp
			break
		}
	}
	if targetFlag == nil {
		return nil, 0, storage.ErrNotFound
	}
	env, ok := s.environments[envID]
	if !ok || env.ProjectID != projectID {
		return nil, 0, storage.ErrNotFound
	}

	k := cfgKey(targetFlag.ID, envID)
	cfg, ok := s.configs[k]
	if !ok {
		return nil, 0, storage.ErrNotFound
	}

	if in.ExpectedVersion != nil && cfg.Version != *in.ExpectedVersion {
		return nil, 0, storage.ErrVersionMismatch
	}

	if in.Prerequisites != nil {
		// Build snapshot map for cycle check
		bundles := make(map[string]domain.FlagBundle)
		for _, f := range s.flags {
			if f.ProjectID == projectID && !f.Archived {
				if c, exists := s.configs[cfgKey(f.ID, envID)]; exists {
					bundles[f.Key] = domain.FlagBundle{Flag: f, Config: c}
				}
			}
		}
		if err := evaluator.DetectPrerequisiteCycle(bundles, flagKey, in.Prerequisites); err != nil {
			return nil, 0, fmt.Errorf("%w: %v", storage.ErrCycleDetected, err)
		}
	}

	prevCfg := cfg
	prevJSON, _ := json.Marshal(prevCfg)

	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if in.OffVariationKey != nil {
		cfg.OffVariationKey = *in.OffVariationKey
	}
	if in.FallthroughVariationKey != nil {
		cfg.FallthroughVariationKey = *in.FallthroughVariationKey
	}
	if in.RolloutPercentage != nil {
		pct := *in.RolloutPercentage
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		cfg.RolloutPercentage = pct
	}
	if in.RolloutVariationKey != nil {
		cfg.RolloutVariationKey = *in.RolloutVariationKey
	}
	if in.Salt != nil {
		cfg.Salt = *in.Salt
	}
	if in.Allowlist != nil {
		cfg.Allowlist = in.Allowlist
	}
	if in.Blocklist != nil {
		cfg.Blocklist = in.Blocklist
	}
	if in.Prerequisites != nil {
		cfg.Prerequisites = in.Prerequisites
	}
	if in.TargetingRules != nil {
		cfg.TargetingRules = in.TargetingRules
	}

	now := time.Now().UTC()
	cfg.Version++
	cfg.UpdatedBy = in.Actor
	cfg.UpdatedAt = now
	s.configs[k] = cfg

	env.ConfigVersion++
	s.environments[envID] = env

	changeType := in.ChangeType
	if changeType == "" {
		changeType = "manual_update"
	}
	actorType := in.ActorType
	if actorType == "" {
		actorType = "user"
	}

	s.versions[k] = append([]domain.FlagVersion{{
		ID:            uuid.NewString(),
		FlagID:        targetFlag.ID,
		EnvironmentID: envID,
		Version:       cfg.Version,
		Snapshot:      cfg,
		ChangeType:    changeType,
		Reason:        in.Reason,
		ChangedBy:     in.Actor,
		CreatedAt:     now,
	}}, s.versions[k]...)

	action := "flag.updated"
	switch changeType {
	case "auto_rollback":
		action = "flag.auto_rollback"
	case "manual_rollback":
		action = "flag.manual_rollback"
	case "restore":
		action = "flag.restored"
	}

	curJSON, _ := json.Marshal(cfg)
	s.auditLogs = append([]domain.AuditLog{{
		ID:             uuid.NewString(),
		ProjectID:      projectID,
		EnvironmentID:  envID,
		FlagID:         targetFlag.ID,
		FlagKey:        targetFlag.Key,
		EnvironmentKey: env.Key,
		Actor:          in.Actor,
		ActorType:      actorType,
		Action:         action,
		Reason:         in.Reason,
		PreviousValue:  prevJSON,
		CurrentValue:   curJSON,
		CreatedAt:      now,
	}}, s.auditLogs...)

	// If manually re-enabled/updated by a user, clear rollback lock
	if actorType == "user" {
		if pol, exists := s.policies[k]; exists && pol.LockedUntilAck {
			pol.LockedUntilAck = false
			pol.ConsecutiveRollbacks = 0
			pol.UpdatedAt = now
			s.policies[k] = pol
		}
	}

	res := &domain.FlagWithConfig{Flag: *targetFlag, Config: cfg}
	if pol, exists := s.policies[k]; exists {
		pcp := pol
		res.RollbackPolicy = &pcp
	}
	return res, env.ConfigVersion, nil
}

func (s *Store) DeleteFlag(_ context.Context, projectID, flagKey, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, f := range s.flags {
		if f.ProjectID == projectID && f.Key == flagKey && !f.Archived {
			f.Archived = true
			f.UpdatedAt = time.Now().UTC()
			s.flags[id] = f
			for envID, env := range s.environments {
				if env.ProjectID == projectID {
					env.ConfigVersion++
					s.environments[envID] = env
				}
			}
			s.auditLogs = append([]domain.AuditLog{{
				ID:        uuid.NewString(),
				ProjectID: projectID,
				FlagID:    f.ID,
				FlagKey:   f.Key,
				Actor:     actor,
				ActorType: "user",
				Action:    "flag.archived",
				Reason:    "Flag archived",
				CreatedAt: f.UpdatedAt,
			}}, s.auditLogs...)
			return nil
		}
	}
	return storage.ErrNotFound
}

func (s *Store) BuildEnvironmentSnapshot(_ context.Context, envID string) (*domain.EnvironmentSnapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	env, ok := s.environments[envID]
	if !ok {
		return nil, storage.ErrNotFound
	}
	proj := s.projects[env.ProjectID]
	flags := make(map[string]domain.FlagBundle)
	for _, f := range s.flags {
		if f.ProjectID == env.ProjectID && !f.Archived {
			if cfg, exists := s.configs[cfgKey(f.ID, envID)]; exists {
				flags[f.Key] = domain.FlagBundle{Flag: f, Config: cfg}
			}
		}
	}
	return &domain.EnvironmentSnapshot{
		ProjectKey:     proj.Key,
		EnvironmentKey: env.Key,
		Version:        env.ConfigVersion,
		GeneratedAt:    time.Now().UTC(),
		Flags:          flags,
	}, nil
}

func (s *Store) ListFlagVersions(_ context.Context, flagID, envID string, limit int) ([]domain.FlagVersion, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.versions[cfgKey(flagID, envID)]
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	out := make([]domain.FlagVersion, len(list))
	copy(out, list)
	return out, nil
}

func (s *Store) RestoreFlagVersion(ctx context.Context, projectID, envID, flagKey string, targetVersion int64, actor, reason string) (*domain.FlagWithConfig, int64, error) {
	s.mu.RLock()
	var targetFlagID string
	for _, f := range s.flags {
		if f.ProjectID == projectID && f.Key == flagKey && !f.Archived {
			targetFlagID = f.ID
			break
		}
	}
	if targetFlagID == "" {
		s.mu.RUnlock()
		return nil, 0, storage.ErrNotFound
	}
	var snap *domain.FlagConfig
	for _, v := range s.versions[cfgKey(targetFlagID, envID)] {
		if v.Version == targetVersion {
			cp := v.Snapshot
			snap = &cp
			break
		}
	}
	s.mu.RUnlock()
	if snap == nil {
		return nil, 0, storage.ErrNotFound
	}

	if reason == "" {
		reason = fmt.Sprintf("Restored configuration to version %d", targetVersion)
	}
	return s.UpdateFlagConfig(ctx, projectID, envID, flagKey, storage.UpdateFlagConfigInput{
		Enabled:                 &snap.Enabled,
		OffVariationKey:         &snap.OffVariationKey,
		FallthroughVariationKey: &snap.FallthroughVariationKey,
		RolloutPercentage:       &snap.RolloutPercentage,
		RolloutVariationKey:     &snap.RolloutVariationKey,
		Salt:                    &snap.Salt,
		Allowlist:               snap.Allowlist,
		Blocklist:               snap.Blocklist,
		Prerequisites:           snap.Prerequisites,
		TargetingRules:          snap.TargetingRules,
		ChangeType:              "restore",
		Reason:                  reason,
		Actor:                   actor,
		ActorType:               "user",
	})
}

func (s *Store) GetRollbackPolicy(_ context.Context, flagID, envID string) (*domain.RollbackPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pol, ok := s.policies[cfgKey(flagID, envID)]
	if !ok {
		return nil, storage.ErrNotFound
	}
	cp := pol
	return &cp, nil
}

func (s *Store) UpsertRollbackPolicy(_ context.Context, policy domain.RollbackPolicy, actor string) (*domain.RollbackPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := cfgKey(policy.FlagID, policy.EnvironmentID)
	existing, ok := s.policies[k]
	if policy.ID == "" {
		if ok {
			policy.ID = existing.ID
		} else {
			policy.ID = uuid.NewString()
		}
	}
	policy.UpdatedAt = time.Now().UTC()
	s.policies[k] = policy

	var flagKey, envKey, projectID string
	if f, ok := s.flags[policy.FlagID]; ok {
		flagKey = f.Key
		projectID = f.ProjectID
	}
	if e, ok := s.environments[policy.EnvironmentID]; ok {
		envKey = e.Key
	}
	curJSON, _ := json.Marshal(policy)
	s.auditLogs = append([]domain.AuditLog{{
		ID:             uuid.NewString(),
		ProjectID:      projectID,
		EnvironmentID:  policy.EnvironmentID,
		FlagID:         policy.FlagID,
		FlagKey:        flagKey,
		EnvironmentKey: envKey,
		Actor:          actor,
		ActorType:      "user",
		Action:         "policy.updated",
		Reason:         "Updated automated rollback policy",
		CurrentValue:   curJSON,
		CreatedAt:      policy.UpdatedAt,
	}}, s.auditLogs...)

	cp := policy
	return &cp, nil
}

func (s *Store) ListAllRollbackPolicies(_ context.Context) ([]domain.RollbackPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.RollbackPolicy, 0, len(s.policies))
	for _, p := range s.policies {
		out = append(out, p)
	}
	return out, nil
}

func (s *Store) RecordRollbackEvent(_ context.Context, event domain.RollbackEvent) (*domain.RollbackEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event.ID == "" {
		event.ID = uuid.NewString()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	s.rollbackEvents = append([]domain.RollbackEvent{event}, s.rollbackEvents...)
	cp := event
	return &cp, nil
}

func (s *Store) ListRollbackEvents(_ context.Context, projectID, envID string, limit int) ([]domain.RollbackEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.RollbackEvent
	for _, ev := range s.rollbackEvents {
		if projectID != "" && ev.ProjectID != projectID {
			continue
		}
		if envID != "" && ev.EnvironmentID != envID {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *Store) AcknowledgeRollback(_ context.Context, eventID, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rollbackEvents {
		if s.rollbackEvents[i].ID == eventID {
			s.rollbackEvents[i].Acknowledged = true
			k := cfgKey(s.rollbackEvents[i].FlagID, s.rollbackEvents[i].EnvironmentID)
			if pol, ok := s.policies[k]; ok {
				pol.LockedUntilAck = false
				pol.ConsecutiveRollbacks = 0
				pol.UpdatedAt = time.Now().UTC()
				s.policies[k] = pol
			}
			s.auditLogs = append([]domain.AuditLog{{
				ID:             uuid.NewString(),
				ProjectID:      s.rollbackEvents[i].ProjectID,
				EnvironmentID:  s.rollbackEvents[i].EnvironmentID,
				FlagID:         s.rollbackEvents[i].FlagID,
				FlagKey:        s.rollbackEvents[i].FlagKey,
				EnvironmentKey: s.rollbackEvents[i].EnvironmentKey,
				Actor:          actor,
				ActorType:      "user",
				Action:         "rollback.acknowledged",
				Reason:         "Acknowledged rollback event and unlocked policy",
				CreatedAt:      time.Now().UTC(),
			}}, s.auditLogs...)
			return nil
		}
	}
	return storage.ErrNotFound
}

func (s *Store) AppendAuditLog(_ context.Context, log domain.AuditLog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if log.ID == "" {
		log.ID = uuid.NewString()
	}
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now().UTC()
	}
	s.auditLogs = append([]domain.AuditLog{log}, s.auditLogs...)
	return nil
}

func (s *Store) ListAuditLogs(_ context.Context, filter storage.AuditFilter) ([]domain.AuditLog, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.AuditLog
	for _, log := range s.auditLogs {
		if filter.ProjectID != "" && log.ProjectID != filter.ProjectID {
			continue
		}
		if filter.EnvironmentKey != "" && log.EnvironmentKey != filter.EnvironmentKey {
			continue
		}
		if filter.FlagKey != "" && log.FlagKey != filter.FlagKey {
			continue
		}
		if filter.Action != "" && log.Action != filter.Action {
			continue
		}
		out = append(out, log)
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

func (s *Store) SaveTelemetryBucket(_ context.Context, envID, flagKey string, stats domain.FlagHealthStats) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := envID + ":" + flagKey
	s.telemetry[k] = append([]domain.FlagHealthStats{stats}, s.telemetry[k]...)
	if len(s.telemetry[k]) > 120 {
		s.telemetry[k] = s.telemetry[k][:120]
	}
	return nil
}

func (s *Store) ListTelemetryBuckets(_ context.Context, envID, flagKey string, limit int) ([]domain.FlagHealthStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.telemetry[envID+":"+flagKey]
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	out := make([]domain.FlagHealthStats, len(list))
	copy(out, list)
	return out, nil
}

func (s *Store) GetUserByEmail(_ context.Context, email string) (*domain.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[email]
	if !ok {
		return nil, storage.ErrNotFound
	}
	cp := u
	return &cp, nil
}

func (s *Store) EnsureDefaultAdmin(_ context.Context, email, name, passwordHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[email]; ok {
		return nil
	}
	s.users[email] = domain.User{
		ID:           uuid.NewString(),
		Email:        email,
		Name:         name,
		Role:         "admin",
		PasswordHash: passwordHash,
		CreatedAt:    time.Now().UTC(),
	}
	return nil
}
