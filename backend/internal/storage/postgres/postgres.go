package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/evaluator"
	"github.com/feature-flag-platform/backend/internal/storage"
	"github.com/feature-flag-platform/backend/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store implements storage.Store backed by PostgreSQL via pgxpool.
type Store struct {
	pool *pgxpool.Pool
}

// New connects to PostgreSQL and returns a Store.
func New(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse postgres dsn: %w", err)
	}
	cfg.MaxConns = 20
	cfg.MinConns = 2
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

// RunMigrations executes embedded SQL migration scripts idempotently.
func (s *Store) RunMigrations(ctx context.Context) error {
	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		sqlBytes, err := migrations.FS.ReadFile(entry.Name())
		if err != nil {
			return err
		}
		if _, err := s.pool.Exec(ctx, string(sqlBytes)); err != nil {
			return fmt.Errorf("migration %s failed: %w", entry.Name(), err)
		}
	}
	return nil
}

func (s *Store) Close() {
	s.pool.Close()
}

func mapPGError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return storage.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return storage.ErrConflict
	}
	return err
}

func (s *Store) ListProjects(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, key, name, description, created_at, updated_at FROM projects ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Project
	for rows.Next() {
		var p domain.Project
		if err := rows.Scan(&p.ID, &p.Key, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProjectByKey(ctx context.Context, key string) (*domain.Project, error) {
	var p domain.Project
	err := s.pool.QueryRow(ctx, `SELECT id, key, name, description, created_at, updated_at FROM projects WHERE key = $1`, key).
		Scan(&p.ID, &p.Key, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &p, nil
}

func (s *Store) CreateProject(ctx context.Context, key, name, description string) (*domain.Project, error) {
	return s.CreateProjectWithDeterministicKeys(ctx, key, name, description, nil)
}

func (s *Store) CreateProjectWithDeterministicKeys(ctx context.Context, key, name, description string, sdkKeys map[string]string) (*domain.Project, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var existing domain.Project
	err = tx.QueryRow(ctx, `SELECT id, key, name, description, created_at, updated_at FROM projects WHERE key = $1`, key).
		Scan(&existing.ID, &existing.Key, &existing.Name, &existing.Description, &existing.CreatedAt, &existing.UpdatedAt)
	if err == nil && sdkKeys != nil {
		return &existing, nil
	}

	var p domain.Project
	err = tx.QueryRow(ctx, `
		INSERT INTO projects (key, name, description)
		VALUES ($1, $2, $3)
		RETURNING id, key, name, description, created_at, updated_at
	`, key, name, description).Scan(&p.ID, &p.Key, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}

	for _, envDef := range []struct{ key, name string }{
		{"development", "Development"},
		{"staging", "Staging"},
		{"production", "Production"},
	} {
		sdkKey := ""
		if sdkKeys != nil {
			sdkKey = sdkKeys[envDef.key]
		}
		if sdkKey == "" {
			sdkKey = fmt.Sprintf("sdk_%s_%s_%s", envDef.key[:3], key, uuid.NewString()[:8])
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO environments (project_id, key, name, sdk_key)
			VALUES ($1, $2, $3, $4)
		`, p.ID, envDef.key, envDef.name, sdkKey); err != nil {
			return nil, mapPGError(err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) ListEnvironments(ctx context.Context, projectID string) ([]domain.Environment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, project_id, key, name, sdk_key, config_version, created_at
		FROM environments
		WHERE project_id = $1
		ORDER BY CASE key WHEN 'development' THEN 1 WHEN 'staging' THEN 2 WHEN 'production' THEN 3 ELSE 4 END
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Environment
	for rows.Next() {
		var e domain.Environment
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Key, &e.Name, &e.SDKKey, &e.ConfigVersion, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetEnvironment(ctx context.Context, projectID, envKey string) (*domain.Environment, error) {
	var e domain.Environment
	err := s.pool.QueryRow(ctx, `
		SELECT id, project_id, key, name, sdk_key, config_version, created_at
		FROM environments WHERE project_id = $1 AND key = $2
	`, projectID, envKey).Scan(&e.ID, &e.ProjectID, &e.Key, &e.Name, &e.SDKKey, &e.ConfigVersion, &e.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &e, nil
}

func (s *Store) GetEnvironmentByID(ctx context.Context, envID string) (*domain.Environment, error) {
	var e domain.Environment
	err := s.pool.QueryRow(ctx, `
		SELECT id, project_id, key, name, sdk_key, config_version, created_at
		FROM environments WHERE id = $1
	`, envID).Scan(&e.ID, &e.ProjectID, &e.Key, &e.Name, &e.SDKKey, &e.ConfigVersion, &e.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &e, nil
}

func (s *Store) GetEnvironmentBySDKKey(ctx context.Context, sdkKey string) (*domain.Environment, *domain.Project, error) {
	var e domain.Environment
	var p domain.Project
	err := s.pool.QueryRow(ctx, `
		SELECT e.id, e.project_id, e.key, e.name, e.sdk_key, e.config_version, e.created_at,
		       p.id, p.key, p.name, p.description, p.created_at, p.updated_at
		FROM environments e
		JOIN projects p ON p.id = e.project_id
		WHERE e.sdk_key = $1
	`, sdkKey).Scan(
		&e.ID, &e.ProjectID, &e.Key, &e.Name, &e.SDKKey, &e.ConfigVersion, &e.CreatedAt,
		&p.ID, &p.Key, &p.Name, &p.Description, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, nil, mapPGError(err)
	}
	return &e, &p, nil
}

func scanFlagWithConfig(rows pgx.Row) (*domain.FlagWithConfig, error) {
	var f domain.Flag
	var cfg domain.FlagConfig
	var tagsB, varsB, allowB, blockB, prereqB, rulesB []byte
	var polID *string
	var polEnabled *bool
	var polErrThresh, polLatThresh, polReducePct *float64
	var polWin, polMinSamples, polCooldown, polMaxCons, polCons *int
	var polAction *string
	var polLastRB, polUpdatedAt *time.Time
	var polLocked *bool

	err := rows.Scan(
		&f.ID, &f.ProjectID, &f.Key, &f.Name, &f.Description, &f.Type, &f.Owner, &tagsB, &varsB, &f.DefaultVariationKey, &f.Archived, &f.CreatedAt, &f.UpdatedAt,
		&cfg.ID, &cfg.FlagID, &cfg.EnvironmentID, &cfg.Enabled, &cfg.OffVariationKey, &cfg.FallthroughVariationKey, &cfg.RolloutPercentage, &cfg.RolloutVariationKey, &cfg.Salt,
		&allowB, &blockB, &prereqB, &rulesB, &cfg.Version, &cfg.UpdatedBy, &cfg.UpdatedAt,
		&polID, &polEnabled, &polErrThresh, &polLatThresh, &polWin, &polMinSamples, &polCooldown, &polAction, &polReducePct, &polMaxCons, &polCons, &polLastRB, &polLocked, &polUpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	_ = json.Unmarshal(tagsB, &f.Tags)
	_ = json.Unmarshal(varsB, &f.Variations)
	_ = json.Unmarshal(allowB, &cfg.Allowlist)
	_ = json.Unmarshal(blockB, &cfg.Blocklist)
	_ = json.Unmarshal(prereqB, &cfg.Prerequisites)
	_ = json.Unmarshal(rulesB, &cfg.TargetingRules)

	item := &domain.FlagWithConfig{Flag: f, Config: cfg}
	if polID != nil {
		item.RollbackPolicy = &domain.RollbackPolicy{
			ID:                      *polID,
			FlagID:                  f.ID,
			EnvironmentID:           cfg.EnvironmentID,
			Enabled:                 *polEnabled,
			ErrorRateThreshold:      *polErrThresh,
			LatencyP95ThresholdMs:   *polLatThresh,
			WindowSeconds:           *polWin,
			MinSamples:              *polMinSamples,
			CooldownSeconds:         *polCooldown,
			Action:                  domain.RollbackAction(*polAction),
			ReduceToPercentage:      *polReducePct,
			MaxConsecutiveRollbacks: *polMaxCons,
			ConsecutiveRollbacks:    *polCons,
			LastRollbackAt:          polLastRB,
			LockedUntilAck:          *polLocked,
			UpdatedAt:               *polUpdatedAt,
		}
	}
	return item, nil
}

const selectFlagConfigJoin = `
	SELECT f.id, f.project_id, f.key, f.name, f.description, f.type, f.owner, f.tags, f.variations, f.default_variation_key, f.archived, f.created_at, f.updated_at,
	       c.id, c.flag_id, c.environment_id, c.enabled, c.off_variation_key, c.fallthrough_variation_key, c.rollout_percentage, c.rollout_variation_key, c.salt,
	       c.allowlist, c.blocklist, c.prerequisites, c.targeting_rules, c.version, c.updated_by, c.updated_at,
	       rp.id, rp.enabled, rp.error_rate_threshold, rp.latency_p95_threshold_ms, rp.window_seconds, rp.min_samples, rp.cooldown_seconds, rp.action, rp.reduce_to_percentage, rp.max_consecutive_rollbacks, rp.consecutive_rollbacks, rp.last_rollback_at, rp.locked_until_ack, rp.updated_at
	FROM flags f
	JOIN flag_configs c ON c.flag_id = f.id AND c.environment_id = $2
	LEFT JOIN rollback_policies rp ON rp.flag_id = f.id AND rp.environment_id = $2
`

func (s *Store) ListFlags(ctx context.Context, projectID, envID string) ([]domain.FlagWithConfig, error) {
	rows, err := s.pool.Query(ctx, selectFlagConfigJoin+` WHERE f.project_id = $1 AND f.archived = FALSE ORDER BY f.key ASC`, projectID, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.FlagWithConfig
	for rows.Next() {
		item, err := scanFlagWithConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *Store) GetFlag(ctx context.Context, projectID, envID, flagKey string) (*domain.FlagWithConfig, error) {
	row := s.pool.QueryRow(ctx, selectFlagConfigJoin+` WHERE f.project_id = $1 AND f.key = $3 AND f.archived = FALSE`, projectID, envID, flagKey)
	return scanFlagWithConfig(row)
}

func (s *Store) CreateFlag(ctx context.Context, in storage.CreateFlagInput) (*domain.Flag, []domain.FlagConfig, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)

	owner := in.Owner
	if owner == "" {
		owner = "platform-team"
	}
	tags := in.Tags
	if tags == nil {
		tags = []string{}
	}
	tagsB, _ := json.Marshal(tags)
	varsB, _ := json.Marshal(in.Variations)

	var f domain.Flag
	var fTagsB, fVarsB []byte
	err = tx.QueryRow(ctx, `
		INSERT INTO flags (project_id, key, name, description, type, owner, tags, variations, default_variation_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, project_id, key, name, description, type, owner, tags, variations, default_variation_key, archived, created_at, updated_at
	`, in.ProjectID, in.Key, in.Name, in.Description, in.Type, owner, tagsB, varsB, in.DefaultVariationKey).
		Scan(&f.ID, &f.ProjectID, &f.Key, &f.Name, &f.Description, &f.Type, &f.Owner, &fTagsB, &fVarsB, &f.DefaultVariationKey, &f.Archived, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return nil, nil, mapPGError(err)
	}
	_ = json.Unmarshal(fTagsB, &f.Tags)
	_ = json.Unmarshal(fVarsB, &f.Variations)

	offKey := in.DefaultVariationKey
	rolloutKey := in.DefaultVariationKey
	for _, v := range in.Variations {
		if v.Key != offKey {
			rolloutKey = v.Key
			break
		}
	}

	envRows, err := tx.Query(ctx, `SELECT id FROM environments WHERE project_id = $1`, in.ProjectID)
	if err != nil {
		return nil, nil, err
	}
	var envIDs []string
	for envRows.Next() {
		var eid string
		if err := envRows.Scan(&eid); err != nil {
			envRows.Close()
			return nil, nil, err
		}
		envIDs = append(envIDs, eid)
	}
	envRows.Close()

	var cfgs []domain.FlagConfig
	for _, eid := range envIDs {
		salt := uuid.NewString()[:12]
		var cfg domain.FlagConfig
		err := tx.QueryRow(ctx, `
			INSERT INTO flag_configs (flag_id, environment_id, enabled, off_variation_key, fallthrough_variation_key, rollout_percentage, rollout_variation_key, salt, updated_by)
			VALUES ($1, $2, FALSE, $3, $3, 0, $4, $5, $6)
			RETURNING id, flag_id, environment_id, enabled, off_variation_key, fallthrough_variation_key, rollout_percentage, rollout_variation_key, salt, version, updated_by, updated_at
		`, f.ID, eid, offKey, rolloutKey, salt, in.Actor).
			Scan(&cfg.ID, &cfg.FlagID, &cfg.EnvironmentID, &cfg.Enabled, &cfg.OffVariationKey, &cfg.FallthroughVariationKey, &cfg.RolloutPercentage, &cfg.RolloutVariationKey, &cfg.Salt, &cfg.Version, &cfg.UpdatedBy, &cfg.UpdatedAt)
		if err != nil {
			return nil, nil, err
		}
		cfg.Allowlist = []string{}
		cfg.Blocklist = []string{}
		cfg.Prerequisites = []domain.Prerequisite{}
		cfg.TargetingRules = []domain.TargetingRule{}
		cfgs = append(cfgs, cfg)

		snapB, _ := json.Marshal(cfg)
		if _, err := tx.Exec(ctx, `
			INSERT INTO flag_versions (flag_id, environment_id, version, snapshot, change_type, reason, changed_by)
			VALUES ($1, $2, 1, $3, 'create', 'Flag created', $4)
		`, f.ID, eid, snapB, in.Actor); err != nil {
			return nil, nil, err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO rollback_policies (flag_id, environment_id, enabled, error_rate_threshold, window_seconds, min_samples, cooldown_seconds, action)
			VALUES ($1, $2, TRUE, 0.05, 60, 20, 300, 'disable')
		`, f.ID, eid); err != nil {
			return nil, nil, err
		}

		if _, err := tx.Exec(ctx, `UPDATE environments SET config_version = config_version + 1 WHERE id = $1`, eid); err != nil {
			return nil, nil, err
		}
	}

	curB, _ := json.Marshal(f)
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (project_id, flag_id, flag_key, actor, actor_type, action, reason, current_value)
		VALUES ($1, $2, $3, $4, 'user', 'flag.created', 'Flag created across environments', $5)
	`, in.ProjectID, f.ID, f.Key, in.Actor, curB); err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return &f, cfgs, nil
}

func (s *Store) UpdateFlag(ctx context.Context, projectID, flagKey string, in storage.UpdateFlagInput) (*domain.Flag, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var f domain.Flag
	var tagsB, varsB []byte
	err = tx.QueryRow(ctx, `
		SELECT id, project_id, key, name, description, type, owner, tags, variations, default_variation_key, archived, created_at, updated_at
		FROM flags WHERE project_id = $1 AND key = $2 AND archived = FALSE FOR UPDATE
	`, projectID, flagKey).Scan(&f.ID, &f.ProjectID, &f.Key, &f.Name, &f.Description, &f.Type, &f.Owner, &tagsB, &varsB, &f.DefaultVariationKey, &f.Archived, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	_ = json.Unmarshal(tagsB, &f.Tags)
	_ = json.Unmarshal(varsB, &f.Variations)
	prevB, _ := json.Marshal(f)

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

	newTagsB, _ := json.Marshal(f.Tags)
	newVarsB, _ := json.Marshal(f.Variations)
	err = tx.QueryRow(ctx, `
		UPDATE flags SET name=$1, description=$2, owner=$3, tags=$4, variations=$5, default_variation_key=$6, archived=$7, updated_at=NOW()
		WHERE id=$8 RETURNING updated_at
	`, f.Name, f.Description, f.Owner, newTagsB, newVarsB, f.DefaultVariationKey, f.Archived, f.ID).Scan(&f.UpdatedAt)
	if err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `UPDATE environments SET config_version = config_version + 1 WHERE project_id = $1`, projectID); err != nil {
		return nil, err
	}

	curB, _ := json.Marshal(f)
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (project_id, flag_id, flag_key, actor, actor_type, action, reason, previous_value, current_value)
		VALUES ($1, $2, $3, $4, 'user', 'flag.updated', $5, $6, $7)
	`, projectID, f.ID, f.Key, in.Actor, in.Reason, prevB, curB); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &f, nil
}

func (s *Store) UpdateFlagConfig(ctx context.Context, projectID, envID, flagKey string, in storage.UpdateFlagConfigInput) (*domain.FlagWithConfig, int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback(ctx)

	var envKey string
	if err := tx.QueryRow(ctx, `SELECT key FROM environments WHERE id = $1 AND project_id = $2`, envID, projectID).Scan(&envKey); err != nil {
		return nil, 0, mapPGError(err)
	}

	var f domain.Flag
	var tagsB, varsB []byte
	err = tx.QueryRow(ctx, `
		SELECT id, project_id, key, name, description, type, owner, tags, variations, default_variation_key, archived, created_at, updated_at
		FROM flags WHERE project_id = $1 AND key = $2 AND archived = FALSE
	`, projectID, flagKey).Scan(&f.ID, &f.ProjectID, &f.Key, &f.Name, &f.Description, &f.Type, &f.Owner, &tagsB, &varsB, &f.DefaultVariationKey, &f.Archived, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	_ = json.Unmarshal(tagsB, &f.Tags)
	_ = json.Unmarshal(varsB, &f.Variations)

	var cfg domain.FlagConfig
	var allowB, blockB, prereqB, rulesB []byte
	err = tx.QueryRow(ctx, `
		SELECT id, flag_id, environment_id, enabled, off_variation_key, fallthrough_variation_key, rollout_percentage, rollout_variation_key, salt,
		       allowlist, blocklist, prerequisites, targeting_rules, version, updated_by, updated_at
		FROM flag_configs WHERE flag_id = $1 AND environment_id = $2 FOR UPDATE
	`, f.ID, envID).Scan(
		&cfg.ID, &cfg.FlagID, &cfg.EnvironmentID, &cfg.Enabled, &cfg.OffVariationKey, &cfg.FallthroughVariationKey, &cfg.RolloutPercentage, &cfg.RolloutVariationKey, &cfg.Salt,
		&allowB, &blockB, &prereqB, &rulesB, &cfg.Version, &cfg.UpdatedBy, &cfg.UpdatedAt,
	)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	_ = json.Unmarshal(allowB, &cfg.Allowlist)
	_ = json.Unmarshal(blockB, &cfg.Blocklist)
	_ = json.Unmarshal(prereqB, &cfg.Prerequisites)
	_ = json.Unmarshal(rulesB, &cfg.TargetingRules)

	if in.ExpectedVersion != nil && cfg.Version != *in.ExpectedVersion {
		return nil, 0, storage.ErrVersionMismatch
	}

	if in.Prerequisites != nil {
		snap, err := s.buildEnvironmentSnapshotTx(ctx, tx, envID)
		if err == nil {
			if err := evaluator.DetectPrerequisiteCycle(snap.Flags, flagKey, in.Prerequisites); err != nil {
				return nil, 0, fmt.Errorf("%w: %v", storage.ErrCycleDetected, err)
			}
		}
	}

	prevB, _ := json.Marshal(cfg)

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
	cfg.Version++
	cfg.UpdatedBy = in.Actor

	nAllowB, _ := json.Marshal(cfg.Allowlist)
	nBlockB, _ := json.Marshal(cfg.Blocklist)
	nPreB, _ := json.Marshal(cfg.Prerequisites)
	nRuleB, _ := json.Marshal(cfg.TargetingRules)

	err = tx.QueryRow(ctx, `
		UPDATE flag_configs
		SET enabled=$1, off_variation_key=$2, fallthrough_variation_key=$3, rollout_percentage=$4, rollout_variation_key=$5,
		    salt=$6, allowlist=$7, blocklist=$8, prerequisites=$9, targeting_rules=$10, version=$11, updated_by=$12, updated_at=NOW()
		WHERE id=$13 RETURNING updated_at
	`, cfg.Enabled, cfg.OffVariationKey, cfg.FallthroughVariationKey, cfg.RolloutPercentage, cfg.RolloutVariationKey,
		cfg.Salt, nAllowB, nBlockB, nPreB, nRuleB, cfg.Version, cfg.UpdatedBy, cfg.ID).Scan(&cfg.UpdatedAt)
	if err != nil {
		return nil, 0, err
	}

	var envVersion int64
	if err := tx.QueryRow(ctx, `UPDATE environments SET config_version = config_version + 1 WHERE id = $1 RETURNING config_version`, envID).Scan(&envVersion); err != nil {
		return nil, 0, err
	}

	changeType := in.ChangeType
	if changeType == "" {
		changeType = "manual_update"
	}
	actorType := in.ActorType
	if actorType == "" {
		actorType = "user"
	}

	curB, _ := json.Marshal(cfg)
	if _, err := tx.Exec(ctx, `
		INSERT INTO flag_versions (flag_id, environment_id, version, snapshot, change_type, reason, changed_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, f.ID, envID, cfg.Version, curB, changeType, in.Reason, in.Actor); err != nil {
		return nil, 0, err
	}

	action := "flag.updated"
	switch changeType {
	case "auto_rollback":
		action = "flag.auto_rollback"
	case "manual_rollback":
		action = "flag.manual_rollback"
	case "restore":
		action = "flag.restored"
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (project_id, environment_id, flag_id, flag_key, environment_key, actor, actor_type, action, reason, previous_value, current_value)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, projectID, envID, f.ID, f.Key, envKey, in.Actor, actorType, action, in.Reason, prevB, curB); err != nil {
		return nil, 0, err
	}

	if actorType == "user" {
		_, _ = tx.Exec(ctx, `UPDATE rollback_policies SET locked_until_ack = FALSE, consecutive_rollbacks = 0, updated_at = NOW() WHERE flag_id = $1 AND environment_id = $2`, f.ID, envID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, 0, err
	}

	pol, _ := s.GetRollbackPolicy(ctx, f.ID, envID)
	return &domain.FlagWithConfig{Flag: f, Config: cfg, RollbackPolicy: pol}, envVersion, nil
}

func (s *Store) DeleteFlag(ctx context.Context, projectID, flagKey, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var flagID string
	err = tx.QueryRow(ctx, `UPDATE flags SET archived = TRUE, updated_at = NOW() WHERE project_id = $1 AND key = $2 AND archived = FALSE RETURNING id`, projectID, flagKey).Scan(&flagID)
	if err != nil {
		return mapPGError(err)
	}
	_, _ = tx.Exec(ctx, `UPDATE environments SET config_version = config_version + 1 WHERE project_id = $1`, projectID)
	_, _ = tx.Exec(ctx, `INSERT INTO audit_logs (project_id, flag_id, flag_key, actor, actor_type, action, reason) VALUES ($1, $2, $3, $4, 'user', 'flag.archived', 'Flag archived')`, projectID, flagID, flagKey, actor)
	return tx.Commit(ctx)
}

func (s *Store) BuildEnvironmentSnapshot(ctx context.Context, envID string) (*domain.EnvironmentSnapshot, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	return s.buildEnvironmentSnapshotTx(ctx, tx, envID)
}

func (s *Store) buildEnvironmentSnapshotTx(ctx context.Context, tx pgx.Tx, envID string) (*domain.EnvironmentSnapshot, error) {
	var projKey, envKey string
	var projID string
	var version int64
	err := tx.QueryRow(ctx, `
		SELECT p.id, p.key, e.key, e.config_version
		FROM environments e JOIN projects p ON p.id = e.project_id
		WHERE e.id = $1
	`, envID).Scan(&projID, &projKey, &envKey, &version)
	if err != nil {
		return nil, mapPGError(err)
	}

	rows, err := tx.Query(ctx, selectFlagConfigJoin+` WHERE f.project_id = $1 AND f.archived = FALSE`, projID, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	flags := make(map[string]domain.FlagBundle)
	for rows.Next() {
		item, err := scanFlagWithConfig(rows)
		if err != nil {
			return nil, err
		}
		flags[item.Flag.Key] = domain.FlagBundle{Flag: item.Flag, Config: item.Config}
	}
	return &domain.EnvironmentSnapshot{
		ProjectKey:     projKey,
		EnvironmentKey: envKey,
		Version:        version,
		GeneratedAt:    time.Now().UTC(),
		Flags:          flags,
	}, rows.Err()
}

func (s *Store) ListFlagVersions(ctx context.Context, flagID, envID string, limit int) ([]domain.FlagVersion, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, flag_id, environment_id, version, snapshot, change_type, reason, changed_by, created_at
		FROM flag_versions WHERE flag_id = $1 AND environment_id = $2
		ORDER BY version DESC LIMIT $3
	`, flagID, envID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.FlagVersion
	for rows.Next() {
		var v domain.FlagVersion
		var snapB []byte
		if err := rows.Scan(&v.ID, &v.FlagID, &v.EnvironmentID, &v.Version, &snapB, &v.ChangeType, &v.Reason, &v.ChangedBy, &v.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(snapB, &v.Snapshot)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) RestoreFlagVersion(ctx context.Context, projectID, envID, flagKey string, targetVersion int64, actor, reason string) (*domain.FlagWithConfig, int64, error) {
	var snapB []byte
	err := s.pool.QueryRow(ctx, `
		SELECT fv.snapshot
		FROM flag_versions fv
		JOIN flags f ON f.id = fv.flag_id
		WHERE f.project_id = $1 AND f.key = $2 AND fv.environment_id = $3 AND fv.version = $4
	`, projectID, flagKey, envID, targetVersion).Scan(&snapB)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	var snap domain.FlagConfig
	if err := json.Unmarshal(snapB, &snap); err != nil {
		return nil, 0, err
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

func (s *Store) GetRollbackPolicy(ctx context.Context, flagID, envID string) (*domain.RollbackPolicy, error) {
	var p domain.RollbackPolicy
	var action string
	err := s.pool.QueryRow(ctx, `
		SELECT id, flag_id, environment_id, enabled, error_rate_threshold, latency_p95_threshold_ms,
		       window_seconds, min_samples, cooldown_seconds, action, reduce_to_percentage,
		       max_consecutive_rollbacks, consecutive_rollbacks, last_rollback_at, locked_until_ack, updated_at
		FROM rollback_policies WHERE flag_id = $1 AND environment_id = $2
	`, flagID, envID).Scan(
		&p.ID, &p.FlagID, &p.EnvironmentID, &p.Enabled, &p.ErrorRateThreshold, &p.LatencyP95ThresholdMs,
		&p.WindowSeconds, &p.MinSamples, &p.CooldownSeconds, &action, &p.ReduceToPercentage,
		&p.MaxConsecutiveRollbacks, &p.ConsecutiveRollbacks, &p.LastRollbackAt, &p.LockedUntilAck, &p.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	p.Action = domain.RollbackAction(action)
	return &p, nil
}

func (s *Store) UpsertRollbackPolicy(ctx context.Context, policy domain.RollbackPolicy, actor string) (*domain.RollbackPolicy, error) {
	var p domain.RollbackPolicy
	var action string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO rollback_policies (flag_id, environment_id, enabled, error_rate_threshold, latency_p95_threshold_ms,
		    window_seconds, min_samples, cooldown_seconds, action, reduce_to_percentage, max_consecutive_rollbacks,
		    consecutive_rollbacks, last_rollback_at, locked_until_ack, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NOW())
		ON CONFLICT (flag_id, environment_id) DO UPDATE SET
		    enabled = EXCLUDED.enabled,
		    error_rate_threshold = EXCLUDED.error_rate_threshold,
		    latency_p95_threshold_ms = EXCLUDED.latency_p95_threshold_ms,
		    window_seconds = EXCLUDED.window_seconds,
		    min_samples = EXCLUDED.min_samples,
		    cooldown_seconds = EXCLUDED.cooldown_seconds,
		    action = EXCLUDED.action,
		    reduce_to_percentage = EXCLUDED.reduce_to_percentage,
		    max_consecutive_rollbacks = EXCLUDED.max_consecutive_rollbacks,
		    consecutive_rollbacks = EXCLUDED.consecutive_rollbacks,
		    last_rollback_at = EXCLUDED.last_rollback_at,
		    locked_until_ack = EXCLUDED.locked_until_ack,
		    updated_at = NOW()
		RETURNING id, flag_id, environment_id, enabled, error_rate_threshold, latency_p95_threshold_ms,
		    window_seconds, min_samples, cooldown_seconds, action, reduce_to_percentage,
		    max_consecutive_rollbacks, consecutive_rollbacks, last_rollback_at, locked_until_ack, updated_at
	`, policy.FlagID, policy.EnvironmentID, policy.Enabled, policy.ErrorRateThreshold, policy.LatencyP95ThresholdMs,
		policy.WindowSeconds, policy.MinSamples, policy.CooldownSeconds, string(policy.Action), policy.ReduceToPercentage,
		policy.MaxConsecutiveRollbacks, policy.ConsecutiveRollbacks, policy.LastRollbackAt, policy.LockedUntilAck).
		Scan(&p.ID, &p.FlagID, &p.EnvironmentID, &p.Enabled, &p.ErrorRateThreshold, &p.LatencyP95ThresholdMs,
			&p.WindowSeconds, &p.MinSamples, &p.CooldownSeconds, &action, &p.ReduceToPercentage,
			&p.MaxConsecutiveRollbacks, &p.ConsecutiveRollbacks, &p.LastRollbackAt, &p.LockedUntilAck, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.Action = domain.RollbackAction(action)
	if actor != "" && !strings.HasPrefix(actor, "system:") {
		curB, _ := json.Marshal(p)
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO audit_logs (environment_id, flag_id, actor, actor_type, action, reason, current_value)
			VALUES ($1, $2, $3, 'user', 'policy.updated', 'Updated automated rollback policy', $4)
		`, policy.EnvironmentID, policy.FlagID, actor, curB)
	}
	return &p, nil
}

func (s *Store) ListAllRollbackPolicies(ctx context.Context) ([]domain.RollbackPolicy, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, flag_id, environment_id, enabled, error_rate_threshold, latency_p95_threshold_ms,
		       window_seconds, min_samples, cooldown_seconds, action, reduce_to_percentage,
		       max_consecutive_rollbacks, consecutive_rollbacks, last_rollback_at, locked_until_ack, updated_at
		FROM rollback_policies
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RollbackPolicy
	for rows.Next() {
		var p domain.RollbackPolicy
		var action string
		if err := rows.Scan(&p.ID, &p.FlagID, &p.EnvironmentID, &p.Enabled, &p.ErrorRateThreshold, &p.LatencyP95ThresholdMs,
			&p.WindowSeconds, &p.MinSamples, &p.CooldownSeconds, &action, &p.ReduceToPercentage,
			&p.MaxConsecutiveRollbacks, &p.ConsecutiveRollbacks, &p.LastRollbackAt, &p.LockedUntilAck, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Action = domain.RollbackAction(action)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) RecordRollbackEvent(ctx context.Context, event domain.RollbackEvent) (*domain.RollbackEvent, error) {
	prevB, _ := json.Marshal(event.PreviousConfig)
	newB, _ := json.Marshal(event.NewConfig)
	err := s.pool.QueryRow(ctx, `
		INSERT INTO rollback_events (project_id, environment_id, flag_id, flag_key, environment_key, trigger_type, action_taken, reason, error_rate, threshold, sample_size, p95_latency_ms, previous_config, new_config, triggered_by, acknowledged)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING id, created_at
	`, event.ProjectID, event.EnvironmentID, event.FlagID, event.FlagKey, event.EnvironmentKey, event.TriggerType, event.ActionTaken, event.Reason,
		event.ErrorRate, event.Threshold, event.SampleSize, event.P95LatencyMs, prevB, newB, event.TriggeredBy, event.Acknowledged).
		Scan(&event.ID, &event.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &event, nil
}

func (s *Store) ListRollbackEvents(ctx context.Context, projectID, envID string, limit int) ([]domain.RollbackEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `
		SELECT id, project_id, environment_id, flag_id, flag_key, environment_key, trigger_type, action_taken, reason,
		       error_rate, threshold, sample_size, p95_latency_ms, previous_config, new_config, triggered_by, acknowledged, created_at
		FROM rollback_events WHERE 1=1
	`
	var args []interface{}
	idx := 1
	if projectID != "" {
		query += fmt.Sprintf(" AND project_id = $%d", idx)
		args = append(args, projectID)
		idx++
	}
	if envID != "" {
		query += fmt.Sprintf(" AND environment_id = $%d", idx)
		args = append(args, envID)
		idx++
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", idx)
	args = append(args, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RollbackEvent
	for rows.Next() {
		var ev domain.RollbackEvent
		var prevB, newB []byte
		if err := rows.Scan(&ev.ID, &ev.ProjectID, &ev.EnvironmentID, &ev.FlagID, &ev.FlagKey, &ev.EnvironmentKey,
			&ev.TriggerType, &ev.ActionTaken, &ev.Reason, &ev.ErrorRate, &ev.Threshold, &ev.SampleSize, &ev.P95LatencyMs,
			&prevB, &newB, &ev.TriggeredBy, &ev.Acknowledged, &ev.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(prevB, &ev.PreviousConfig)
		_ = json.Unmarshal(newB, &ev.NewConfig)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) AcknowledgeRollback(ctx context.Context, eventID, actor string) error {
	var projID, envID, flagID, flagKey, envKey string
	err := s.pool.QueryRow(ctx, `
		UPDATE rollback_events SET acknowledged = TRUE WHERE id = $1
		RETURNING project_id, environment_id, flag_id, flag_key, environment_key
	`, eventID).Scan(&projID, &envID, &flagID, &flagKey, &envKey)
	if err != nil {
		return mapPGError(err)
	}
	_, _ = s.pool.Exec(ctx, `UPDATE rollback_policies SET locked_until_ack = FALSE, consecutive_rollbacks = 0, updated_at = NOW() WHERE flag_id = $1 AND environment_id = $2`, flagID, envID)
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO audit_logs (project_id, environment_id, flag_id, flag_key, environment_key, actor, actor_type, action, reason)
		VALUES ($1, $2, $3, $4, $5, $6, 'user', 'rollback.acknowledged', 'Acknowledged rollback event and unlocked policy')
	`, projID, envID, flagID, flagKey, envKey, actor)
	return nil
}

func nullableJSONB(raw json.RawMessage) interface{} {
	if len(raw) == 0 {
		return nil
	}
	return []byte(raw)
}

func (s *Store) AppendAuditLog(ctx context.Context, log domain.AuditLog) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO audit_logs (project_id, environment_id, flag_id, flag_key, environment_key, actor, actor_type, action, reason, previous_value, current_value)
		VALUES (NULLIF($1,'')::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid, $4, $5, $6, $7, $8, $9, $10, $11)
	`, log.ProjectID, log.EnvironmentID, log.FlagID, log.FlagKey, log.EnvironmentKey, log.Actor, log.ActorType, log.Action, log.Reason, nullableJSONB(log.PreviousValue), nullableJSONB(log.CurrentValue))
	return err
}

func (s *Store) ListAuditLogs(ctx context.Context, filter storage.AuditFilter) ([]domain.AuditLog, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	query := `
		SELECT id, COALESCE(project_id::text,''), COALESCE(environment_id::text,''), COALESCE(flag_id::text,''),
		       flag_key, environment_key, actor, actor_type, action, reason, previous_value, current_value, created_at
		FROM audit_logs WHERE 1=1
	`
	var args []interface{}
	idx := 1
	if filter.ProjectID != "" {
		query += fmt.Sprintf(" AND project_id = $%d", idx)
		args = append(args, filter.ProjectID)
		idx++
	}
	if filter.EnvironmentKey != "" {
		query += fmt.Sprintf(" AND environment_key = $%d", idx)
		args = append(args, filter.EnvironmentKey)
		idx++
	}
	if filter.FlagKey != "" {
		query += fmt.Sprintf(" AND flag_key = $%d", idx)
		args = append(args, filter.FlagKey)
		idx++
	}
	if filter.Action != "" {
		query += fmt.Sprintf(" AND action = $%d", idx)
		args = append(args, filter.Action)
		idx++
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", idx)
	args = append(args, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.AuditLog
	for rows.Next() {
		var l domain.AuditLog
		var prevB, curB []byte
		if err := rows.Scan(&l.ID, &l.ProjectID, &l.EnvironmentID, &l.FlagID, &l.FlagKey, &l.EnvironmentKey,
			&l.Actor, &l.ActorType, &l.Action, &l.Reason, &prevB, &curB, &l.CreatedAt); err != nil {
			return nil, err
		}
		if len(prevB) > 0 {
			l.PreviousValue = prevB
		}
		if len(curB) > 0 {
			l.CurrentValue = curB
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) SaveTelemetryBucket(ctx context.Context, envID, flagKey string, stats domain.FlagHealthStats) error {
	start := stats.LastUpdatedAt.Add(-time.Duration(stats.WindowSeconds) * time.Second)
	totalLat := stats.AvgLatencyMs * float64(stats.Evaluations)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO telemetry_buckets (environment_id, flag_key, window_start, window_end, evaluations, errors, total_latency_ms, p95_latency_ms)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, envID, flagKey, start, stats.LastUpdatedAt, stats.Evaluations, stats.Errors, totalLat, stats.P95LatencyMs)
	return err
}

func (s *Store) ListTelemetryBuckets(ctx context.Context, envID, flagKey string, limit int) ([]domain.FlagHealthStats, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `
		SELECT flag_key, environment_id, evaluations, errors, total_latency_ms, p95_latency_ms, window_start, window_end
		FROM telemetry_buckets WHERE environment_id = $1 AND flag_key = $2
		ORDER BY window_end DESC LIMIT $3
	`, envID, flagKey, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.FlagHealthStats
	for rows.Next() {
		var st domain.FlagHealthStats
		var totalLat float64
		var start, end time.Time
		if err := rows.Scan(&st.FlagKey, &st.EnvironmentID, &st.Evaluations, &st.Errors, &totalLat, &st.P95LatencyMs, &start, &end); err != nil {
			return nil, err
		}
		if st.Evaluations > 0 {
			st.ErrorRate = float64(st.Errors) / float64(st.Evaluations)
			st.AvgLatencyMs = totalLat / float64(st.Evaluations)
		}
		st.WindowSeconds = int(end.Sub(start).Seconds())
		st.LastUpdatedAt = end
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	var u domain.User
	err := s.pool.QueryRow(ctx, `SELECT id, email, name, role, password_hash, created_at FROM users WHERE email = $1`, email).
		Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.PasswordHash, &u.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &u, nil
}

func (s *Store) EnsureDefaultAdmin(ctx context.Context, email, name, passwordHash string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO users (email, name, role, password_hash)
		VALUES ($1, $2, 'admin', $3)
		ON CONFLICT (email) DO NOTHING
	`, email, name, passwordHash)
	return err
}
