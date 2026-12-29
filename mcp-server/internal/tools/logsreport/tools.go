package logsreport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/shape"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

const (
	defaultLogWindowSeconds = 24 * 3600
	maxLogWindowSeconds     = 7 * 24 * 3600
	maxAnalyticsWindowSecs  = 31 * 24 * 3600
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		logsSearchTool(),
		logsStatTool(),
		logsAggregateSummaryTool(),
		usageAnalyticsReportTool(),
		auditSearchTool(),
	}
}

type rawLogItem struct {
	ID                int    `json:"id"`
	UserID            int    `json:"user_id"`
	CreatedAt         int64  `json:"created_at"`
	Type              int    `json:"type"`
	Content           string `json:"content"`
	Username          string `json:"username"`
	TokenName         string `json:"token_name"`
	ModelName         string `json:"model_name"`
	Quota             int64  `json:"quota"`
	PromptTokens      int64  `json:"prompt_tokens"`
	CompletionTokens  int64  `json:"completion_tokens"`
	UseTime           int    `json:"use_time"`
	IsStream          bool   `json:"is_stream"`
	Channel           int    `json:"channel"`
	ChannelName       string `json:"channel_name"`
	Group             string `json:"group"`
	RequestID         string `json:"request_id"`
	UpstreamRequestID string `json:"upstream_request_id"`
}

type rawPagedLogs struct {
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Total    int          `json:"total"`
	Items    []rawLogItem `json:"items"`
}

type logsSearchIn struct {
	Type              int    `json:"type,omitempty" jsonschema:"Log type filter: 0 all, 1 topup, 2 consume, 3 manage, 4 system, 5 error."`
	StartTimestamp    int64  `json:"start_timestamp,omitempty" jsonschema:"Unix seconds inclusive lower bound. Defaults to 24h before end_timestamp when no request_id is specified."`
	EndTimestamp      int64  `json:"end_timestamp,omitempty" jsonschema:"Unix seconds inclusive upper bound. Defaults to now."`
	ModelName         string `json:"model_name,omitempty" jsonschema:"Exact or keyword model name filter."`
	Username          string `json:"username,omitempty" jsonschema:"Username filter."`
	TokenName         string `json:"token_name,omitempty" jsonschema:"API key token name filter."`
	Channel           int    `json:"channel,omitempty" jsonschema:"Numeric channel ID filter."`
	Group             string `json:"group,omitempty" jsonschema:"Group name filter."`
	RequestID         string `json:"request_id,omitempty" jsonschema:"Gateway request ID filter."`
	UpstreamRequestID string `json:"upstream_request_id,omitempty" jsonschema:"Upstream provider request ID filter."`
	Page              int    `json:"page,omitempty" jsonschema:"1-based page number (default 1)."`
	PageSize          int    `json:"page_size,omitempty" jsonschema:"Items per page (default 20, max 100)."`
}

type logEntryOut struct {
	ID                int     `json:"id"`
	CreatedAt         int64   `json:"created_at"`
	CreatedAtStr      string  `json:"created_at_str"`
	Type              int     `json:"type"`
	Username          string  `json:"username,omitempty"`
	TokenName         string  `json:"token_name,omitempty"`
	ModelName         string  `json:"model_name,omitempty"`
	Channel           int     `json:"channel,omitempty"`
	ChannelName       string  `json:"channel_name,omitempty"`
	Group             string  `json:"group,omitempty"`
	Quota             int64   `json:"quota"`
	QuotaUSD          float64 `json:"quota_usd"`
	PromptTokens      int64   `json:"prompt_tokens,omitempty"`
	CompletionTokens  int64   `json:"completion_tokens,omitempty"`
	UseTimeSeconds    int     `json:"use_time_seconds,omitempty"`
	IsStream          bool    `json:"is_stream,omitempty"`
	RequestID         string  `json:"request_id,omitempty"`
	UpstreamRequestID string  `json:"upstream_request_id,omitempty"`
	UntrustedContent  string  `json:"untrusted_content,omitempty"`
}

