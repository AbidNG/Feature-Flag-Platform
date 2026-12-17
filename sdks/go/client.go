package ffpsdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config configures the Go Feature Flag SDK client.
type Config struct {
	SDKKey                 string
	BaseURL                string
	EnableStreaming        *bool
	PollingInterval        time.Duration
	ReconnectDelay         time.Duration
	MaxReconnectDelay      time.Duration
	TelemetryFlushInterval time.Duration
	RequestTimeout         time.Duration
	OnUpdate               func(ConfigUpdateEvent)
	OnError                func(error)
}

type telemetryAgg struct {
	flagKey      string
	variationKey string
	count        int64
	errors       int64
	latencySum   float64
	maxLatencyMs float64
}

// Client evaluates feature flags locally from a live-synced snapshot with resilient caching and telemetry.
type Client struct {
	cfg        Config
	httpClient *http.Client
	streamHTTP *http.Client

	mu       sync.RWMutex
	snapshot *EnvironmentSnapshot
	etag     string

	telemetryMu sync.Mutex
	telemetry   map[string]*telemetryAgg

	streamConnected atomic.Bool
	serverHealthy   atomic.Bool

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewClient creates and initializes a Client, loading the initial snapshot and starting background sync.
func NewClient(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.SDKKey == "" {
		return nil, fmt.Errorf("sdkKey is required")
	}
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("baseUrl is required")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.PollingInterval == 0 {
		cfg.PollingInterval = 30 * time.Second
	}
	if cfg.ReconnectDelay == 0 {
		cfg.ReconnectDelay = 1 * time.Second
	}
	if cfg.MaxReconnectDelay == 0 {
		cfg.MaxReconnectDelay = 30 * time.Second
	}
	if cfg.TelemetryFlushInterval == 0 {
		cfg.TelemetryFlushInterval = 5 * time.Second
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 5 * time.Second
	}

	streaming := true
	if cfg.EnableStreaming != nil {
		streaming = *cfg.EnableStreaming
	}

	runCtx, cancel := context.WithCancel(ctx)
	c := &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: cfg.RequestTimeout},
		streamHTTP: &http.Client{},
		telemetry:  make(map[string]*telemetryAgg),
		cancel:     cancel,
	}

	// Best-effort initial snapshot fetch (falls back cleanly if offline)
	if err := c.fetchSnapshot(runCtx); err != nil {
		c.serverHealthy.Store(false)
		if cfg.OnError != nil {
			cfg.OnError(err)
		}
	}

	if streaming {
		c.wg.Add(1)
		go c.streamLoop(runCtx)
	}
	if cfg.PollingInterval > 0 {
		c.wg.Add(1)
		go c.pollLoop(runCtx)
	}
	if cfg.TelemetryFlushInterval > 0 {
		c.wg.Add(1)
		go c.telemetryLoop(runCtx)
	}
	return c, nil
}

// EvaluateBool evaluates a boolean flag with fallback defaultValue.
func (c *Client) EvaluateBool(flagKey string, ctx EvalContext, defaultValue bool) bool {
	res := c.EvaluateWithReason(flagKey, ctx, defaultValue)
	var out bool
	if len(res.Value) > 0 && json.Unmarshal(res.Value, &out) == nil {
		return out
	}
	return defaultValue
}

// EvaluateString evaluates a string flag with fallback defaultValue.
func (c *Client) EvaluateString(flagKey string, ctx EvalContext, defaultValue string) string {
	res := c.EvaluateWithReason(flagKey, ctx, defaultValue)
	var out string
	if len(res.Value) > 0 && json.Unmarshal(res.Value, &out) == nil {
		return out
	}
	return defaultValue
}

// EvaluateNumber evaluates a numeric flag with fallback defaultValue.
func (c *Client) EvaluateNumber(flagKey string, ctx EvalContext, defaultValue float64) float64 {
	res := c.EvaluateWithReason(flagKey, ctx, defaultValue)
	var out float64
	if len(res.Value) > 0 && json.Unmarshal(res.Value, &out) == nil {
		return out
	}
	return defaultValue
}

// EvaluateJSON evaluates a JSON flag into target, returning false and leaving target unchanged on fallback.
func (c *Client) EvaluateJSON(flagKey string, ctx EvalContext, target interface{}) EvalResult {
	res := c.EvaluateWithReason(flagKey, ctx, nil)
	if len(res.Value) > 0 {
		if err := json.Unmarshal(res.Value, target); err != nil {
			res.Reason = ReasonTypeMismatch
		}
	}
	return res
}

