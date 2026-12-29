package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/mcp-server/internal/cache"
	"github.com/QuantumNous/new-api/mcp-server/internal/catalog"
	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"github.com/QuantumNous/new-api/mcp-server/internal/server"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeTokenPower struct {
	mu                     sync.Mutex
	priceBookGetCount      int
	priceBookItemsUpserted []map[string]any
	channelCreateBody      map[string]any
	channelUpdateBody      map[string]any
	channelDeletedID       string
	optionUpdates          map[string]string
	modelPricingPatchBody  map[string]any
	lastAuditQuery         string
	channels               map[string]map[string]any
	options                map[string]string
}

func newFakeTokenPower() *fakeTokenPower {
	return &fakeTokenPower{
		optionUpdates: map[string]string{},
		channels: map[string]map[string]any{
			"1": {
				"id": 1, "name": "live-openai", "type": 1, "status": 1,
				"group": "default", "models": "gpt-5,gpt-6", "base_url": "https://api.example.com",
				"setting":         `{"proxy":"http://user:supersecret@proxy.internal:8080"}`,
				"header_override": `{"Authorization":"Bearer raw-secret","X-Custom":"ok"}`,
			},
			"2": {
				"id": 2, "name": "disabled-test", "type": 1, "status": 2,
				"group": "default", "models": "gpt-5",
			},
		},
		options: map[string]string{
			"GroupRatio":                      `{"default":1}`,
			"group_ratio_setting.group_ratio": `{"default":1}`,
			"TopupGroupRatio":                 `{"default":1}`,
			"UserUsableGroups":                `{"default":"Default group"}`,
		},
	}
}

func (f *fakeTokenPower) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f.mu.Lock()
		defer f.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			_, _ = w.Write([]byte(`{"success":true,"data":{"version":"v1.0.0-mozia","start_time":1767000000,"system_name":"TokenPower"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/self":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":1,"username":"moziaadmin","role":100}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/audit":
			f.lastAuditQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"success":true,"data":{"page":1,"page_size":20,"total":1,"items":[{"id":10,"created_at":1767000100,"username":"moziaadmin","category":"operation","action":"channel.update","token_ref":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","method":"PUT","route":"/api/channel/","status":200,"success":true,"content":"ok"}]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/mozia/price-books/":
			f.priceBookGetCount++
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":1,"code":"platform_default","name":"Default","is_default":true,"default_official_discount":1.0,"enabled":true,"items":[{"price_book_id":1,"group_name":"","model_name":"claude-opus-5","mode":"official_discount","official_discount":0.45}]},{"id":4,"code":"ka1","name":"KA1","is_default":false,"default_official_discount":0.9,"enabled":true,"items":[]}]}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/mozia/price-books/") && strings.HasSuffix(r.URL.Path, "/items"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			body["_path"] = r.URL.Path
			f.priceBookItemsUpserted = append(f.priceBookItemsUpserted, body)
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/option/model_pricing":
			_, _ = w.Write([]byte(`{"success":true,"data":{"empty_version":"empty_v0","entries":[{"model_name":"glm-5.4","version":"ver_abc123","configured":{"ModelRatio":1.0}}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/option/model_pricing/preview":
			_, _ = w.Write([]byte(`{"success":true,"data":{"effective":{"ModelRatio":1.2}}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/option/model_pricing":
			_ = json.NewDecoder(r.Body).Decode(&f.modelPricingPatchBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"updated_models":["glm-5.4"]}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/channel/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/channel/")
			if ch, ok := f.channels[id]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": ch})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/channel/":
			_ = json.NewDecoder(r.Body).Decode(&f.channelCreateBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":99}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/channel/":
			_ = json.NewDecoder(r.Body).Decode(&f.channelUpdateBody)
			_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/channel/"):
			f.channelDeletedID = strings.TrimPrefix(r.URL.Path, "/api/channel/")
			_, _ = w.Write([]byte(`{"success":true,"data":null}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/option/":
			rows := make([]map[string]string, 0, len(f.options))
			for k, v := range f.options {
				rows = append(rows, map[string]string{"key": k, "value": v})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": rows})
		case r.Method == http.MethodPut && r.URL.Path == "/api/option/":
			var body struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.optionUpdates[body.Key] = body.Value
			f.options[body.Key] = body.Value
			_, _ = w.Write([]byte(`{"success":true,"data":null}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"message":"not found"}`))
		}
	})
}

func mcpCall(t *testing.T, url, pat, tool string, args map[string]any) (string, bool) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, url+"/mcp", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if pat != "" {
		req.Header.Set("Authorization", "Bearer "+pat)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "body: %s", string(body))

	// Parse either JSON or SSE data frame
	jsonBytes := body
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for line := range strings.SplitSeq(string(body), "\n") {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				trimmed := strings.TrimSpace(data)
				if strings.HasPrefix(trimmed, "{") {
					jsonBytes = []byte(trimmed)
				}
			}
		}
	}
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(jsonBytes, &rpc), "raw: %s", string(jsonBytes))
	require.Nil(t, rpc.Error)
	require.NotEmpty(t, rpc.Result.Content)
	return rpc.Result.Content[0].Text, rpc.Result.IsError
}