type logsSearchOut struct {
	Page           int           `json:"page"`
	PageSize       int           `json:"page_size"`
	Total          int           `json:"total"`
	HasMore        bool          `json:"has_more"`
	StartTimestamp int64         `json:"start_timestamp"`
	EndTimestamp   int64         `json:"end_timestamp"`
	Items          []logEntryOut `json:"items"`
}

func resolveLogWindow(start, end int64, allowUnbounded bool) (int64, int64, error) {
	now := time.Now().Unix()
	if end <= 0 {
		end = now
	}
	if start <= 0 {
		if allowUnbounded {
			return 0, end, nil
		}
		start = end - defaultLogWindowSeconds
	}
	if end < start {
		return 0, 0, errors.New("end_timestamp must be >= start_timestamp")
	}
	if !allowUnbounded && end-start > maxLogWindowSeconds {
		return 0, 0, fmt.Errorf("time window exceeds max 7 days (%d seconds); narrow start_timestamp/end_timestamp", maxLogWindowSeconds)
	}
	return start, end, nil
}

func buildLogQuery(in logsSearchIn, start, end int64, page, pageSize int) url.Values {
	q := url.Values{}
	q.Set("p", strconv.Itoa(page))
	q.Set("page_size", strconv.Itoa(pageSize))
	if in.Type > 0 {
		q.Set("type", strconv.Itoa(in.Type))
	}
	if start > 0 {
		q.Set("start_timestamp", strconv.FormatInt(start, 10))
	}
	if end > 0 {
		q.Set("end_timestamp", strconv.FormatInt(end, 10))
	}
	if in.ModelName != "" {
		q.Set("model_name", in.ModelName)
	}
	if in.Username != "" {
		q.Set("username", in.Username)
	}
	if in.TokenName != "" {
		q.Set("token_name", in.TokenName)
	}
	if in.Channel > 0 {
		q.Set("channel", strconv.Itoa(in.Channel))
	}
	if in.Group != "" {
		q.Set("group", in.Group)
	}
	if in.RequestID != "" {
		q.Set("request_id", in.RequestID)
	}
	if in.UpstreamRequestID != "" {
		q.Set("upstream_request_id", in.UpstreamRequestID)
	}
	return q
}

func logsSearchTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "logs_search",
		Toolset:     "logs_report",
		Level:       config.LevelRead,
		Title:       "Search gateway logs",
		Description: "Search TokenPower request/error/consume logs using GET /api/log/ with bounded time windows (default 24h, max 7d) and readable USD quota conversion. Untrusted text is returned in untrusted_content.",
		Routes:      []newapi.Route{newapi.RouteLogsList},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in logsSearchIn) (logsSearchOut, error) {
		allowUnbounded := in.RequestID != "" || in.UpstreamRequestID != ""
		start, end, err := resolveLogWindow(in.StartTimestamp, in.EndTimestamp, allowUnbounded)
		if err != nil {
			return logsSearchOut{}, err
		}
		page, pageSize := shape.ClampPage(in.Page, in.PageSize)
		q := buildLogQuery(in, start, end, page, pageSize)

		var raw rawPagedLogs
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteLogsList, Query: q}, &raw); err != nil {
			return logsSearchOut{}, err
		}

		items := make([]logEntryOut, 0, len(raw.Items))
		for _, r := range raw.Items {
			items = append(items, logEntryOut{
				ID:                r.ID,
				CreatedAt:         r.CreatedAt,
				CreatedAtStr:      shape.FormatUnix(r.CreatedAt, deps.Config.Timezone),
				Type:              r.Type,
				Username:          r.Username,
				TokenName:         r.TokenName,
				ModelName:         r.ModelName,
				Channel:           r.Channel,
				ChannelName:       r.ChannelName,
				Group:             r.Group,
				Quota:             r.Quota,
				QuotaUSD:          shape.QuotaToUSD(r.Quota, deps.Config.QuotaPerUnit),
				PromptTokens:      r.PromptTokens,
				CompletionTokens:  r.CompletionTokens,
				UseTimeSeconds:    r.UseTime,
				IsStream:          r.IsStream,
				RequestID:         r.RequestID,
				UpstreamRequestID: r.UpstreamRequestID,
				UntrustedContent:  shape.Untrusted(r.Content),
			})
		}
		return logsSearchOut{
			Page:           page,
			PageSize:       pageSize,
			Total:          raw.Total,
			HasMore:        page*pageSize < raw.Total,
			StartTimestamp: start,
			EndTimestamp:   end,
			Items:          items,
		}, nil
	})
}

