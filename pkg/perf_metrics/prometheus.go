package perfmetrics

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func recordPrometheusRelayResult(ctx context.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError, outcome Outcome, now time.Time) {
	if info == nil {
		return
	}

	inputTokens := info.PerformanceInputTokens
	if inputTokens <= 0 {
		inputTokens = int64(info.GetEstimatePromptTokens())
	}
	observation := metrics.RelayObservation{
		Model:        info.OriginModelName,
		Group:        info.UsingGroup,
		Outcome:      string(outcome),
		ErrorClass:   relayMetricErrorClass(ctx, info, apiErr, outcome),
		Stream:       info.IsStream,
		StreamStatus: relayMetricStreamStatus(info),
		RetryCount:   max(info.RetryIndex, 0),
		Latency:      now.Sub(info.StartTime),
		InputTokens:  inputTokens,
		OutputTokens: info.PerformanceOutputTokens,
	}
	if info.IsStream && info.HasSendResponse() {
		observation.TTFT = info.FirstResponseTime.Sub(info.StartTime)
	}
	if info.IsStream && info.HasSendResponse() {
		observation.Generation = now.Sub(info.FirstResponseTime)
	} else {
		observation.Generation = observation.Latency
	}
	metrics.ObserveRelayResult(observation)
}

func relayMetricErrorClass(ctx context.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError, outcome Outcome) string {
	if outcome == OutcomeSuccess {
		return "none"
	}
	if ctx != nil && ctx.Err() == context.Canceled {
		return "client_cancelled"
	}
	if apiErr == nil && info != nil && info.StreamStatus != nil {
		if info.StreamStatus.EndError != nil {
			if errors.Is(info.StreamStatus.EndError, context.DeadlineExceeded) {
				return "timeout"
			}
			return "stream_error"
		}
	}
	if apiErr == nil {
		if outcome == OutcomeIgnored {
			return "ignored"
		}
		return "network_error"
	}

	root := rootAPIError(apiErr)
	status := root.StatusCode
	local := root.GetErrorType() == types.ErrorTypeNewAPIError
	switch {
	case status == 429:
		if local {
			return "gateway_429"
		}
		return "upstream_429"
	case status >= 500:
		if local {
			return "gateway_5xx"
		}
		return "upstream_5xx"
	case status >= 400:
		if local {
			return "client_4xx"
		}
		return "upstream_4xx"
	default:
		code := strings.ToLower(string(root.GetErrorCode()))
		if strings.Contains(code, "timeout") {
			return "timeout"
		}
		return "network_error"
	}
}

func relayMetricStreamStatus(info *relaycommon.RelayInfo) string {
	if info == nil || !info.IsStream || info.StreamStatus == nil {
		return ""
	}
	snapshot := info.StreamStatus.OutcomeSnapshot()
	switch {
	case snapshot.EndReason == relaycommon.StreamEndReasonClientGone:
		return "client_gone"
	case snapshot.Response == relaycommon.ResponseOutcomeCompleted && !snapshot.HasErrors:
		return "completed"
	case snapshot.Response == relaycommon.ResponseOutcomeIncomplete:
		return "incomplete"
	case snapshot.Response == relaycommon.ResponseOutcomeCancelled:
		return "cancelled"
	case snapshot.Response == relaycommon.ResponseOutcomeFailed || snapshot.HasErrors:
		return "interrupted"
	case snapshot.EndReason == relaycommon.StreamEndReasonEOF || snapshot.EndReason == relaycommon.StreamEndReasonDone:
		return "completed"
	default:
		return "unknown"
	}
}
