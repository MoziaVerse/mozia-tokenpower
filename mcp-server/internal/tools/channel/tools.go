package channel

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
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/shape"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		channelListTool(),
		channelGetTool(),
		channelTestTool(),
		channelSetStatusTool(),
		channelFetchModelsTool(),
		channelFixAbilitiesTool(),
		channelCreateTool(),
		channelCopyTool(),
		channelUpdateTool(),
		channelPriorityReorderTool(),
		channelDeleteTool(),
	}
}

type rawChannelDTO struct {
	ID             int     `json:"id"`
	Type           int     `json:"type"`
	Status         int     `json:"status"`
	Name           string  `json:"name"`
	Weight         *uint   `json:"weight"`
	CreatedTime    int64   `json:"created_time"`
	TestTime       int64   `json:"test_time"`
	ResponseTime   int     `json:"response_time"`
	BaseURL        *string `json:"base_url"`
	Other          string  `json:"other"`
	Balance        float64 `json:"balance"`
	Models         string  `json:"models"`
	Group          string  `json:"group"`
	UsedQuota      int64   `json:"used_quota"`
	ModelMapping   *string `json:"model_mapping"`
	Priority       *int64  `json:"priority"`
	AutoBan        *int    `json:"auto_ban"`
	Tag            *string `json:"tag"`
	Setting        *string `json:"setting"`
	ParamOverride  *string `json:"param_override"`
	HeaderOverride *string `json:"header_override"`
	Remark         *string `json:"remark"`
}

type safeChannelSummary struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	Type         int     `json:"type"`
	Status       int     `json:"status"`
	Group        string  `json:"group"`
	BaseURL      string  `json:"base_url,omitempty"`
	Priority     int64   `json:"priority"`
	Weight       uint    `json:"weight"`
	ResponseTime int     `json:"response_time_ms"`
	Balance      float64 `json:"balance"`
	UsedQuotaUSD float64 `json:"used_quota_usd"`
	ModelCount   int     `json:"model_count"`
	Tag          string  `json:"tag,omitempty"`
	Remark       string  `json:"remark,omitempty"`
}

type safeChannelDetail struct {
	safeChannelSummary
	Models            []string `json:"models"`
	ModelMapping      string   `json:"model_mapping,omitempty"`
	AutoBan           int      `json:"auto_ban"`
	TestTimeStr       string   `json:"test_time_str,omitempty"`
	ProxyRedacted     string   `json:"proxy_redacted,omitempty"`
	HeaderOverrideRed string   `json:"header_override_redacted,omitempty"`
	Other             string   `json:"other,omitempty"`
}