type logsStatIn struct {
	Type           int    `json:"type,omitempty" jsonschema:"Log type filter (0 all, 2 consume)."`
	StartTimestamp int64  `json:"start_timestamp,omitempty" jsonschema:"Unix seconds lower bound (default 24h ago)."`
	EndTimestamp   int64  `json:"end_timestamp,omitempty" jsonschema:"Unix seconds upper bound (default now)."`
	ModelName      string `json:"model_name,omitempty" jsonschema:"Model name filter."`
	Username       string `json:"username,omitempty" jsonschema:"Username filter."`
	TokenName      string `json:"token_name,omitempty" jsonschema:"Token name filter."`
	Channel        int    `json:"channel,omitempty" jsonschema:"Channel ID filter."`
	Group          string `json:"group,omitempty" jsonschema:"Group name filter."`
}

type logsStatOut struct {
	Quota          int64   `json:"quota"`
	QuotaUSD       float64 `json:"quota_usd"`
	RPM            int64   `json:"rpm"`
	TPM            int64   `json:"tpm"`
	StartTimestamp int64   `json:"start_timestamp"`
	EndTimestamp   int64   `json:"end_timestamp"`
}

func logsStatTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "logs_stat",
		Toolset:     "logs_report",
		Level:       config.LevelRead,
		Title:       "Get gateway log quota/RPM/TPM statistics",
		Description: "Fetch aggregated quota (with USD conversion), RPM, and TPM statistics via GET /api/log/stat.",
		Routes:      []newapi.Route{newapi.RouteLogsStat},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in logsStatIn) (logsStatOut, error) {
		start, end, err := resolveLogWindow(in.StartTimestamp, in.EndTimestamp, false)
		if err != nil {
			return logsStatOut{}, err
		}
		q := url.Values{}
		if in.Type > 0 {
			q.Set("type", strconv.Itoa(in.Type))
		}
		q.Set("start_timestamp", strconv.FormatInt(start, 10))
		q.Set("end_timestamp", strconv.FormatInt(end, 10))
		if in.ModelName != "" {
			q.Set("model_name", in.ModelName)
		}
		if in.Username != "" {
			q.Set("username", in.Username)
		}
		if in.TokenName != "" {
			q.Set("token_name", in.TokenName)
		}
		if in.Channel > 0 {
			q.Set("channel", strconv.Itoa(in.Channel))
		}
		if in.Group != "" {
			q.Set("group", in.Group)
		}

		var raw struct {
			Quota int64 `json:"quota"`
			RPM   int64 `json:"rpm"`
			TPM   int64 `json:"tpm"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteLogsStat, Query: q}, &raw); err != nil {
			return logsStatOut{}, err
		}
		return logsStatOut{
			Quota:          raw.Quota,
			QuotaUSD:       shape.QuotaToUSD(raw.Quota, deps.Config.QuotaPerUnit),
			RPM:            raw.RPM,
			TPM:            raw.TPM,
			StartTimestamp: start,
			EndTimestamp:   end,
		}, nil
	})
}

type logsAggregateIn struct {
	Type           int    `json:"type,omitempty" jsonschema:"Log type filter (0 all, 2 consume, 5 error)."`
	StartTimestamp int64  `json:"start_timestamp,omitempty" jsonschema:"Unix seconds lower bound (default 24h ago, max 7d window)."`
	EndTimestamp   int64  `json:"end_timestamp,omitempty" jsonschema:"Unix seconds upper bound (default now)."`
	ModelName      string `json:"model_name,omitempty" jsonschema:"Optional model filter."`
	Username       string `json:"username,omitempty" jsonschema:"Optional username filter."`
	Channel        int    `json:"channel,omitempty" jsonschema:"Optional channel ID filter."`
	Group          string `json:"group,omitempty" jsonschema:"Optional group filter."`
	MaxPages       int    `json:"max_pages,omitempty" jsonschema:"Maximum 100-item pages to scan server-side (default 10, max 25)."`
	TopN           int    `json:"top_n,omitempty" jsonschema:"Top entries per breakdown dimension (default 15, max 50)."`
}

type bucketStat struct {
	Key              string  `json:"key"`
	Count            int     `json:"count"`
	ErrorCount       int     `json:"error_count,omitempty"`
	QuotaUSD         float64 `json:"quota_usd"`
	PromptTokens     int64   `json:"prompt_tokens,omitempty"`
	CompletionTokens int64   `json:"completion_tokens,omitempty"`
	AvgUseTimeSec    float64 `json:"avg_use_time_sec,omitempty"`
}

type logsAggregateOut struct {
	StartTimestamp   int64        `json:"start_timestamp"`
	EndTimestamp     int64        `json:"end_timestamp"`
	TotalMatching    int          `json:"total_matching"`
	ScannedRecords   int          `json:"scanned_records"`
	Truncated        bool         `json:"truncated"`
	StatQuotaUSD     float64      `json:"stat_quota_usd"`
	ScannedQuotaUSD  float64      `json:"scanned_quota_usd"`
	ErrorRecords     int          `json:"error_records"`
	ByModel          []bucketStat `json:"by_model"`
	ByChannel        []bucketStat `json:"by_channel"`
	ByUser           []bucketStat `json:"by_user"`
	ByGroup          []bucketStat `json:"by_group"`
	SampleErrorNotes []string     `json:"untrusted_sample_errors,omitempty"`
}

type accBucket struct {
	count            int
	errors           int
	quota            int64
	promptTokens     int64
	completionTokens int64
	useTimeSum       int64
}

func logsAggregateSummaryTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "logs_aggregate_summary",
		Toolset:     "logs_report",
		Level:       config.LevelRead,
		Title:       "Server-side log aggregation summary",
		Description: "Scan up to max_pages (default 10, max 25) of GET /api/log/ on the MCP server side and return compact USD/token/latency/error breakdowns by model, channel, user, and group. Replaces dozens of sequential bot pagination calls.",
		Routes:      []newapi.Route{newapi.RouteLogsList, newapi.RouteLogsStat},
		Idempotent:  true,
		Timeout:     90 * time.Second,
	}, func(ctx context.Context, deps tools.Deps, in logsAggregateIn) (logsAggregateOut, error) {
		start, end, err := resolveLogWindow(in.StartTimestamp, in.EndTimestamp, false)
		if err != nil {
			return logsAggregateOut{}, err
		}
		maxPages := in.MaxPages
		if maxPages <= 0 {
			maxPages = 10
		}
		maxPages = min(maxPages, 25)
		topN := in.TopN
		if topN <= 0 {
			topN = 15
		}
		topN = min(topN, 50)

		searchIn := logsSearchIn{
			Type:           in.Type,
			StartTimestamp: start,
			EndTimestamp:   end,
			ModelName:      in.ModelName,
			Username:       in.Username,
			Channel:        in.Channel,
			Group:          in.Group,
		}

		// Fetch server-side total quota stat for exact window spend.
		var statRaw struct {
			Quota int64 `json:"quota"`
		}
		statQ := buildLogQuery(searchIn, start, end, 1, 1)
		statQ.Del("p")
		statQ.Del("page_size")
		_, _ = deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteLogsStat, Query: statQ}, &statRaw)

		byModel := map[string]*accBucket{}
		byChannel := map[string]*accBucket{}
		byUser := map[string]*accBucket{}
		byGroup := map[string]*accBucket{}
		seenIDs := map[int]bool{}
		var sampleErrors []string
		var scannedQuota int64
		totalMatching := 0
		errorCount := 0
		truncated := false

		addBucket := func(m map[string]*accBucket, key string, r rawLogItem) {
			if key == "" {
				key = "(empty)"
			}
			b, ok := m[key]
			if !ok {
				b = &accBucket{}
				m[key] = b
			}
			b.count++
			if r.Type == 5 {
				b.errors++
			}
			b.quota += r.Quota
			b.promptTokens += r.PromptTokens
			b.completionTokens += r.CompletionTokens
			b.useTimeSum += int64(r.UseTime)
		}

		for page := 1; page <= maxPages; page++ {
			q := buildLogQuery(searchIn, start, end, page, shape.MaxPageSize)
			var raw rawPagedLogs
			if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteLogsList, Query: q}, &raw); err != nil {
				return logsAggregateOut{}, err
			}
			if page == 1 {
				totalMatching = raw.Total
			}
			newapi.ReportProgress(ctx, float64(page), float64(maxPages), fmt.Sprintf("scanned page %d (%d items)", page, len(raw.Items)))
			for _, r := range raw.Items {
				if seenIDs[r.ID] {
					continue
				}
				seenIDs[r.ID] = true
				scannedQuota += r.Quota
				if r.Type == 5 {
					errorCount++
					if len(sampleErrors) < 10 && strings.TrimSpace(r.Content) != "" {
						sampleErrors = append(sampleErrors, fmt.Sprintf("[ch=%d model=%s] %s", r.Channel, r.ModelName, shape.Untrusted(r.Content)))
					}
				}
				addBucket(byModel, r.ModelName, r)
				chKey := fmt.Sprintf("#%d %s", r.Channel, r.ChannelName)
				if r.ChannelName == "" {
					chKey = fmt.Sprintf("#%d", r.Channel)
				}
				addBucket(byChannel, chKey, r)
				addBucket(byUser, r.Username, r)
				addBucket(byGroup, r.Group, r)
			}
			if len(raw.Items) < shape.MaxPageSize || page*shape.MaxPageSize >= totalMatching {
				break
			}
			if page == maxPages && page*shape.MaxPageSize < totalMatching {
				truncated = true
			}
		}

		toSlice := func(m map[string]*accBucket) []bucketStat {
			out := make([]bucketStat, 0, len(m))
			for k, b := range m {
				var avg float64
				if b.count > 0 {
					avg = float64(int((float64(b.useTimeSum)/float64(b.count))*100)) / 100
				}
				out = append(out, bucketStat{
					Key:              k,
					Count:            b.count,
					ErrorCount:       b.errors,
					QuotaUSD:         shape.QuotaToUSD(b.quota, deps.Config.QuotaPerUnit),
					PromptTokens:     b.promptTokens,
					CompletionTokens: b.completionTokens,
					AvgUseTimeSec:    avg,
				})
			}
			slices.SortFunc(out, func(a, b bucketStat) int {
				if a.QuotaUSD != b.QuotaUSD {
					if a.QuotaUSD > b.QuotaUSD {
						return -1
					}
					return 1
				}
				return b.Count - a.Count
			})
			if len(out) > topN {
				out = out[:topN]
			}
			return out
		}

		return logsAggregateOut{
			StartTimestamp:   start,
			EndTimestamp:     end,
			TotalMatching:    totalMatching,
			ScannedRecords:   len(seenIDs),
			Truncated:        truncated,
			StatQuotaUSD:     shape.QuotaToUSD(statRaw.Quota, deps.Config.QuotaPerUnit),
			ScannedQuotaUSD:  shape.QuotaToUSD(scannedQuota, deps.Config.QuotaPerUnit),
			ErrorRecords:     errorCount,
			ByModel:          toSlice(byModel),
			ByChannel:        toSlice(byChannel),
			ByUser:           toSlice(byUser),
			ByGroup:          toSlice(byGroup),
			SampleErrorNotes: sampleErrors,
		}, nil
	})
}

type usageAnalyticsIn struct {
	StartTimestamp int64  `json:"start_timestamp,omitempty" jsonschema:"Unix seconds lower bound (default 7 days ago, max 31 days window)."`
	EndTimestamp   int64  `json:"end_timestamp,omitempty" jsonschema:"Unix seconds upper bound (default now)."`
	Username       string `json:"username,omitempty" jsonschema:"Optional username filter for model breakdown."`
	TopN           int    `json:"top_n,omitempty" jsonschema:"Top entries per ranking (default 20, max 50)."`
}

type rawQuotaData struct {
	Username  string `json:"username"`
	ModelName string `json:"model_name"`
	CreatedAt int64  `json:"created_at"`
	TokenUsed int64  `json:"token_used"`
	Count     int64  `json:"count"`
	Quota     int64  `json:"quota"`
}

type usageRankItem struct {
	Name     string  `json:"name"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	QuotaUSD float64 `json:"quota_usd"`
}

type usageAnalyticsOut struct {
	StartTimestamp int64           `json:"start_timestamp"`
	EndTimestamp   int64           `json:"end_timestamp"`
	TotalRequests  int64           `json:"total_requests"`
	TotalTokens    int64           `json:"total_tokens"`
	TotalQuotaUSD  float64         `json:"total_quota_usd"`
	TopModels      []usageRankItem `json:"top_models"`
	TopUsers       []usageRankItem `json:"top_users,omitempty"`
}

func usageAnalyticsReportTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "usage_analytics_report",
		Toolset:     "logs_report",
		Level:       config.LevelRead,
		Title:       "Usage quota analytics report",
		Description: "Aggregate /api/data/ and /api/data/users over a time range (default 7d, max 31d) into compact USD spend and token rankings by model and user.",
		Routes:      []newapi.Route{newapi.RouteDataAll, newapi.RouteDataByUser},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in usageAnalyticsIn) (usageAnalyticsOut, error) {
		now := time.Now().Unix()
		end := in.EndTimestamp
		if end <= 0 {
			end = now
		}
		start := in.StartTimestamp
		if start <= 0 {
			start = end - 7*24*3600
		}
		if end < start {
			return usageAnalyticsOut{}, errors.New("end_timestamp must be >= start_timestamp")
		}
		if end-start > maxAnalyticsWindowSecs {
			return usageAnalyticsOut{}, errors.New("analytics window cannot exceed 31 days")
		}
		topN := in.TopN
		if topN <= 0 {
			topN = 20
		}
		topN = min(topN, 50)

		q := url.Values{}
		q.Set("start_timestamp", strconv.FormatInt(start, 10))
		q.Set("end_timestamp", strconv.FormatInt(end, 10))
		if in.Username != "" {
			q.Set("username", in.Username)
		}

		var rows []rawQuotaData
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteDataAll, Query: q}, &rows); err != nil {
			return usageAnalyticsOut{}, err
		}

		modelAcc := map[string]*usageRankItem{}
		var totalReq, totalTok, totalQuota int64
		for _, r := range rows {
			totalReq += r.Count
			totalTok += r.TokenUsed
			totalQuota += r.Quota
			key := r.ModelName
			if key == "" {
				key = "(unknown)"
			}
			item, ok := modelAcc[key]
			if !ok {
				item = &usageRankItem{Name: key}
				modelAcc[key] = item
			}
			item.Requests += r.Count
			item.Tokens += r.TokenUsed
			item.QuotaUSD += shape.QuotaToUSD(r.Quota, deps.Config.QuotaPerUnit)
		}

		topModels := sortRankMap(modelAcc, topN)
		var topUsers []usageRankItem
		if in.Username == "" {
			uq := url.Values{}
			uq.Set("start_timestamp", strconv.FormatInt(start, 10))
			uq.Set("end_timestamp", strconv.FormatInt(end, 10))
			var userRows []rawQuotaData
			if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteDataByUser, Query: uq}, &userRows); err == nil {
				userAcc := map[string]*usageRankItem{}
				for _, r := range userRows {
					key := r.Username
					if key == "" {
						key = "(unknown)"
					}
					item, ok := userAcc[key]
					if !ok {
						item = &usageRankItem{Name: key}
						userAcc[key] = item
					}
					item.Requests += r.Count
					item.Tokens += r.TokenUsed
					item.QuotaUSD += shape.QuotaToUSD(r.Quota, deps.Config.QuotaPerUnit)
				}
				topUsers = sortRankMap(userAcc, topN)
			}
		}

		return usageAnalyticsOut{
			StartTimestamp: start,
			EndTimestamp:   end,
			TotalRequests:  totalReq,
			TotalTokens:    totalTok,
			TotalQuotaUSD:  shape.QuotaToUSD(totalQuota, deps.Config.QuotaPerUnit),
			TopModels:      topModels,
			TopUsers:       topUsers,
		}, nil
	})
}