// EvaluateWithReason evaluates any flag and returns full variation + reason debugging details.
func (c *Client) EvaluateWithReason(flagKey string, evalCtx EvalContext, defaultValue interface{}) EvalResult {
	start := time.Now()
	c.mu.RLock()
	snap := c.snapshot
	c.mu.RUnlock()

	res := evaluateSnapshot(snap, flagKey, evalCtx)
	if snap == nil {
		if defaultValue != nil {
			raw, _ := json.Marshal(defaultValue)
			res.Value = raw
		}
		res.Reason = ReasonFallbackDefault
	} else if !c.serverHealthy.Load() && res.Reason != ReasonFlagNotFound {
		res.Reason = ReasonFallbackCached
	} else if res.Reason == ReasonFlagNotFound && defaultValue != nil {
		raw, _ := json.Marshal(defaultValue)
		res.Value = raw
	}

	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	c.recordInternal(flagKey, res.VariationKey, 1, 0, elapsedMs)
	return res
}

// RecordOutcome records request success/error and latency for automated rollback monitoring.
func (c *Client) RecordOutcome(flagKey string, success bool, latencyMs float64) {
	var errs int64
	if !success {
		errs = 1
	}
	c.recordInternal(flagKey, "", 1, errs, latencyMs)
}

// RecordError records an error outcome for a flag.
func (c *Client) RecordError(flagKey string, latencyMs float64) {
	c.recordInternal(flagKey, "", 1, 1, latencyMs)
}

// CachedVersion returns the currently cached environment snapshot version.
func (c *Client) CachedVersion() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.snapshot == nil {
		return 0
	}
	return c.snapshot.Version
}

// IsStreamConnected reports whether the SSE stream is actively connected.
func (c *Client) IsStreamConnected() bool {
	return c.streamConnected.Load()
}

// FlushTelemetry immediately sends buffered telemetry metrics to the platform.
func (c *Client) FlushTelemetry(ctx context.Context) error {
	c.telemetryMu.Lock()
	if len(c.telemetry) == 0 {
		c.telemetryMu.Unlock()
		return nil
	}
	metricsList := make([]TelemetryMetric, 0, len(c.telemetry))
	for _, agg := range c.telemetry {
		avg := 0.0
		if agg.count > 0 {
			avg = agg.latencySum / float64(agg.count)
		}
		metricsList = append(metricsList, TelemetryMetric{
			FlagKey:      agg.flagKey,
			VariationKey: agg.variationKey,
			Count:        agg.count,
			Errors:       agg.errors,
			LatencyMs:    avg,
			MaxLatencyMs: agg.maxLatencyMs,
		})
	}
	c.telemetry = make(map[string]*telemetryAgg)
	c.telemetryMu.Unlock()

	body, _ := json.Marshal(map[string]interface{}{"metrics": metricsList})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/api/v1/sdk/telemetry", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-SDK-Key", c.cfg.SDKKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.serverHealthy.Store(false)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		c.serverHealthy.Store(false)
		return fmt.Errorf("telemetry failed: status %d", resp.StatusCode)
	}
	c.serverHealthy.Store(true)
	return nil
}

// Refresh manually fetches the latest snapshot from the server.
func (c *Client) Refresh(ctx context.Context) error {
	return c.fetchSnapshot(ctx)
}

// Close stops background loops and flushes remaining telemetry.
func (c *Client) Close() error {
	c.cancel()
	c.wg.Wait()
	flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.FlushTelemetry(flushCtx)
	return nil
}

func (c *Client) recordInternal(flagKey, variationKey string, count, errors int64, latencyMs float64) {
	k := flagKey + ":" + variationKey
	c.telemetryMu.Lock()
	defer c.telemetryMu.Unlock()
	agg, ok := c.telemetry[k]
	if !ok {
		agg = &telemetryAgg{flagKey: flagKey, variationKey: variationKey}
		c.telemetry[k] = agg
	}
	agg.count += count
	agg.errors += errors
	agg.latencySum += latencyMs * float64(count)
	if latencyMs > agg.maxLatencyMs {
		agg.maxLatencyMs = latencyMs
	}
}

func (c *Client) applySnapshot(incoming *EnvironmentSnapshot) {
	if incoming == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snapshot == nil || incoming.Version > c.snapshot.Version {
		c.snapshot = incoming
	}
}