func splitCSV(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func toSafeSummary(c rawChannelDTO, quotaPerUnit float64) safeChannelSummary {
	var prio int64
	if c.Priority != nil {
		prio = *c.Priority
	}
	var weight uint
	if c.Weight != nil {
		weight = *c.Weight
	}
	var baseURL, tag, remark string
	if c.BaseURL != nil {
		baseURL = *c.BaseURL
	}
	if c.Tag != nil {
		tag = *c.Tag
	}
	if c.Remark != nil {
		remark = *c.Remark
	}
	return safeChannelSummary{
		ID:           c.ID,
		Name:         c.Name,
		Type:         c.Type,
		Status:       c.Status,
		Group:        c.Group,
		BaseURL:      baseURL,
		Priority:     prio,
		Weight:       weight,
		ResponseTime: c.ResponseTime,
		Balance:      c.Balance,
		UsedQuotaUSD: shape.QuotaToUSD(c.UsedQuota, quotaPerUnit),
		ModelCount:   len(splitCSV(c.Models)),
		Tag:          tag,
		Remark:       remark,
	}
}

func toSafeDetail(c rawChannelDTO, deps tools.Deps) safeChannelDetail {
	d := safeChannelDetail{
		safeChannelSummary: toSafeSummary(c, deps.Config.QuotaPerUnit),
		Models:             splitCSV(c.Models),
		TestTimeStr:        shape.FormatUnix(c.TestTime, deps.Config.Timezone),
		Other:              c.Other,
	}
	if c.ModelMapping != nil {
		d.ModelMapping = *c.ModelMapping
	}
	if c.AutoBan != nil {
		d.AutoBan = *c.AutoBan
	}
	if c.HeaderOverride != nil && strings.TrimSpace(*c.HeaderOverride) != "" {
		d.HeaderOverrideRed = shape.RedactHeaderMapJSON(*c.HeaderOverride)
	}
	if c.Setting != nil && strings.TrimSpace(*c.Setting) != "" {
		var settingMap map[string]any
		if json.Unmarshal([]byte(*c.Setting), &settingMap) == nil {
			if p, ok := settingMap["proxy"].(string); ok && p != "" {
				d.ProxyRedacted = shape.RedactProxyURL(p)
			}
		}
	}
	return d
}

type channelListIn struct {
	Keyword  string `json:"keyword,omitempty" jsonschema:"Optional channel name/tag search keyword."`
	Group    string `json:"group,omitempty" jsonschema:"Optional group name filter."`
	Model    string `json:"model,omitempty" jsonschema:"Optional model name filter."`
	Status   string `json:"status,omitempty" jsonschema:"Optional status filter: all, enabled, disabled."`
	Type     *int   `json:"type,omitempty" jsonschema:"Optional numeric channel type filter (e.g. 1 OpenAI, 14 Anthropic, 60 Codex/etc)."`
	Page     int    `json:"page,omitempty" jsonschema:"1-based page number (default 1)."`
	PageSize int    `json:"page_size,omitempty" jsonschema:"Items per page (default 20, max 100)."`
}

type channelListOut struct {
	Page     int                  `json:"page"`
	PageSize int                  `json:"page_size"`
	Total    int                  `json:"total"`
	HasMore  bool                 `json:"has_more"`
	Items    []safeChannelSummary `json:"items"`
}

func channelListTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_list",
		Toolset:     "channel",
		Level:       config.LevelRead,
		Title:       "List or search channels (secrets stripped)",
		Description: "List or search TokenPower upstream channels with compact summaries. Channel keys and credentials are never returned.",
		Routes:      []newapi.Route{newapi.RouteChannelList, newapi.RouteChannelSearch},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in channelListIn) (channelListOut, error) {
		page, pageSize := shape.ClampPage(in.Page, in.PageSize)
		q := url.Values{}
		q.Set("p", strconv.Itoa(page))
		q.Set("page_size", strconv.Itoa(pageSize))
		if in.Group != "" {
			q.Set("group", in.Group)
		}
		if in.Status != "" {
			q.Set("status", in.Status)
		}
		if in.Type != nil {
			q.Set("type", strconv.Itoa(*in.Type))
		}

		route := newapi.RouteChannelList
		if strings.TrimSpace(in.Keyword) != "" || strings.TrimSpace(in.Model) != "" {
			route = newapi.RouteChannelSearch
			if strings.TrimSpace(in.Keyword) != "" {
				q.Set("keyword", strings.TrimSpace(in.Keyword))
			}
			if strings.TrimSpace(in.Model) != "" {
				q.Set("model", strings.TrimSpace(in.Model))
			}
		}

		var raw struct {
			Total int             `json:"total"`
			Items []rawChannelDTO `json:"items"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: route, Query: q}, &raw); err != nil {
			return channelListOut{}, err
		}
		items := make([]safeChannelSummary, 0, len(raw.Items))
		for _, ch := range raw.Items {
			items = append(items, toSafeSummary(ch, deps.Config.QuotaPerUnit))
		}
		return channelListOut{
			Page:     page,
			PageSize: pageSize,
			Total:    raw.Total,
			HasMore:  page*pageSize < raw.Total,
			Items:    items,
		}, nil
	})
}

type channelGetIn struct {
	ID int `json:"id" jsonschema:"Numeric channel ID."`
}

func channelGetTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_get",
		Toolset:     "channel",
		Level:       config.LevelRead,
		Title:       "Get channel details (secrets masked)",
		Description: "Fetch full non-secret metadata for a single channel by ID. Channel API key is stripped and proxy/header credentials are redacted.",
		Routes:      []newapi.Route{newapi.RouteChannelGet},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in channelGetIn) (safeChannelDetail, error) {
		if in.ID <= 0 {
			return safeChannelDetail{}, errors.New("id must be a positive integer")
		}
		var raw rawChannelDTO
		if _, err := deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteChannelGet,
			Params: map[string]string{"id": strconv.Itoa(in.ID)},
		}, &raw); err != nil {
			return safeChannelDetail{}, err
		}
		return toSafeDetail(raw, deps), nil
	})
}

type channelTestIn struct {
	ID           int    `json:"id" jsonschema:"Numeric channel ID to test."`
	Model        string `json:"model,omitempty" jsonschema:"Optional specific model name to test."`
	EndpointType string `json:"endpoint_type,omitempty" jsonschema:"Optional endpoint type override."`
	Stream       bool   `json:"stream,omitempty" jsonschema:"Whether to test in streaming mode."`
}

func channelTestTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_test",
		Toolset:     "channel",
		Level:       config.LevelOperate,
		Title:       "Test channel connectivity",
		Description: "Run a live connectivity test against a channel via GET /api/channel/test/:id (150s timeout). Upstream error text is wrapped in untrusted_message.",
		Routes:      []newapi.Route{newapi.RouteChannelTest},
		Idempotent:  true,
		Timeout:     150 * time.Second,
	}, func(ctx context.Context, deps tools.Deps, in channelTestIn) (map[string]any, error) {
		if in.ID <= 0 {
			return nil, errors.New("id must be positive")
		}
		q := url.Values{}
		if strings.TrimSpace(in.Model) != "" {
			q.Set("model", strings.TrimSpace(in.Model))
		}
		if strings.TrimSpace(in.EndpointType) != "" {
			q.Set("endpoint_type", strings.TrimSpace(in.EndpointType))
		}
		if in.Stream {
			q.Set("stream", "true")
		}
		var raw map[string]any
		env, err := deps.Client.Do(ctx, newapi.Request{
			Route:   newapi.RouteChannelTest,
			Params:  map[string]string{"id": strconv.Itoa(in.ID)},
			Query:   q,
			Timeout: 150 * time.Second,
		}, &raw)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"channel_id": in.ID, "success": true}
		if env != nil && env.Message != "" {
			out["untrusted_message"] = shape.Untrusted(env.Message)
		}
		if raw != nil {
			out["result"] = raw
		}
		return out, nil
	})
}

type channelSetStatusIn struct {
	ID     int   `json:"id,omitempty" jsonschema:"Single channel ID."`
	IDs    []int `json:"ids,omitempty" jsonschema:"Multiple channel IDs for batch status update."`
	Status int   `json:"status" jsonschema:"Target status: 1 enabled, 2 manually disabled."`
}

func channelSetStatusTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_set_status",
		Toolset:     "channel",
		Level:       config.LevelOperate,
		Title:       "Enable or disable channel(s)",
		Description: "Enable (status=1) or manually disable (status=2) one or more channels. Side effect: disabling a channel immediately closes its active WebSocket sessions.",
		Routes:      []newapi.Route{newapi.RouteChannelGet, newapi.RouteChannelStatusUpdate, newapi.RouteChannelStatusBatch},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in channelSetStatusIn) (map[string]any, error) {
		if in.Status != 1 && in.Status != 2 {
			return nil, errors.New("status must be 1 (enabled) or 2 (manually disabled)")
		}
		ids := slices.Clone(in.IDs)
		if in.ID > 0 && !slices.Contains(ids, in.ID) {
			ids = append(ids, in.ID)
		}
		if len(ids) == 0 {
			return nil, errors.New("provide id or ids")
		}
		if len(ids) == 1 {
			var changed bool
			if _, err := deps.Client.Do(ctx, newapi.Request{
				Route:  newapi.RouteChannelStatusUpdate,
				Params: map[string]string{"id": strconv.Itoa(ids[0])},
				Body:   map[string]any{"status": in.Status},
			}, &changed); err != nil {
				return nil, err
			}
			if !changed {
				var after rawChannelDTO
				if _, err := deps.Client.Do(ctx, newapi.Request{
					Route:  newapi.RouteChannelGet,
					Params: map[string]string{"id": strconv.Itoa(ids[0])},
				}, &after); err == nil && after.Status != in.Status {
					return nil, fmt.Errorf("channel #%d status update was not applied (still status=%d, requested=%d; channel cache may not be synced yet)", ids[0], after.Status, in.Status)
				}
			}
			return map[string]any{"channel_id": ids[0], "status": in.Status, "changed": changed}, nil
		}
		var res any
		if _, err := deps.Client.Do(ctx, newapi.Request{
			Route: newapi.RouteChannelStatusBatch,
			Body:  map[string]any{"ids": ids, "status": in.Status},
		}, &res); err != nil {
			return nil, err
		}
		return map[string]any{"channel_ids": ids, "status": in.Status, "result": res}, nil
	})
}

type channelFetchModelsIn struct {
	ID int `json:"id" jsonschema:"Channel ID whose upstream model list should be fetched."`
}

func channelFetchModelsTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_fetch_models",
		Toolset:     "channel",
		Level:       config.LevelOperate,
		Title:       "Fetch upstream models for an existing channel",
		Description: "Fetch live model IDs from an existing channel's upstream via GET /api/channel/fetch_models/:id (requires channel:operate only, not sensitive_write).",
		Routes:      []newapi.Route{newapi.RouteChannelFetchModelsByID},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in channelFetchModelsIn) (map[string]any, error) {
		if in.ID <= 0 {
			return nil, errors.New("id must be positive")
		}
		var models []string
		if _, err := deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteChannelFetchModelsByID,
			Params: map[string]string{"id": strconv.Itoa(in.ID)},
		}, &models); err != nil {
			return nil, err
		}
		slices.Sort(models)
		return map[string]any{"channel_id": in.ID, "count": len(models), "models": models}, nil
	})
}

type emptyIn struct{}

func channelFixAbilitiesTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_fix_abilities",
		Toolset:     "channel",
		Level:       config.LevelOperate,
		Title:       "Rebuild channel abilities index",
		Description: "Invoke POST /api/channel/fix to rebuild TokenPower's channel abilities lookup table when routing appears out of sync.",
		Routes:      []newapi.Route{newapi.RouteChannelFixAbilities},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, _ emptyIn) (map[string]any, error) {
		var res any
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteChannelFixAbilities}, &res); err != nil {
			return nil, err
		}
		return map[string]any{"fixed": true, "result": res}, nil
	})
}

type channelCreateIn struct {
	Name         string            `json:"name" jsonschema:"Channel display name."`
	Type         int               `json:"type" jsonschema:"Numeric channel type (e.g. 1 OpenAI, 14 Anthropic, 24 Gemini, 59 Sub2API, 60 Custom)."`
	Key          string            `json:"key" jsonschema:"Upstream API key (Write-Only: redacted in preview diff and never returned in output)."`
	Models       []string          `json:"models" jsonschema:"List of supported model names (automatically formatted as comma-separated string)."`
	Groups       []string          `json:"groups,omitempty" jsonschema:"List of group names (default [\"default\"])."`
	BaseURL      string            `json:"base_url,omitempty" jsonschema:"Optional custom base URL (trailing /v1 is stripped automatically for OpenAI type 1)."`
	Priority     *int64            `json:"priority,omitempty" jsonschema:"Optional routing priority (higher wins)."`
	Weight       *uint             `json:"weight,omitempty" jsonschema:"Optional load-balancing weight."`
	ModelMapping map[string]string `json:"model_mapping,omitempty" jsonschema:"Optional request-to-upstream model mapping object."`
	Tag          string            `json:"tag,omitempty" jsonschema:"Optional channel tag."`
	Remark       string            `json:"remark,omitempty" jsonschema:"Optional remark."`
	AutoBan      *int              `json:"auto_ban,omitempty" jsonschema:"Auto-ban flag (1 enabled, 0 disabled)."`
	ConfirmToken string            `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func channelCreateTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_create",
		Toolset:     "channel",
		Level:       config.LevelWrite,
		Title:       "Create a new upstream channel (two-step, Write-Only key)",
		Description: "Create a channel via POST /api/channel/ with proper nested {mode, channel} framing, automatic models/groups formatting, OpenAI /v1 base_url normalization, and Write-Only key redaction.",
		Routes:      []newapi.Route{newapi.RouteChannelCreate},
	}, func(ctx context.Context, deps tools.Deps, in channelCreateIn) (guard.Result, error) {
		if strings.TrimSpace(in.Name) == "" {
			return guard.Result{}, errors.New("name is required")
		}
		if in.Type <= 0 {
			return guard.Result{}, errors.New("type must be a positive channel type integer")
		}
		if strings.TrimSpace(in.Key) == "" {
			return guard.Result{}, errors.New("key is required")
		}
		if len(in.Models) == 0 {
			return guard.Result{}, errors.New("models must contain at least one model")
		}
		// Hash redacted arguments (fingerprint key instead of raw key in hash input)
		hashArgs := in
		hashArgs.ConfirmToken = ""
		hashArgs.Key = shape.KeyFingerprint(in.Key)
		return guard.Run(ctx, deps.Guard, "channel_create", newapi.CallerRefFromContext(ctx), hashArgs, in.ConfirmToken, &channelCreateMutation{
			deps: deps,
			in:   in,
		})
	})
}