func sortRankMap(m map[string]*usageRankItem, limit int) []usageRankItem {
	out := make([]usageRankItem, 0, len(m))
	for _, v := range m {
		v.QuotaUSD = float64(int64(v.QuotaUSD*1e6+0.5)) / 1e6
		out = append(out, *v)
	}
	slices.SortFunc(out, func(a, b usageRankItem) int {
		if a.QuotaUSD != b.QuotaUSD {
			if a.QuotaUSD > b.QuotaUSD {
				return -1
			}
			return 1
		}
		if a.Requests > b.Requests {
			return -1
		}
		if a.Requests < b.Requests {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type auditSearchIn struct {
	Username       string `json:"username,omitempty" jsonschema:"Filter by operator username."`
	Category       string `json:"category,omitempty" jsonschema:"Audit category: operation, access_token, login, security."`
	TokenRef       string `json:"token_ref,omitempty" jsonschema:"Filter by exact 64-char SHA-256 token_ref fingerprint."`
	ExcludeSelf    bool   `json:"exclude_self,omitempty" jsonschema:"Exclude audit entries generated by the caller's own PAT (prevents self-query pollution)."`
	RequestID      string `json:"request_id,omitempty" jsonschema:"Filter by request_id."`
	Success        *bool  `json:"success,omitempty" jsonschema:"Filter by success status (true or false)."`
	StartTimestamp int64  `json:"start_timestamp,omitempty" jsonschema:"Unix seconds lower bound."`
	EndTimestamp   int64  `json:"end_timestamp,omitempty" jsonschema:"Unix seconds upper bound. When omitted, MCP pins it to now and returns anchor_end_timestamp to prevent pagination drift."`
	Page           int    `json:"page,omitempty" jsonschema:"1-based page number (default 1)."`
	PageSize       int    `json:"page_size,omitempty" jsonschema:"Items per page (default 20, max 100)."`
}

type rawAuditItem struct {
	ID         int             `json:"id"`
	UserID     int             `json:"user_id"`
	Username   string          `json:"username"`
	CreatedAt  int64           `json:"created_at"`
	Category   string          `json:"category"`
	Action     string          `json:"action"`
	AuthMethod string          `json:"auth_method"`
	TokenRef   string          `json:"token_ref"`
	Method     string          `json:"method"`
	Route      string          `json:"route"`
	Status     int             `json:"status"`
	Success    bool            `json:"success"`
	RequestID  string          `json:"request_id"`
	Content    string          `json:"content"`
	Other      json.RawMessage `json:"other"`
}

type auditEntryOut struct {
	ID               int    `json:"id"`
	CreatedAt        int64  `json:"created_at"`
	CreatedAtStr     string `json:"created_at_str"`
	Username         string `json:"username,omitempty"`
	Category         string `json:"category,omitempty"`
	Action           string `json:"action,omitempty"`
	AuthMethod       string `json:"auth_method,omitempty"`
	TokenRefShort    string `json:"token_ref_short,omitempty"`
	Method           string `json:"method,omitempty"`
	Route            string `json:"route,omitempty"`
	Status           int    `json:"status,omitempty"`
	Success          bool   `json:"success"`
	RequestID        string `json:"request_id,omitempty"`
	UntrustedContent string `json:"untrusted_content,omitempty"`
}

type auditSearchOut struct {
	Page               int             `json:"page"`
	PageSize           int             `json:"page_size"`
	Total              int             `json:"total"`
	HasMore            bool            `json:"has_more"`
	AnchorEndTimestamp int64           `json:"anchor_end_timestamp"`
	Items              []auditEntryOut `json:"items"`
}

func auditSearchTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "audit_search",
		Toolset:     "logs_report",
		Level:       config.LevelRead,
		Title:       "Search audit logs (drift-free)",
		Description: "Search TokenPower audit logs via GET /api/audit. Automatically pins anchor_end_timestamp to prevent pagination drift when querying multiple pages, and supports exclude_self to hide the caller's own PAT traffic.",
		Routes:      []newapi.Route{newapi.RouteAuditList},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in auditSearchIn) (auditSearchOut, error) {
		page, pageSize := shape.ClampPage(in.Page, in.PageSize)
		endTS := in.EndTimestamp
		if endTS <= 0 {
			endTS = time.Now().Unix()
		}
		if in.StartTimestamp > 0 && endTS < in.StartTimestamp {
			return auditSearchOut{}, errors.New("end_timestamp must be >= start_timestamp")
		}

		q := url.Values{}
		q.Set("p", strconv.Itoa(page))
		q.Set("page_size", strconv.Itoa(pageSize))
		q.Set("end_timestamp", strconv.FormatInt(endTS, 10))
		if in.StartTimestamp > 0 {
			q.Set("start_timestamp", strconv.FormatInt(in.StartTimestamp, 10))
		}
		if in.Username != "" {
			q.Set("username", in.Username)
		}
		if in.Category != "" {
			q.Set("category", in.Category)
		}
		if in.TokenRef != "" {
			q.Set("token_ref", in.TokenRef)
		}
		if in.ExcludeSelf {
			if selfRef := newapi.CallerRefFromContext(ctx); selfRef != "" {
				q.Set("exclude_token_ref", selfRef)
			}
		}
		if in.RequestID != "" {
			q.Set("request_id", in.RequestID)
		}
		if in.Success != nil {
			q.Set("success", strconv.FormatBool(*in.Success))
		}

		var raw struct {
			Page     int            `json:"page"`
			PageSize int            `json:"page_size"`
			Total    int            `json:"total"`
			Items    []rawAuditItem `json:"items"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteAuditList, Query: q}, &raw); err != nil {
			return auditSearchOut{}, err
		}

		items := make([]auditEntryOut, 0, len(raw.Items))
		seen := make(map[int]bool, len(raw.Items))
		for _, r := range raw.Items {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			shortRef := r.TokenRef
			if len(shortRef) > 12 {
				shortRef = shortRef[:12]
			}
			items = append(items, auditEntryOut{
				ID:               r.ID,
				CreatedAt:        r.CreatedAt,
				CreatedAtStr:     shape.FormatUnix(r.CreatedAt, deps.Config.Timezone),
				Username:         r.Username,
				Category:         r.Category,
				Action:           r.Action,
				AuthMethod:       r.AuthMethod,
				TokenRefShort:    shortRef,
				Method:           r.Method,
				Route:            r.Route,
				Status:           r.Status,
				Success:          r.Success,
				RequestID:        r.RequestID,
				UntrustedContent: shape.Untrusted(r.Content),
			})
		}

		return auditSearchOut{
			Page:               page,
			PageSize:           pageSize,
			Total:              raw.Total,
			HasMore:            page*pageSize < raw.Total,
			AnchorEndTimestamp: endTS,
			Items:              items,
		}, nil
	})
}
