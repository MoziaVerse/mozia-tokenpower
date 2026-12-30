package metrics

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
)

var registerOnce sync.Once
var readyState atomic.Bool

var (
	relayRequests = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "tokenpower_relay_requests_total",
			Help: "Total number of TokenPower relay requests classified at the request boundary.",
		},
		[]string{"model", "group", "outcome", "error_class", "stream"},
	)
	relayLatency = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "tokenpower_relay_latency_seconds",
			Help:    "End-to-end latency of TokenPower relay requests.",
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
		},
		[]string{"model", "stream"},
	)
	relayTTFT = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "tokenpower_relay_ttft_seconds",
			Help:    "Time from request start until the first streamed response token.",
			Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 15, 30, 60, 120},
		},
		[]string{"model"},
	)
	relayTPS = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "tokenpower_relay_tps",
			Help:    "Tokens generated per second for completed relay responses.",
			Buckets: []float64{0.1, 1, 2, 5, 10, 20, 50, 100, 200},
		},
		[]string{"model"},
	)
	relayRetries = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "tokenpower_relay_retries_total",
			Help: "Total number of relay retries observed at the request boundary.",
		},
		[]string{"model", "group"},
	)
	channelAttempts = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "tokenpower_relay_channel_attempts_total",
			Help: "Channel attempts made while serving TokenPower relay requests.",
		},
		[]string{"model", "group", "channel_id", "result", "is_retry"},
	)
	relayTokens = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "tokenpower_relay_tokens_total",
			Help: "Total input and output tokens observed or estimated at the TokenPower relay boundary.",
		},
		[]string{"model", "direction"},
	)
	relayStreamOutcomes = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "tokenpower_relay_stream_outcomes_total",
			Help: "Terminal outcomes of TokenPower streaming responses.",
		},
		[]string{"model", "status"},
	)
	billingErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "tokenpower_billing_errors_total",
			Help: "Billing errors explicitly reported by TokenPower billing paths.",
		},
		[]string{"stage", "reason"},
	)
	instanceReady = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "tokenpower_instance_ready",
			Help: "Whether this TokenPower instance is ready to serve traffic.",
		},
	)
	buildInfo = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "tokenpower_build_info",
			Help: "Build information for the running TokenPower instance.",
		},
		[]string{"version"},
	)
)

// RelayObservation contains privacy-safe values collected at the final request boundary.
// It intentionally has no user, token, email, or raw error fields.
type RelayObservation struct {
	Model        string
	Group        string
	Outcome      string
	ErrorClass   string
	Stream       bool
	StreamStatus string
	RetryCount   int
	Latency      time.Duration
	TTFT         time.Duration
	InputTokens  int64
	OutputTokens int64
	Generation   time.Duration
}

func Init() {
	registerOnce.Do(func() {
		prometheus.MustRegister(
			relayRequests, relayLatency, relayTTFT, relayTPS, relayRetries, relayTokens,
			channelAttempts, relayStreamOutcomes, billingErrors, instanceReady, buildInfo,
		)
	})
}

func ObserveRelayResult(observation RelayObservation) {
	Init()
	model := metricLabel(observation.Model, "unknown")
	group := metricLabel(observation.Group, "default")
	outcome := metricLabel(observation.Outcome, "unknown")
	errorClass := metricLabel(observation.ErrorClass, "unknown")
	stream := "false"
	if observation.Stream {
		stream = "true"
	}

	relayRequests.WithLabelValues(model, group, outcome, errorClass, stream).Inc()
	if observation.Latency > 0 {
		relayLatency.WithLabelValues(model, stream).Observe(observation.Latency.Seconds())
	}
	if observation.TTFT > 0 {
		relayTTFT.WithLabelValues(model).Observe(observation.TTFT.Seconds())
	}
	if observation.OutputTokens > 0 {
		relayTokens.WithLabelValues(model, "output").Add(float64(observation.OutputTokens))
	}
	if observation.InputTokens > 0 {
		relayTokens.WithLabelValues(model, "input").Add(float64(observation.InputTokens))
	}
	if observation.OutputTokens > 0 && observation.Generation > 0 {
		relayTPS.WithLabelValues(model).Observe(float64(observation.OutputTokens) / observation.Generation.Seconds())
	}
	if observation.RetryCount > 0 {
		relayRetries.WithLabelValues(model, group).Add(float64(observation.RetryCount))
	}
	if observation.Stream && observation.StreamStatus != "" {
		relayStreamOutcomes.WithLabelValues(model, metricLabel(observation.StreamStatus, "unknown")).Inc()
	}
}

func ObserveBillingError(stage, reason string) {
	Init()
	billingErrors.WithLabelValues(metricLabel(stage, "unknown"), metricLabel(reason, "unknown")).Inc()
}

func ObserveChannelAttempt(model, group, channelID, result string, isRetry bool) {
	Init()
	retry := "false"
	if isRetry {
		retry = "true"
	}
	channelAttempts.WithLabelValues(
		metricLabel(model, "unknown"),
		metricLabel(group, "default"),
		metricLabel(channelID, "unknown"),
		metricLabel(result, "unknown"),
		retry,
	).Inc()
}

func SetReady(ready bool) {
	Init()
	readyState.Store(ready)
	if ready {
		instanceReady.Set(1)
		return
	}
	instanceReady.Set(0)
}

func SetBuildInfo(version string) {
	Init()
	buildInfo.Reset()
	buildInfo.WithLabelValues(metricLabel(version, "unknown")).Set(1)
}

func metricLabel(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "")
	}
	runes := []rune(value)
	if len(runes) > 128 {
		return string(runes[:128])
	}
	return value
}