type channelCreateMutation struct {
	deps tools.Deps
	in   channelCreateIn
}

func (m *channelCreateMutation) Load(_ context.Context) (string, error) {
	return "create", nil
}

func normalizeChannelBaseURL(chType int, raw string) (string, string) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if chType == 1 && strings.HasSuffix(u, "/v1") {
		trimmed := strings.TrimSuffix(u, "/v1")
		return trimmed, fmt.Sprintf("stripped trailing /v1 from OpenAI channel base_url (%q -> %q)", u, trimmed)
	}
	return u, ""
}

func (m *channelCreateMutation) Plan(_ string) (guard.PlanResult[string], error) {
	groups := m.in.Groups
	if len(groups) == 0 {
		groups = []string{"default"}
	}
	baseURL, urlWarn := normalizeChannelBaseURL(m.in.Type, m.in.BaseURL)
	var warnings []string
	if urlWarn != "" {
		warnings = append(warnings, urlWarn)
	}
	preview := map[string]any{
		"name":          strings.TrimSpace(m.in.Name),
		"type":          m.in.Type,
		"key":           shape.KeyFingerprint(m.in.Key),
		"base_url":      baseURL,
		"groups":        groups,
		"models_count":  len(m.in.Models),
		"models_sample": m.in.Models[:min(len(m.in.Models), 10)],
		"tag":           m.in.Tag,
	}
	return guard.PlanResult[string]{
		Next:     "create",
		Summary:  fmt.Sprintf("Create channel %q (type=%d, %d models)", strings.TrimSpace(m.in.Name), m.in.Type, len(m.in.Models)),
		Changes:  []guard.Change{{Field: "channel.create", After: preview}},
		Warnings: warnings,
	}, nil
}