func (c *Client) applyUpdateEvent(ev ConfigUpdateEvent) {
	c.mu.Lock()
	if ev.Type != "snapshot_refresh" && c.snapshot != nil && ev.Version <= c.snapshot.Version {
		c.mu.Unlock()
		return
	}
	needFullFetch := false
	if ev.Type == "snapshot_refresh" || c.snapshot == nil {
		needFullFetch = true
	} else if ev.Type == "flag_deleted" && ev.FlagKey != "" {
		nextFlags := make(map[string]FlagBundle, len(c.snapshot.Flags))
		for k, v := range c.snapshot.Flags {
			if k != ev.FlagKey {
				nextFlags[k] = v
			}
		}
		cp := *c.snapshot
		cp.Version = ev.Version
		cp.Flags = nextFlags
		c.snapshot = &cp
	} else if ev.Bundle != nil && ev.FlagKey != "" {
		nextFlags := make(map[string]FlagBundle, len(c.snapshot.Flags)+1)
		for k, v := range c.snapshot.Flags {
			nextFlags[k] = v
		}
		nextFlags[ev.FlagKey] = *ev.Bundle
		cp := *c.snapshot
		cp.Version = ev.Version
		cp.Flags = nextFlags
		c.snapshot = &cp
	} else {
		needFullFetch = true
	}
	c.mu.Unlock()

	if needFullFetch {
		ctx, cancel := context.WithTimeout(context.Background(), c.cfg.RequestTimeout)
		_ = c.fetchSnapshot(ctx)
		cancel()
	}
	if c.cfg.OnUpdate != nil {
		c.cfg.OnUpdate(ev)
	}
}

func (c *Client) fetchSnapshot(ctx context.Context) error {
	c.mu.RLock()
	etag := c.etag
	var sinceVer int64
	if c.snapshot != nil {
		sinceVer = c.snapshot.Version
	}
	c.mu.RUnlock()

	url := c.cfg.BaseURL + "/api/v1/sdk/snapshot"
	if sinceVer > 0 {
		url = fmt.Sprintf("%s?sinceVersion=%d", url, sinceVer)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-SDK-Key", c.cfg.SDKKey)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.serverHealthy.Store(false)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		c.serverHealthy.Store(true)
		return nil
	}
	if resp.StatusCode >= 300 {
		c.serverHealthy.Store(false)
		return fmt.Errorf("snapshot fetch failed: status %d", resp.StatusCode)
	}

	var snap EnvironmentSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return err
	}
	if newEtag := resp.Header.Get("ETag"); newEtag != "" {
		c.mu.Lock()
		c.etag = newEtag
		c.mu.Unlock()
	}
	c.applySnapshot(&snap)
	c.serverHealthy.Store(true)
	return nil
}

func (c *Client) pollLoop(ctx context.Context) {
	defer c.wg.Done()
	ticker := time.NewTicker(c.cfg.PollingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !c.streamConnected.Load() {
				_ = c.fetchSnapshot(ctx)
			}
		}
	}
}

func (c *Client) telemetryLoop(ctx context.Context) {
	defer c.wg.Done()
	ticker := time.NewTicker(c.cfg.TelemetryFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = c.FlushTelemetry(ctx)
		}
	}
}

func (c *Client) streamLoop(ctx context.Context) {
	defer c.wg.Done()
	backoff := c.cfg.ReconnectDelay
	for {
		if ctx.Err() != nil {
			return
		}
		err := c.connectStream(ctx)
		c.streamConnected.Store(false)
		if ctx.Err() != nil {
			return
		}
		c.serverHealthy.Store(false)
		if err != nil && c.cfg.OnError != nil {
			c.cfg.OnError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			backoff *= 2
			if backoff > c.cfg.MaxReconnectDelay {
				backoff = c.cfg.MaxReconnectDelay
			}
		}
	}
}

func (c *Client) connectStream(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+"/api/v1/sdk/stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-SDK-Key", c.cfg.SDKKey)

	resp, err := c.streamHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("SSE stream status %d", resp.StatusCode)
	}

	c.streamConnected.Store(true)
	c.serverHealthy.Store(true)

	reader := bufio.NewReader(resp.Body)
	eventName := "message"
	var dataBuf []string

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(dataBuf) > 0 {
				payload := strings.Join(dataBuf, "\n")
				c.handleSSE(eventName, payload)
			}
			eventName = "message"
			dataBuf = nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[6:])
		} else if strings.HasPrefix(line, "data:") {
			dataBuf = append(dataBuf, strings.TrimSpace(line[5:]))
		}
	}
}

func (c *Client) handleSSE(eventName, payload string) {
	switch eventName {
	case "snapshot":
		var snap EnvironmentSnapshot
		if err := json.Unmarshal([]byte(payload), &snap); err == nil {
			c.applySnapshot(&snap)
		}
	case "config_update":
		var ev ConfigUpdateEvent
		if err := json.Unmarshal([]byte(payload), &ev); err == nil {
			c.applyUpdateEvent(ev)
		}
	}
}
