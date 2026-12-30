package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func TestBearerTokenHandler(t *testing.T) {
	Init()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := bearerTokenHandler("secret", next)

	tests := []struct {
		name   string
		header string
		status int
	}{
		{name: "missing", status: http.StatusUnauthorized},
		{name: "wrong token", header: "Bearer wrong", status: http.StatusUnauthorized},
		{name: "valid token", header: "Bearer secret", status: http.StatusNoContent},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			if test.header != "" {
				req.Header.Set("Authorization", test.header)
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			require.Equal(t, test.status, res.Code)
		})
	}
}

func TestReadinessHandler(t *testing.T) {
	Init()
	SetReady(false)
	res := httptest.NewRecorder()
	readinessHandler(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusServiceUnavailable, res.Code)

	SetReady(true)
	res = httptest.NewRecorder()
	readinessHandler(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	require.Equal(t, http.StatusOK, res.Code)
	SetReady(false)
}

func TestStartRequiresTokenWhenBound(t *testing.T) {
	t.Setenv("TOKENPOWER_METRICS_BIND", "127.0.0.1:0")
	t.Setenv("TOKENPOWER_METRICS_TOKEN", "")
	require.Error(t, Start())
}

func TestObserveRelayResult(t *testing.T) {
	Init()
	labels := []string{"metrics-test-model", "metrics-test-group", "success", "none", "true"}
	before := counterValue(t, relayRequests.WithLabelValues(labels...))
	ObserveRelayResult(RelayObservation{
		Model:        labels[0],
		Group:        labels[1],
		Outcome:      labels[2],
		ErrorClass:   labels[3],
		Stream:       true,
		StreamStatus: "completed",
		RetryCount:   1,
		Latency:      2 * time.Second,
		TTFT:         500 * time.Millisecond,
		InputTokens:  10,
		OutputTokens: 20,
		Generation:   1 * time.Second,
	})
	after := counterValue(t, relayRequests.WithLabelValues(labels...))
	require.Equal(t, before+1, after)
	require.Greater(t, counterValue(t, relayStreamOutcomes.WithLabelValues(labels[0], "completed")), float64(0))
	require.Greater(t, counterValue(t, relayTokens.WithLabelValues(labels[0], "input")), float64(0))
}

func TestObserveChannelAttempt(t *testing.T) {
	Init()
	counter := channelAttempts.WithLabelValues("channel-test-model", "default", "42", "failure", "true")
	before := counterValue(t, counter)
	ObserveChannelAttempt("channel-test-model", "default", "42", "failure", true)
	require.Equal(t, before+1, counterValue(t, counter))
}

func TestObserveBillingError(t *testing.T) {
	Init()
	counter := billingErrors.WithLabelValues("settle", "db_or_internal_error")
	before := counterValue(t, counter)
	ObserveBillingError("settle", "db_or_internal_error")
	require.Equal(t, before+1, counterValue(t, counter))
}

func TestMetricLabelTruncatesUTF8Safely(t *testing.T) {
	label := metricLabel(strings.Repeat("中", 200), "unknown")
	require.Equal(t, 128, len([]rune(label)))
	require.True(t, utf8.ValidString(label))
}

func counterValue(t *testing.T, counter interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	metric := &dto.Metric{}
	require.NoError(t, counter.Write(metric))
	return metric.GetCounter().GetValue()
}