func (m *channelCreateMutation) Apply(ctx context.Context, _, _ string) (any, error) {
	groups := m.in.Groups
	if len(groups) == 0 {
		groups = []string{"default"}
	}
	baseURL, _ := normalizeChannelBaseURL(m.in.Type, m.in.BaseURL)
	ch := map[string]any{
		"name":   strings.TrimSpace(m.in.Name),
		"type":   m.in.Type,
		"key":    strings.TrimSpace(m.in.Key),
		"models": strings.Join(m.in.Models, ","),
		"group":  strings.Join(groups, ","),
		"groups": groups,
	}
	if baseURL != "" {
		ch["base_url"] = baseURL
	}
	if m.in.Priority != nil {
		ch["priority"] = *m.in.Priority
	}
	if m.in.Weight != nil {
		ch["weight"] = *m.in.Weight
	}
	if len(m.in.ModelMapping) > 0 {
		encoded, err := json.Marshal(m.in.ModelMapping)
		if err != nil {
			return nil, err
		}
		ch["model_mapping"] = string(encoded)
	}
	if m.in.Tag != "" {
		ch["tag"] = m.in.Tag
	}
	if m.in.Remark != "" {
		ch["remark"] = m.in.Remark
	}
	if m.in.AutoBan != nil {
		ch["auto_ban"] = *m.in.AutoBan
	}
	body := map[string]any{
		"mode":    "single",
		"channel": ch,
	}
	var out any
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteChannelCreate, Body: body}, &out); err != nil {
		return nil, err
	}
	return map[string]any{"created": true, "name": strings.TrimSpace(m.in.Name), "key": shape.KeyFingerprint(m.in.Key), "data": out}, nil
}

