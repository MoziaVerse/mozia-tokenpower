package obs

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
)

// TokenFingerprint matches TokenPower's model.AccessTokenFingerprint (64-char
// lowercase SHA-256 hex) so MCP callers can filter audit logs directly.
func TokenFingerprint(token string) string {
	token = strings.TrimRight(token, " ")
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", sum)
}

// ShortTokenRef returns a non-secret 12-char prefix for log correlation.
func ShortTokenRef(token string) string {
	fp := TokenFingerprint(token)
	if len(fp) <= 12 {
		return fp
	}
	return fp[:12]
}

func NewLogger(level string, out io.Writer) *slog.Logger {
	if out == nil {
		out = os.Stderr
	}
	var lv slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: lv}))
}

type Metrics struct {
	Registry         *prometheus.Registry
	ToolCalls        *prometheus.CounterVec
	ToolDuration     *prometheus.HistogramVec
	UpstreamRequests *prometheus.CounterVec
	UpstreamErrors   *prometheus.CounterVec
	CacheEvents      *prometheus.CounterVec
}

func NewMetrics() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		ToolCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "tokenpower_mcp_tool_calls_total",
			Help: "Total MCP tool invocations partitioned by tool and status.",
		}, []string{"tool", "status"}),
		ToolDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "tokenpower_mcp_tool_duration_seconds",
			Help:    "MCP tool invocation latency in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"tool"}),
		UpstreamRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "tokenpower_mcp_upstream_requests_total",
			Help: "Total upstream TokenPower API requests partitioned by route and status class.",
		}, []string{"method", "path", "status"}),
		UpstreamErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "tokenpower_mcp_upstream_errors_total",
			Help: "Total upstream TokenPower API errors partitioned by kind.",
		}, []string{"kind"}),
		CacheEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "tokenpower_mcp_cache_events_total",
			Help: "Read-through cache events partitioned by result (hit, miss, invalidate).",
		}, []string{"event"}),
	}
	reg.MustRegister(m.ToolCalls, m.ToolDuration, m.UpstreamRequests, m.UpstreamErrors, m.CacheEvents)
	return m
}
