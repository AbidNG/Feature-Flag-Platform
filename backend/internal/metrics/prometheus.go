package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	FlagEvaluationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ffp_flag_evaluations_total",
		Help: "Total number of feature flag evaluations",
	}, []string{"project", "environment", "flag_key", "variation_key", "reason"})

	FlagEvaluationDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "ffp_flag_evaluation_duration_seconds",
		Help:    "Latency distribution of feature flag evaluations",
		Buckets: []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1},
	}, []string{"environment"})

	SDKErrorsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ffp_sdk_errors_total",
		Help: "Total application errors reported against feature flags",
	}, []string{"environment", "flag_key"})

	RollbacksTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ffp_rollbacks_total",
		Help: "Total automated and manual rollbacks triggered",
	}, []string{"environment", "flag_key", "trigger_type", "action"})

	ActiveSSEClients = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "ffp_active_sse_clients",
		Help: "Number of active SSE client connections",
	})
)