type channelCopyIn struct {
	SourceID     int    `json:"source_id" jsonschema:"Existing channel ID to copy."`
	Suffix       string `json:"suffix,omitempty" jsonschema:"Name suffix for the copy (default \"_copy\")."`
	ResetBalance *bool  `json:"reset_balance,omitempty" jsonschema:"Reset balance on copy (default true)."`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func channelCopyTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_copy",
		Toolset:     "channel",
		Level:       config.LevelWrite,
		Title:       "Copy an existing channel (two-step)",
		Description: "Clone an existing channel via POST /api/channel/copy/:id after reviewing source metadata.",
		Routes:      []newapi.Route{newapi.RouteChannelGet, newapi.RouteChannelCopy},
	}, func(ctx context.Context, deps tools.Deps, in channelCopyIn) (guard.Result, error) {
		if in.SourceID <= 0 {
			return guard.Result{}, errors.New("source_id must be positive")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "channel_copy", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &channelCopyMutation{
			deps: deps,
			in:   in,
		})
	})
}

type channelCopyMutation struct {
	deps tools.Deps
	in   channelCopyIn
}

func (m *channelCopyMutation) Load(ctx context.Context) (rawChannelDTO, error) {
	var ch rawChannelDTO
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route:  newapi.RouteChannelGet,
		Params: map[string]string{"id": strconv.Itoa(m.in.SourceID)},
	}, &ch)
	return ch, err
}

func (m *channelCopyMutation) Plan(src rawChannelDTO) (guard.PlanResult[rawChannelDTO], error) {
	suffix := m.in.Suffix
	if suffix == "" {
		suffix = "_copy"
	}
	return guard.PlanResult[rawChannelDTO]{
		Next:    src,
		Summary: fmt.Sprintf("Copy channel #%d (%s) -> %s", src.ID, src.Name, src.Name+suffix),
		Changes: []guard.Change{{
			Field:  "channel.copy",
			Before: map[string]any{"source_id": src.ID, "name": src.Name, "type": src.Type, "group": src.Group},
			After:  map[string]any{"new_name": src.Name + suffix},
		}},
	}, nil
}

func (m *channelCopyMutation) Apply(ctx context.Context, _, _ rawChannelDTO) (any, error) {
	q := url.Values{}
	if m.in.Suffix != "" {
		q.Set("suffix", m.in.Suffix)
	}
	if m.in.ResetBalance != nil {
		q.Set("reset_balance", strconv.FormatBool(*m.in.ResetBalance))
	}
	var out any
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route:  newapi.RouteChannelCopy,
		Params: map[string]string{"id": strconv.Itoa(m.in.SourceID)},
		Query:  q,
	}, &out)
	return out, err
}

