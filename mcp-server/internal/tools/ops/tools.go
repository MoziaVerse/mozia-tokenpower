package ops

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"github.com/QuantumNous/new-api/mcp-server/internal/shape"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		serverStatusTool(),
		diagnoseModelTool(),
		telemetryStatusTool(),
		telemetrySyncPolicyTool(),
	}
}

type emptyIn struct{}

type serverStatusOut struct {
	TokenPowerVersion string `json:"tokenpower_version"`
	StartTime         int64  `json:"start_time"`
	StartTimeStr      string `json:"start_time_str,omitempty"`
	SystemName        string `json:"system_name,omitempty"`
	MCPRevision       string `json:"mcp_revision"`
	AllowLevel        string `json:"mcp_allow_level"`
	CallerUserID      int    `json:"caller_user_id"`
	CallerUsername    string `json:"caller_username"`
	CallerRole        int    `json:"caller_role"`
	CallerTokenRef    string `json:"caller_token_ref"`
}

func serverStatusTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "ops_server_status",
		Toolset:     "ops",
		Level:       config.LevelRead,
		Title:       "TokenPower server status & caller identity",
		Description: "Verify connectivity to TokenPower, report server version and MCP build revision, and return the authenticated caller's username, role, and short token_ref.",
		Routes:      []newapi.Route{newapi.RouteStatus, newapi.RouteUserSelf},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, _ emptyIn) (serverStatusOut, error) {
		var status struct {
			Version    string `json:"version"`
			StartTime  int64  `json:"start_time"`
			SystemName string `json:"system_name"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteStatus}, &status); err != nil {
			return serverStatusOut{}, err
		}
		var self struct {
			ID       int    `json:"id"`
			Username string `json:"username"`
			Role     int    `json:"role"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteUserSelf}, &self); err != nil {
			return serverStatusOut{}, err
		}
		return serverStatusOut{
			TokenPowerVersion: status.Version,
			StartTime:         status.StartTime,
			StartTimeStr:      shape.FormatUnix(status.StartTime, deps.Config.Timezone),
			SystemName:        status.SystemName,
			MCPRevision:       deps.ServerRevision,
			AllowLevel:        string(deps.Config.Allow),
			CallerUserID:      self.ID,
			CallerUsername:    self.Username,
			CallerRole:        self.Role,
			CallerTokenRef:    obs.ShortTokenRef(newapi.PATFromContext(ctx)),
		}, nil
	})
}

type diagnoseModelIn struct {
	Model       string `json:"model" jsonschema:"Exact model name to diagnose."`
	Group       string `json:"group,omitempty" jsonschema:"Optional group name filter for channels and price books."`
	WindowHours int    `json:"window_hours,omitempty" jsonschema:"Lookback window in hours for recent error/consume logs (default 1, max 24)."`
}

type diagnoseChannelSummary struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	Type         int    `json:"type"`
	Status       int    `json:"status"`
	Group        string `json:"group"`
	Priority     int64  `json:"priority"`
	Weight       uint   `json:"weight"`
	ResponseTime int    `json:"response_time_ms"`
}

type diagnosePriceRule struct {
	PriceBookID      int64   `json:"price_book_id"`
	PriceBookCode    string  `json:"price_book_code"`
	GroupName        string  `json:"group_name"`
	ModelName        string  `json:"model_name"`
	Mode             string  `json:"mode"`
	OfficialDiscount float64 `json:"official_discount"`
}

type diagnoseModelOut struct {
	Model                  string                   `json:"model"`
	GroupFilter            string                   `json:"group_filter,omitempty"`
	EnabledChannels        int                      `json:"enabled_channels"`
	DisabledChannels       int                      `json:"disabled_channels"`
	Channels               []diagnoseChannelSummary `json:"channels"`
	MissingCatalogMetadata bool                     `json:"missing_catalog_metadata"`
	PriceBookRules         []diagnosePriceRule      `json:"price_book_rules,omitempty"`
	RecentRequests         int                      `json:"recent_requests"`
	RecentErrors           int                      `json:"recent_errors"`
	RecentQuotaUSD         float64                  `json:"recent_quota_usd"`
	UntrustedRecentErrors  []string                 `json:"untrusted_recent_errors,omitempty"`
	Notes                  []string                 `json:"notes,omitempty"`
}

func diagnoseModelTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "ops_diagnose_model",
		Toolset:     "ops",
		Level:       config.LevelRead,
		Title:       "End-to-end model health & pricing diagnosis",
		Description: "Composite diagnostic tool that checks routing channels, missing catalog metadata, Mozia price book rules, and recent gateway logs for a model in a single call.",
		Routes: []newapi.Route{
			newapi.RouteChannelSearch,
			newapi.RouteModelsMissing,
			newapi.RouteMoziaPriceBooksList,
			newapi.RouteLogsList,
		},
		Idempotent: true,
	}, func(ctx context.Context, deps tools.Deps, in diagnoseModelIn) (diagnoseModelOut, error) {
		modelName := strings.TrimSpace(in.Model)
		if modelName == "" {
			return diagnoseModelOut{}, errors.New("model is required")
		}
		hours := in.WindowHours
		if hours <= 0 {
			hours = 1
		}
		hours = min(hours, 24)

		out := diagnoseModelOut{
			Model:       modelName,
			GroupFilter: strings.TrimSpace(in.Group),
		}

		// 1. Channels serving this model
		chQ := url.Values{}
		chQ.Set("model", modelName)
		chQ.Set("p", "1")
		chQ.Set("page_size", "100")
		if out.GroupFilter != "" {
			chQ.Set("group", out.GroupFilter)
		}
		var chPage struct {
			Items []struct {
				ID           int    `json:"id"`
				Name         string `json:"name"`
				Type         int    `json:"type"`
				Status       int    `json:"status"`
				Group        string `json:"group"`
				Priority     *int64 `json:"priority"`
				Weight       *uint  `json:"weight"`
				ResponseTime int    `json:"response_time"`
				Models       string `json:"models"`
			} `json:"items"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteChannelSearch, Query: chQ}, &chPage); err != nil {
			out.Notes = append(out.Notes, "channel search unavailable: "+err.Error())
		} else {
			for _, ch := range chPage.Items {
				if !channelSupportsExactModel(ch.Models, modelName) {
					continue
				}
				var prio int64
				if ch.Priority != nil {
					prio = *ch.Priority
				}
				var weight uint
				if ch.Weight != nil {
					weight = *ch.Weight
				}
				if ch.Status == 1 {
					out.EnabledChannels++
				} else {
					out.DisabledChannels++
				}
				out.Channels = append(out.Channels, diagnoseChannelSummary{
					ID:           ch.ID,
					Name:         ch.Name,
					Type:         ch.Type,
					Status:       ch.Status,
					Group:        ch.Group,
					Priority:     prio,
					Weight:       weight,
					ResponseTime: ch.ResponseTime,
				})
			}
			slices.SortFunc(out.Channels, func(a, b diagnoseChannelSummary) int {
				if a.Status != b.Status {
					if a.Status == 1 {
						return -1
					}
					return 1
				}
				if a.Priority != b.Priority {
					if a.Priority > b.Priority {
						return -1
					}
					return 1
				}
				return a.ID - b.ID
			})
		}

		// 2. Check missing model metadata
		var missing []string
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteModelsMissing}, &missing); err == nil {
			out.MissingCatalogMetadata = slices.Contains(missing, modelName)
		} else {
			out.Notes = append(out.Notes, "missing-models check skipped: "+err.Error())
		}

		// 3. Matching Mozia price book rules (best-effort if PAT has model_pricing:read)
		var books []struct {
			ID    int64  `json:"id"`
			Code  string `json:"code"`
			Items []struct {
				GroupName        string  `json:"group_name"`
				ModelName        string  `json:"model_name"`
				Mode             string  `json:"mode"`
				OfficialDiscount float64 `json:"official_discount"`
			} `json:"items"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaPriceBooksList}, &books); err == nil {
			for _, b := range books {
				for _, item := range b.Items {
					if item.ModelName != modelName && item.ModelName != "*" {
						continue
					}
					if out.GroupFilter != "" && item.GroupName != "" && item.GroupName != out.GroupFilter {
						continue
					}
					out.PriceBookRules = append(out.PriceBookRules, diagnosePriceRule{
						PriceBookID:      b.ID,
						PriceBookCode:    b.Code,
						GroupName:        item.GroupName,
						ModelName:        item.ModelName,
						Mode:             item.Mode,
						OfficialDiscount: item.OfficialDiscount,
					})
				}
			}
		} else {
			out.Notes = append(out.Notes, "price-book check skipped: "+err.Error())
		}

		// 4. Recent logs
		now := time.Now().Unix()
		logQ := url.Values{}
		logQ.Set("model_name", modelName)
		logQ.Set("start_timestamp", strconv.FormatInt(now-int64(hours*3600), 10))
		logQ.Set("end_timestamp", strconv.FormatInt(now, 10))
		logQ.Set("p", "1")
		logQ.Set("page_size", "50")
		if out.GroupFilter != "" {
			logQ.Set("group", out.GroupFilter)
		}
		var logPage struct {
			Total int `json:"total"`
			Items []struct {
				Type    int    `json:"type"`
				Quota   int64  `json:"quota"`
				Channel int    `json:"channel"`
				Content string `json:"content"`
			} `json:"items"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteLogsList, Query: logQ}, &logPage); err == nil {
			out.RecentRequests = logPage.Total
			var quotaSum int64
			for _, l := range logPage.Items {
				quotaSum += l.Quota
				if l.Type == 5 {
					out.RecentErrors++
					if len(out.UntrustedRecentErrors) < 8 && strings.TrimSpace(l.Content) != "" {
						out.UntrustedRecentErrors = append(out.UntrustedRecentErrors, fmt.Sprintf("[ch=%d] %s", l.Channel, shape.Untrusted(l.Content)))
					}
				}
			}
			out.RecentQuotaUSD = shape.QuotaToUSD(quotaSum, deps.Config.QuotaPerUnit)
		} else {
			out.Notes = append(out.Notes, "recent logs skipped: "+err.Error())
		}

		return out, nil
	})
}

func channelSupportsExactModel(modelsCSV, target string) bool {
	for m := range strings.SplitSeq(modelsCSV, ",") {
		if strings.TrimSpace(m) == target {
			return true
		}
	}
	return false
}

func telemetryStatusTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_telemetry_status",
		Toolset:     "ops",
		Level:       config.LevelRead,
		Title:       "Mozia telemetry pipeline status",
		Description: "Return live Mozia gateway telemetry queue, spool, failover, and delivery health metrics (TokenPower custom endpoint; requires ops:read).",
		Routes:      []newapi.Route{newapi.RouteTelemetryStatus},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, _ emptyIn) (map[string]any, error) {
		var out map[string]any
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteTelemetryStatus}, &out); err != nil {
			return nil, err
		}
		return out, nil
	})
}

func telemetrySyncPolicyTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_telemetry_sync_policy",
		Toolset:     "ops",
		Level:       config.LevelOperate,
		Title:       "Sync Mozia telemetry policy now",
		Description: "Trigger an immediate telemetry policy refresh from Mozia ERP (reversible operational action; requires ops:write).",
		Routes:      []newapi.Route{newapi.RouteTelemetrySync},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, _ emptyIn) (map[string]any, error) {
		var out map[string]any
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteTelemetrySync}, &out); err != nil {
			return nil, err
		}
		return out, nil
	})
}