func TestMCPHTTPIntegrationWorkflowsAndSafety(t *testing.T) {
	fake := newFakeTokenPower()
	upstream := httptest.NewServer(fake.handler())
	defer upstream.Close()

	cfg, err := config.Load(func(k string) (string, bool) {
		m := map[string]string{
			"NEWAPI_BASE_URL":    upstream.URL,
			"MCP_TRANSPORT":      "http",
			"MCP_ALLOW":          "write",
			"MCP_CONFIRM_SECRET": "abcdefghijklmnopqrstuvwxyz012345",
			"MCP_UPSTREAM_RPS":   "100",
			"MCP_UPSTREAM_BURST": "100",
			"MCP_CACHE_TTL":      "30s",
		}
		v, ok := m[k]
		return v, ok
	})
	require.NoError(t, err)

	metrics := obs.NewMetrics()
	deps := tools.Deps{
		Client:         newapi.NewHTTPClient(cfg.BaseURL, cfg.UpstreamRPS, cfg.UpstreamBurst, cfg.UpstreamTimeout, metrics),
		Guard:          guard.New(cfg.ConfirmSecret, cfg.ConfirmTTL),
		Cache:          cache.New(cfg.CacheTTL),
		Config:         cfg,
		ServerRevision: "test-sha",
		Metrics:        metrics,
	}
	mcpSrv := server.NewMCPServer(catalog.Filtered(cfg), deps, obs.NewLogger("error", io.Discard))
	mcpHTTP := httptest.NewServer(server.NewHTTPMux(mcpSrv, deps, obs.NewLogger("error", io.Discard)))
	defer mcpHTTP.Close()

	pat := "nap_test_bot_token_1234567890"

	t.Run("unauthenticated /mcp rejected with 401 before SDK", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, mcpHTTP.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})

	t.Run("healthz, readyz, and metrics endpoints", func(t *testing.T) {
		for _, ep := range []string{"/healthz", "/readyz", "/metrics"} {
			resp, err := http.Get(mcpHTTP.URL + ep)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode, ep)
		}
	})

	t.Run("audit_search locks end_timestamp and sends caller exclude_token_ref", func(t *testing.T) {
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "audit_search", map[string]any{"exclude_self": true})
		require.False(t, isErr, text)
		assert.Contains(t, text, "anchor_end_timestamp")
		assert.Contains(t, fake.lastAuditQuery, "exclude_token_ref="+obs.TokenFingerprint(pat))
		assert.Contains(t, fake.lastAuditQuery, "end_timestamp=")
	})

	t.Run("channel_get masks proxy and header secrets", func(t *testing.T) {
		text, isErr := mcpCall(t, mcpHTTP.URL, pat, "channel_get", map[string]any{"id": 1})
		require.False(t, isErr, text)
		assert.NotContains(t, text, "supersecret")
		assert.NotContains(t, text, "raw-secret")
		assert.Contains(t, text, "REDACTED")
	})

	t.Run("mozia_pricebook_items_batch_upsert detects group overlap, warns on extreme discount, caches and invalidates", func(t *testing.T) {
		// Populate cache twice -> only 1 upstream GET.
		_, isErr := mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_list", map[string]any{})
		require.False(t, isErr)
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_list", map[string]any{})
		require.False(t, isErr)
		assert.Equal(t, 1, fake.priceBookGetCount)

		args := map[string]any{
			"items": []map[string]any{{
				"price_book_ids":    []int{1, 4},
				"group_scope":       "default",
				"model_names":       []string{"claude-opus-5", "gpt-6"},
				"official_discount": 0.03, // extreme < 0.05 -> requires_human_approval
			}},
		}
		prevText, isErr := mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_items_batch_upsert", args)
		require.False(t, isErr, prevText)
		var prev guard.Result
		require.NoError(t, json.Unmarshal([]byte(prevText), &prev))
		assert.Equal(t, "preview", prev.Status)
		assert.True(t, prev.RequiresHumanApproval)
		assert.Len(t, prev.Changes, 4)
		assert.NotEmpty(t, prev.Warnings)
		assert.Empty(t, fake.priceBookItemsUpserted)

		args["confirm_token"] = prev.ConfirmToken
		appText, isErr := mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_items_batch_upsert", args)
		require.False(t, isErr, appText)
		assert.Len(t, fake.priceBookItemsUpserted, 4)

		// Cache must be invalidated after write.
		before := fake.priceBookGetCount
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "mozia_pricebook_list", map[string]any{})
		require.False(t, isErr)
		assert.Equal(t, before+1, fake.priceBookGetCount)
	})

	t.Run("model_pricing_batch_update auto-attaches expected_version", func(t *testing.T) {
		args := map[string]any{
			"changes": []map[string]any{{
				"model_name": "glm-5.4",
				"pricing":    map[string]any{"ModelRatio": 1.2},
			}},
		}
		prevText, isErr := mcpCall(t, mcpHTTP.URL, pat, "model_pricing_batch_update", args)
		require.False(t, isErr, prevText)
		var prev guard.Result
		require.NoError(t, json.Unmarshal([]byte(prevText), &prev))
		args["confirm_token"] = prev.ConfirmToken
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "model_pricing_batch_update", args)
		require.False(t, isErr)
		changes, ok := fake.modelPricingPatchBody["changes"].([]any)
		require.True(t, ok)
		require.Len(t, changes, 1)
		first := changes[0].(map[string]any)
		assert.Equal(t, "ver_abc123", first["expected_version"])
	})

	t.Run("channel_create strips /v1, hides raw key, and channel_delete blocks enabled channel", func(t *testing.T) {
		createArgs := map[string]any{
			"name":     "openai-new",
			"type":     1,
			"key":      "sk-super-secret-upstream-key",
			"models":   []string{"gpt-6", "gpt-6-mini"},
			"base_url": "https://relay.example.com/v1",
		}
		prevText, isErr := mcpCall(t, mcpHTTP.URL, pat, "channel_create", createArgs)
		require.False(t, isErr, prevText)
		assert.NotContains(t, prevText, "sk-super-secret-upstream-key")
		var prev guard.Result
		require.NoError(t, json.Unmarshal([]byte(prevText), &prev))
		createArgs["confirm_token"] = prev.ConfirmToken
		appText, isErr := mcpCall(t, mcpHTTP.URL, pat, "channel_create", createArgs)
		require.False(t, isErr, appText)
		assert.NotContains(t, appText, "sk-super-secret-upstream-key")
		assert.Equal(t, "single", fake.channelCreateBody["mode"])
		chObj := fake.channelCreateBody["channel"].(map[string]any)
		assert.Equal(t, "https://relay.example.com", chObj["base_url"])
		assert.Equal(t, "gpt-6,gpt-6-mini", chObj["models"])

		// Enabled channel #1 delete MUST be refused.
		errText, isErr := mcpCall(t, mcpHTTP.URL, pat, "channel_delete", map[string]any{"ids": []int{1}})
		assert.True(t, isErr)
		assert.Contains(t, errText, "ENABLED")

		// Disabled channel #2 delete previews with requires_human_approval=true and succeeds on confirm.
		delArgs := map[string]any{"ids": []int{2}}
		delPrevText, isErr := mcpCall(t, mcpHTTP.URL, pat, "channel_delete", delArgs)
		require.False(t, isErr, delPrevText)
		var delPrev guard.Result
		require.NoError(t, json.Unmarshal([]byte(delPrevText), &delPrev))
		assert.True(t, delPrev.RequiresHumanApproval)
		delArgs["confirm_token"] = delPrev.ConfirmToken
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "channel_delete", delArgs)
		require.False(t, isErr)
		assert.Equal(t, "2", fake.channelDeletedID)
	})

	t.Run("group_config_upsert syncs all 4 options and option_patch rejects empty key", func(t *testing.T) {
		errText, isErr := mcpCall(t, mcpHTTP.URL, pat, "option_patch", map[string]any{"key": "   ", "scalar_value": "x"})
		assert.True(t, isErr)
		assert.Contains(t, errText, "empty")

		errText, isErr = mcpCall(t, mcpHTTP.URL, pat, "option_patch", map[string]any{"key": "GroupRatio", "scalar_value": "{}"})
		assert.True(t, isErr)
		assert.Contains(t, errText, "json_set")

		grpArgs := map[string]any{
			"group":       "Claude-Official",
			"ratio":       1.0,
			"description": "Official Claude route",
		}
		prevText, isErr := mcpCall(t, mcpHTTP.URL, pat, "group_config_upsert", grpArgs)
		require.False(t, isErr, prevText)
		var prev guard.Result
		require.NoError(t, json.Unmarshal([]byte(prevText), &prev))
		grpArgs["confirm_token"] = prev.ConfirmToken
		_, isErr = mcpCall(t, mcpHTTP.URL, pat, "group_config_upsert", grpArgs)
		require.False(t, isErr)
		for _, k := range []string{"GroupRatio", "group_ratio_setting.group_ratio", "TopupGroupRatio", "UserUsableGroups"} {
			assert.Contains(t, fake.optionUpdates[k], `"default"`, "must preserve existing default group in %s", k)
			assert.Contains(t, fake.optionUpdates[k], `"Claude-Official"`, "must add new group in %s", k)
		}
	})
}

func TestConfigRejectsUnsafeCombinations(t *testing.T) {
	_, err := config.Load(func(k string) (string, bool) {
		m := map[string]string{
			"NEWAPI_BASE_URL": "http://127.0.0.1:3000",
			"MCP_TRANSPORT":   "http",
			"NEWAPI_PAT":      "nap_forbidden_in_http",
		}
		v, ok := m[k]
		return v, ok
	})
	require.ErrorContains(t, err, "must not be set in http mode")

	_, err = config.Load(func(k string) (string, bool) {
		m := map[string]string{
			"NEWAPI_BASE_URL":    "http://127.0.0.1:3000",
			"MCP_CONFIRM_SECRET": "too-short",
		}
		v, ok := m[k]
		return v, ok
	})
	require.ErrorContains(t, err, "at least 32 bytes")
}