type channelUpdateIn struct {
	ID           int               `json:"id" jsonschema:"Target channel ID."`
	Name         *string           `json:"name,omitempty" jsonschema:"New channel name."`
	Type         *int              `json:"type,omitempty" jsonschema:"New numeric channel type."`
	BaseURL      *string           `json:"base_url,omitempty" jsonschema:"New base URL (requires channel:sensitive_write)."`
	Key          *string           `json:"key,omitempty" jsonschema:"New upstream API key (Write-Only; requires channel:sensitive_write; redacted in diff)."`
	AddModels    []string          `json:"add_models,omitempty" jsonschema:"Models to add incrementally to the channel's existing models."`
	RemoveModels []string          `json:"remove_models,omitempty" jsonschema:"Models to remove incrementally from the channel's existing models."`
	ReplaceModel []string          `json:"replace_models,omitempty" jsonschema:"Full replacement model list (cannot combine with add_models/remove_models)."`
	AddGroups    []string          `json:"add_groups,omitempty" jsonschema:"Groups to add incrementally."`
	RemoveGroups []string          `json:"remove_groups,omitempty" jsonschema:"Groups to remove incrementally."`
	ReplaceGroup []string          `json:"replace_groups,omitempty" jsonschema:"Full replacement group list."`
	Priority     *int64            `json:"priority,omitempty" jsonschema:"New routing priority."`
	Weight       *uint             `json:"weight,omitempty" jsonschema:"New load-balancing weight."`
	Tag          *string           `json:"tag,omitempty" jsonschema:"New channel tag."`
	Remark       *string           `json:"remark,omitempty" jsonschema:"New channel remark."`
	ModelMapping map[string]string `json:"model_mapping,omitempty" jsonschema:"Replace model_mapping JSON object."`
	ConfirmToken string            `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func channelUpdateTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_update",
		Toolset:     "channel",
		Level:       config.LevelWrite,
		Title:       "Update channel configuration safely (two-step)",
		Description: "Update channel fields via PUT /api/channel/ with incremental add/remove support for models and groups, Write-Only key rotation, Diff preview, and optimistic locking. To enable/disable a channel use channel_set_status instead.",
		Routes:      []newapi.Route{newapi.RouteChannelGet, newapi.RouteChannelUpdate},
	}, func(ctx context.Context, deps tools.Deps, in channelUpdateIn) (guard.Result, error) {
		if in.ID <= 0 {
			return guard.Result{}, errors.New("id must be positive")
		}
		if len(in.ReplaceModel) > 0 && (len(in.AddModels) > 0 || len(in.RemoveModels) > 0) {
			return guard.Result{}, errors.New("cannot combine replace_models with add_models/remove_models")
		}
		if len(in.ReplaceGroup) > 0 && (len(in.AddGroups) > 0 || len(in.RemoveGroups) > 0) {
			return guard.Result{}, errors.New("cannot combine replace_groups with add_groups/remove_groups")
		}
		hashArgs := in
		hashArgs.ConfirmToken = ""
		if hashArgs.Key != nil {
			fp := shape.KeyFingerprint(*hashArgs.Key)
			hashArgs.Key = &fp
		}
		return guard.Run(ctx, deps.Guard, "channel_update", newapi.CallerRefFromContext(ctx), hashArgs, in.ConfirmToken, &channelUpdateMutation{
			deps: deps,
			in:   in,
		})
	})
}

type channelUpdateMutation struct {
	deps    tools.Deps
	in      channelUpdateIn
	payload map[string]any
}

func (m *channelUpdateMutation) Load(ctx context.Context) (rawChannelDTO, error) {
	var ch rawChannelDTO
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route:  newapi.RouteChannelGet,
		Params: map[string]string{"id": strconv.Itoa(m.in.ID)},
	}, &ch)
	return ch, err
}

func applyStringListDelta(current, add, remove, replace []string) ([]string, bool) {
	if len(replace) > 0 {
		var clean []string
		for _, item := range replace {
			t := strings.TrimSpace(item)
			if t != "" && !slices.Contains(clean, t) {
				clean = append(clean, t)
			}
		}
		return clean, !slices.Equal(current, clean)
	}
	next := slices.Clone(current)
	for _, r := range remove {
		t := strings.TrimSpace(r)
		next = slices.DeleteFunc(next, func(v string) bool { return v == t })
	}
	for _, a := range add {
		t := strings.TrimSpace(a)
		if t != "" && !slices.Contains(next, t) {
			next = append(next, t)
		}
	}
	return next, !slices.Equal(current, next)
}

func (m *channelUpdateMutation) Plan(cur rawChannelDTO) (guard.PlanResult[rawChannelDTO], error) {
	patch := map[string]any{"id": cur.ID}
	var changes []guard.Change
	var warnings []string

	if m.in.Name != nil && strings.TrimSpace(*m.in.Name) != cur.Name {
		v := strings.TrimSpace(*m.in.Name)
		patch["name"] = v
		changes = append(changes, guard.Change{Field: "name", Before: cur.Name, After: v})
	}
	chType := cur.Type
	if m.in.Type != nil && *m.in.Type != cur.Type {
		chType = *m.in.Type
		patch["type"] = chType
		changes = append(changes, guard.Change{Field: "type", Before: cur.Type, After: chType})
	}
	if m.in.BaseURL != nil {
		norm, warn := normalizeChannelBaseURL(chType, *m.in.BaseURL)
		if warn != "" {
			warnings = append(warnings, warn)
		}
		curURL := ""
		if cur.BaseURL != nil {
			curURL = *cur.BaseURL
		}
		if norm != curURL {
			patch["base_url"] = norm
			changes = append(changes, guard.Change{Field: "base_url", Before: curURL, After: norm})
		}
	}
	if m.in.Key != nil && strings.TrimSpace(*m.in.Key) != "" {
		patch["key"] = strings.TrimSpace(*m.in.Key)
		changes = append(changes, guard.Change{
			Field:  "key",
			Before: "[REDACTED]",
			After:  shape.KeyFingerprint(*m.in.Key),
		})
	}

	if len(m.in.ReplaceModel) > 0 || len(m.in.AddModels) > 0 || len(m.in.RemoveModels) > 0 {
		curModels := splitCSV(cur.Models)
		nextModels, changed := applyStringListDelta(curModels, m.in.AddModels, m.in.RemoveModels, m.in.ReplaceModel)
		if changed {
			patch["models"] = strings.Join(nextModels, ",")
			changes = append(changes, guard.Change{
				Field:  "models",
				Before: fmt.Sprintf("%d models", len(curModels)),
				After:  fmt.Sprintf("%d models (added=%v removed=%v)", len(nextModels), m.in.AddModels, m.in.RemoveModels),
			})
		}
	}

	if len(m.in.ReplaceGroup) > 0 || len(m.in.AddGroups) > 0 || len(m.in.RemoveGroups) > 0 {
		curGroups := splitCSV(cur.Group)
		nextGroups, changed := applyStringListDelta(curGroups, m.in.AddGroups, m.in.RemoveGroups, m.in.ReplaceGroup)
		if len(nextGroups) == 0 {
			return guard.PlanResult[rawChannelDTO]{}, errors.New("channel must belong to at least one group")
		}
		if changed {
			patch["group"] = strings.Join(nextGroups, ",")
			patch["groups"] = nextGroups
			changes = append(changes, guard.Change{Field: "group", Before: curGroups, After: nextGroups})
		}
	}

	if m.in.Priority != nil {
		var curP int64
		if cur.Priority != nil {
			curP = *cur.Priority
		}
		if *m.in.Priority != curP {
			patch["priority"] = *m.in.Priority
			changes = append(changes, guard.Change{Field: "priority", Before: curP, After: *m.in.Priority})
		}
	}
	if m.in.Weight != nil {
		var curW uint
		if cur.Weight != nil {
			curW = *cur.Weight
		}
		if *m.in.Weight != curW {
			patch["weight"] = *m.in.Weight
			changes = append(changes, guard.Change{Field: "weight", Before: curW, After: *m.in.Weight})
		}
	}
	if m.in.Tag != nil {
		curTag := ""
		if cur.Tag != nil {
			curTag = *cur.Tag
		}
		if *m.in.Tag != curTag {
			patch["tag"] = *m.in.Tag
			changes = append(changes, guard.Change{Field: "tag", Before: curTag, After: *m.in.Tag})
		}
	}
	if m.in.Remark != nil {
		curRem := ""
		if cur.Remark != nil {
			curRem = *cur.Remark
		}
		if *m.in.Remark != curRem {
			patch["remark"] = *m.in.Remark
			changes = append(changes, guard.Change{Field: "remark", Before: curRem, After: *m.in.Remark})
		}
	}
	if m.in.ModelMapping != nil {
		encoded, err := json.Marshal(m.in.ModelMapping)
		if err != nil {
			return guard.PlanResult[rawChannelDTO]{}, err
		}
		curMap := ""
		if cur.ModelMapping != nil {
			curMap = *cur.ModelMapping
		}
		if string(encoded) != curMap {
			patch["model_mapping"] = string(encoded)
			changes = append(changes, guard.Change{Field: "model_mapping", Before: curMap, After: string(encoded)})
		}
	}

	m.payload = patch
	return guard.PlanResult[rawChannelDTO]{
		Next:     cur,
		Summary:  fmt.Sprintf("Update channel #%d (%s): %d change(s)", cur.ID, cur.Name, len(changes)),
		Changes:  changes,
		Warnings: warnings,
	}, nil
}

func (m *channelUpdateMutation) Apply(ctx context.Context, cur, _ rawChannelDTO) (any, error) {
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteChannelUpdate, Body: m.payload}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"channel_id": cur.ID, "name": cur.Name, "updated": true}, nil
}

type channelPriorityReorderIn struct {
	ID           int    `json:"id" jsonschema:"Channel ID to move."`
	TargetID     int    `json:"target_id" jsonschema:"Reference channel ID to place relative to."`
	Position     string `json:"position" jsonschema:"Placement relative to target_id: before or after (descending priority order)."`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func channelPriorityReorderTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_priority_reorder",
		Toolset:     "channel",
		Level:       config.LevelWrite,
		Title:       "Reorder channel routing priority (two-step)",
		Description: "Move a channel before/after another channel in priority order via POST /api/channel/priority/reorder using TokenPower's built-in revision lock and preview mode.",
		Routes:      []newapi.Route{newapi.RouteChannelPriorityOrder, newapi.RouteChannelPriorityReorder},
	}, func(ctx context.Context, deps tools.Deps, in channelPriorityReorderIn) (guard.Result, error) {
		if in.ID <= 0 || in.TargetID <= 0 || in.ID == in.TargetID {
			return guard.Result{}, errors.New("id and target_id must be distinct positive integers")
		}
		pos := strings.ToLower(strings.TrimSpace(in.Position))
		if pos != "before" && pos != "after" {
			return guard.Result{}, errors.New("position must be before or after")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "channel_priority_reorder", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &priorityReorderMutation{
			deps: deps,
			in:   in,
			pos:  pos,
		})
	})
}

type priorityOrderDTO struct {
	Revision string `json:"revision"`
	Changes  []struct {
		ID   int   `json:"id"`
		From int64 `json:"from"`
		To   int64 `json:"to"`
	} `json:"changes"`
}

type priorityReorderMutation struct {
	deps    tools.Deps
	in      channelPriorityReorderIn
	pos     string
	preview priorityOrderDTO
}

func (m *priorityReorderMutation) Load(ctx context.Context) (priorityOrderDTO, error) {
	var order priorityOrderDTO
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteChannelPriorityOrder}, &order); err != nil {
		return order, err
	}
	var prev priorityOrderDTO
	if _, err := m.deps.Client.Do(ctx, newapi.Request{
		Route: newapi.RouteChannelPriorityReorder,
		Body: map[string]any{
			"revision":  order.Revision,
			"id":        m.in.ID,
			"target_id": m.in.TargetID,
			"position":  m.pos,
			"preview":   true,
		},
	}, &prev); err != nil {
		return order, err
	}
	m.preview = prev
	return order, nil
}

func (m *priorityReorderMutation) Plan(cur priorityOrderDTO) (guard.PlanResult[priorityOrderDTO], error) {
	var changes []guard.Change
	for _, c := range m.preview.Changes {
		changes = append(changes, guard.Change{
			Field:  fmt.Sprintf("channel:%d.priority", c.ID),
			Before: c.From,
			After:  c.To,
		})
	}
	return guard.PlanResult[priorityOrderDTO]{
		Next:    cur,
		Summary: fmt.Sprintf("Reorder channel #%d %s #%d (%d priority adjustments)", m.in.ID, m.pos, m.in.TargetID, len(changes)),
		Changes: changes,
	}, nil
}

func (m *priorityReorderMutation) Apply(ctx context.Context, cur, _ priorityOrderDTO) (any, error) {
	var out any
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route: newapi.RouteChannelPriorityReorder,
		Body: map[string]any{
			"revision":  cur.Revision,
			"id":        m.in.ID,
			"target_id": m.in.TargetID,
			"position":  m.pos,
			"preview":   false,
		},
	}, &out)
	return out, err
}

type channelDeleteIn struct {
	IDs          []int  `json:"ids" jsonschema:"One or more disabled channel IDs to delete. Enabled (status=1) channels are ALWAYS rejected; disable first via channel_set_status."`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func channelDeleteTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "channel_delete",
		Toolset:     "channel",
		Level:       config.LevelWrite,
		Title:       "Delete disabled channel(s) (two-step, high-risk guard)",
		Description: "Delete one or more channels. Safety invariant: refuses to delete any currently enabled (status=1) channel; always flags requires_human_approval=true.",
		Routes:      []newapi.Route{newapi.RouteChannelGet, newapi.RouteChannelDelete, newapi.RouteChannelDeleteBatch},
		Destructive: true,
	}, func(ctx context.Context, deps tools.Deps, in channelDeleteIn) (guard.Result, error) {
		if len(in.IDs) == 0 {
			return guard.Result{}, errors.New("ids must not be empty")
		}
		if len(in.IDs) > 20 {
			return guard.Result{}, errors.New("at most 20 channels per delete call")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "channel_delete", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &channelDeleteMutation{
			deps: deps,
			ids:  in.IDs,
		})
	})
}

type channelDeleteMutation struct {
	deps tools.Deps
	ids  []int
}

func (m *channelDeleteMutation) Load(ctx context.Context) ([]rawChannelDTO, error) {
	var loaded []rawChannelDTO
	for _, id := range m.ids {
		if id <= 0 {
			return nil, fmt.Errorf("invalid channel id %d", id)
		}
		var ch rawChannelDTO
		if _, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteChannelGet,
			Params: map[string]string{"id": strconv.Itoa(id)},
		}, &ch); err != nil {
			return nil, err
		}
		loaded = append(loaded, ch)
	}
	return loaded, nil
}

func (m *channelDeleteMutation) Plan(channels []rawChannelDTO) (guard.PlanResult[[]rawChannelDTO], error) {
	var changes []guard.Change
	for _, ch := range channels {
		if ch.Status == 1 {
			return guard.PlanResult[[]rawChannelDTO]{}, fmt.Errorf("refused: channel #%d (%s) is currently ENABLED (status=1); disable it via channel_set_status before deleting", ch.ID, ch.Name)
		}
		changes = append(changes, guard.Change{
			Field:  fmt.Sprintf("channel.delete:#%d", ch.ID),
			Before: map[string]any{"name": ch.Name, "type": ch.Type, "status": ch.Status, "group": ch.Group, "model_count": len(splitCSV(ch.Models))},
			After:  nil,
		})
	}
	return guard.PlanResult[[]rawChannelDTO]{
		Next:                  channels,
		Summary:               fmt.Sprintf("Permanently delete %d disabled channel(s)", len(changes)),
		Changes:               changes,
		Warnings:              []string{"Channel deletion is irreversible and requires human confirmation."},
		RequiresHumanApproval: true,
	}, nil
}

func (m *channelDeleteMutation) Apply(ctx context.Context, channels, _ []rawChannelDTO) (any, error) {
	if len(channels) == 1 {
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteChannelDelete,
			Params: map[string]string{"id": strconv.Itoa(channels[0].ID)},
		}, nil)
		return map[string]any{"deleted_id": channels[0].ID}, err
	}
	ids := make([]int, 0, len(channels))
	for _, ch := range channels {
		ids = append(ids, ch.ID)
	}
	var out any
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route: newapi.RouteChannelDeleteBatch,
		Body:  map[string]any{"ids": ids},
	}, &out)
	return map[string]any{"deleted_ids": ids, "result": out}, err
}
