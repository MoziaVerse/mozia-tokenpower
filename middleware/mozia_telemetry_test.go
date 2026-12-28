package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestMoziaTelemetry_StripsHeaders_CapturesSSE_AndBatchesGzip(t *testing.T) {
	const secret = "test-shared-secret-0123456789abcdef"
	const rawKey = "fixtureA0001"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)

	var (
		mu             sync.Mutex
		receivedEvents []*MoziaTelemetryEvent
		authHeader     string
		encodingHeader string
	)
	receivedCh := make(chan struct{}, 1)

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/gateway/policy":
			if r.Header.Get("Authorization") != "Bearer "+secret {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []MoziaPolicyEntry{{
					KeyID:          "key_abc",
					Fingerprint:    fp,
					MemberCode:     "alice",
					CaptureLevel:   "prompt_and_reply",
					DefaultProject: "PROJ-0001",
				}},
			})
		case "/v1/gateway/events":
			mu.Lock()
			authHeader = r.Header.Get("Authorization")
			encodingHeader = r.Header.Get("Content-Encoding")
			mu.Unlock()
			var reader io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				gz, err := gzip.NewReader(r.Body)
				if err != nil {
					t.Errorf("gzip reader: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer gz.Close()
				reader = gz
			}
			var batch struct {
				Events []*MoziaTelemetryEvent `json:"events"`
			}
			if err := json.NewDecoder(reader).Decode(&batch); err != nil {
				t.Errorf("decode batch: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			receivedEvents = append(receivedEvents, batch.Events...)
			mu.Unlock()
			select {
			case receivedCh <- struct{}{}:
			default:
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer receiver.Close()

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:              true,
		IngestURL:            receiver.URL + "/v1/gateway/events",
		PolicyURL:            receiver.URL + "/v1/gateway/policy",
		TelemetrySecret:      secret,
		PolicyRefreshSeconds: 60,
		HTTPTimeoutMS:        2000,
		QueueSize:            64,
		MaxBodyBytes:         65536,
		BatchSize:            10,
		FlushIntervalMS:      100,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, receiver.Client())
	if err := rt.SyncPolicyOnce(context.Background()); err != nil {
		t.Fatalf("SyncPolicyOnce: %v", err)
	}
	rt.Start()
	defer rt.Stop()

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	engine.Any("/p/:project/*proxyPath", MoziaProjectPrefixProxy(engine))

	var upstreamHeaders http.Header
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))
	v1.POST("/responses", func(c *gin.Context) {
		upstreamHeaders = c.Request.Header.Clone()
		body, _ := io.ReadAll(c.Request.Body)
		if !bytes.Contains(body, []byte("hello from user")) {
			t.Errorf("downstream handler did not receive intact request body: %s", string(body))
		}
		c.Header("Content-Type", "text/event-stream")
		c.Header("X-Oneapi-Request-Id", "req-gw-001")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hi \"}\n\n"))
		c.Writer.Flush()
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"there!\"}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":42,\"input_tokens_details\":{\"cached_tokens\":10},\"output_tokens\":7,\"output_tokens_details\":{\"reasoning_tokens\":3}}}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: [DONE]\n\n"))
	})

	req := httptest.NewRequest(http.MethodPost, "/p/mozia-erp/v1/responses",
		strings.NewReader(`{"model":"gpt-6.3-astra","reasoning":{"effort":"high"},"tools":[{"name":"bash"}],"input":[{"role":"user","content":"hello from user"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mozia-Repo", "MoziaVerse/mozia-erp")
	req.Header.Set("X-Mozia-Repo-Scope", "company")
	req.Header.Set("X-Mozia-Subdir", "telemetry")
	req.Header.Set("X-Mozia-Branch", "main")
	req.Header.Set("X-Mozia-Commit", "a1b2c3d4")
	req.Header.Set("X-Mozia-Worktree", "0")
	req.Header.Set("X-Mozia-Session", "0123456789abcdef0123456789abcdef")
	req.Header.Set("X-Mozia-Agent", "codex")
	req.Header.Set("X-Mozia-Subagent", "research")
	req.Header.Set("X-Mozia-Caller", "t3-code")
	req.Header.Set("X-Mozia-Device", "abcdef0123456789abcdef01")
	req.Header.Set("X-Mozia-Plugin", "0.4.0")
	req.Header.Set("X-Mozia-Client-Ts", "1766560000000")
	req.Header.Set("X-Mozia-Scene", "feishu-bot")
	req.Header.Set("X-Mozia-Ref", "quarterly-review")
	req.Header.Set("X-Mozia-Extra-Workflow", "approval-assist")
	req.Header.Set("X-Mozia-Extra-Secret", "sk-shouldNotBeCaptured12345")

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	for k := range upstreamHeaders {
		if strings.HasPrefix(strings.ToLower(k), "x-mozia-") {
			t.Fatalf("leaked X-Mozia header upstream: %s", k)
		}
	}

	select {
	case <-receivedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for async telemetry batch")
	}

	mu.Lock()
	defer mu.Unlock()
	if authHeader != "Bearer "+secret {
		t.Fatalf("unexpected auth header: %q", authHeader)
	}
	if encodingHeader != "gzip" {
		t.Fatalf("expected gzip encoding, got %q", encodingHeader)
	}
	if len(receivedEvents) != 1 {
		t.Fatalf("expected 1 event, got %d", len(receivedEvents))
	}
	ev := receivedEvents[0]
	if ev.MemberCode != "alice" || ev.Model != "gpt-6.3-astra" || ev.Protocol != "responses" {
		t.Fatalf("unexpected core fields: %+v", ev)
	}
	if ev.Context.Repo != "MoziaVerse/mozia-erp" || ev.Context.URLProjectTag != "mozia-erp" || ev.Context.Subagent != "research" || ev.Context.Branch != "main" {
		t.Fatalf("unexpected context fields: %+v", ev.Context)
	}
	if ev.Context.Scene != "feishu-bot" || ev.Context.Ref != "quarterly-review" {
		t.Fatalf("expected generic scene/ref headers captured, got scene=%q ref=%q", ev.Context.Scene, ev.Context.Ref)
	}
	if ev.Context.Extra["workflow"] != "approval-assist" {
		t.Fatalf("expected X-Mozia-Extra-Workflow captured, got %+v", ev.Context.Extra)
	}
	if _, leaked := ev.Context.Extra["secret"]; leaked {
		t.Fatalf("expected secret-like extra header to be rejected, got %+v", ev.Context.Extra)
	}
	if ev.InputTokens == nil || *ev.InputTokens != 42 || ev.OutputTokens == nil || *ev.OutputTokens != 7 || ev.CachedTokens == nil || *ev.CachedTokens != 10 || ev.ReasoningTokens == nil || *ev.ReasoningTokens != 3 {
		t.Fatalf("unexpected usage: in=%v out=%v cache=%v reason=%v", ev.InputTokens, ev.OutputTokens, ev.CachedTokens, ev.ReasoningTokens)
	}
	if ev.FirstTextMS == nil {
		t.Fatalf("expected non-nil FirstTextMS")
	}
	if len(ev.ResponseParts) != 1 || ev.ResponseParts[0].Text != "Hi there!" {
		t.Fatalf("expected single authoritative ResponseParts 'Hi there!', got %+v", ev.ResponseParts)
	}
	if ev.ResponseText != "" || ev.ResponseBody != "" {
		t.Fatalf("expected deduplicated SSE reply payload (no duplicate ResponseText/ResponseBody), got text=%q body=%q", ev.ResponseText, ev.ResponseBody)
	}
	if !strings.Contains(ev.RequestBody, "hello from user") {
		t.Fatalf("expected captured request body, got %q", ev.RequestBody)
	}
}

func TestMoziaTelemetry_AntiLoopBypass_WhitelistMiss_AndBackpressureDrop(t *testing.T) {
	const secret = "bypass-secret-abcdef0123456789"
	const rawKey = "fixtureWhitelisted01"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:         true,
		TelemetrySecret: secret,
		QueueSize:       2, // tiny queue to test non-blocking drop
		MaxBodyBytes:    4096,
		BatchSize:       10,
		FlushIntervalMS: 1000,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{
		KeyID:        "key_1",
		Fingerprint:  fp,
		MemberCode:   "bob",
		CaptureLevel: "metrics_only",
	}})

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", c.GetHeader("X-Test-Key"))
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))
	v1.POST("/chat/completions", func(c *gin.Context) {
		if c.GetHeader("X-Mozia-Internal-Bypass") != "" {
			t.Errorf("X-Mozia-Internal-Bypass leaked upstream")
		}
		c.JSON(http.StatusOK, gin.H{"usage": gin.H{"prompt_tokens": 5, "completion_tokens": 3}})
	})

	// 1. Valid HMAC internal bypass -> bypassed, NOT enqueued
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-6"}`))
	req1.Header.Set("X-Test-Key", rawKey)
	req1.Header.Set("X-Mozia-Internal-Bypass", SignMoziaInternalBypass(secret, time.Now()))
	w1 := httptest.NewRecorder()
	engine.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("bypassed request failed: %d", w1.Code)
	}
	if rt.Stats().BypassedTotal != 1 || rt.Stats().EnqueuedTotal != 0 {
		t.Fatalf("expected bypassed=1 enqueued=0, got %+v", rt.Stats())
	}

	// 2. Non-whitelisted key -> NOT enqueued
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-6"}`))
	req2.Header.Set("X-Test-Key", "notInWhitelist999")
	w2 := httptest.NewRecorder()
	engine.ServeHTTP(w2, req2)
	if rt.Stats().EnqueuedTotal != 0 {
		t.Fatalf("non-whitelisted key should not enqueue: %+v", rt.Stats())
	}

	// 3. Forged/expired bypass + whitelisted key -> enqueued; 3rd request overflows queue(2) and drops cleanly
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-6","messages":[{"role":"user","content":"secret"}]}`))
		req.Header.Set("X-Test-Key", rawKey)
		req.Header.Set("X-Mozia-Internal-Bypass", "100.invalid")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d failed: %d", i, w.Code)
		}
	}
	stats := rt.Stats()
	if stats.EnqueuedTotal != 2 || stats.DroppedTotal != 1 {
		t.Fatalf("expected enqueued=2 dropped=1, got %+v", stats)
	}
	// Verify metrics_only stripped request/response bodies
	ev := <-rt.queue
	if ev.RequestBody != "" || ev.ResponseBody != "" || ev.ResponseText != "" {
		t.Fatalf("metrics_only must not capture request/response bodies: %+v", ev)
	}
}

func TestMoziaTelemetry_StalePolicyRetainedOnERPOutage(t *testing.T) {
	const secret = "outage-secret"
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting {
		return system_setting.MoziaTelemetrySetting{
			Enabled:         true,
			PolicyURL:       "http://127.0.0.1:1/unreachable",
			TelemetrySecret: secret,
			HTTPTimeoutMS:   200,
			QueueSize:       16,
		}
	}, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{KeyID: "k1", Fingerprint: "abc", MemberCode: "dev"}})

	err := rt.SyncPolicyOnce(context.Background())
	if err == nil {
		t.Fatalf("expected error on unreachable policy URL")
	}
	if rt.Stats().WhitelistCount != 1 || rt.Stats().LastPolicyError == "" {
		t.Fatalf("expected stale cache preserved + error recorded, got %+v", rt.Stats())
	}
}

func TestMoziaTelemetry_FullProtocolCapture_LeanImages_AndNativeHeaders(t *testing.T) {
	const rawKey = "fixtureFullProto01"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)
	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:      true,
		QueueSize:    16,
		MaxBodyBytes: 8192,
		BatchSize:    10,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{
		KeyID:        "key_full",
		Fingerprint:  fp,
		MemberCode:   "carol",
		CaptureLevel: "prompt_and_reply",
	}})

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))

	// 1. Anthropic SSE: thinking_delta + tool_use + text_delta + native session header preserved upstream
	var seenNativeHeader string
	v1.POST("/messages", func(c *gin.Context) {
		seenNativeHeader = c.GetHeader("x-claude-code-session-id")
		if c.GetHeader("X-Mozia-Work-Dir") != "" {
			t.Errorf("X-Mozia-Work-Dir leaked upstream")
		}
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"Check SQL\"}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"Bash\"}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"text_delta\",\"text\":\"Done.\"}}\n\n"))
	})

	// 2. Chat Completions SSE: reasoning_content + streamed tool_calls + large base64 image in request
	v1.POST("/chat/completions", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"id\":\"chatcmpl_1\",\"choices\":[{\"delta\":{\"reasoning_content\":\"plan step\"}}]}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"id\":\"chatcmpl_1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_9\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"file\\\":\"}}]}}]}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"id\":\"chatcmpl_1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"a.go\\\"}\"}}]}}]}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"id\":\"chatcmpl_1\",\"choices\":[{\"delta\":{\"content\":\"Fixed\"}}]}\n\n"))
		_, _ = c.Writer.Write([]byte("data: [DONE]\n\n"))
	})

	// 3. Gemini SSE: multi-part thought + text + functionCall in one event
	v1beta := engine.Group("/v1beta")
	v1beta.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1beta.Use(MoziaTelemetryCaptureWithRuntime(rt))
	v1beta.POST("/models/:action", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"thought\":true,\"text\":\"think fast\"},{\"text\":\"part1 \"},{\"text\":\"part2\"},{\"functionCall\":{\"name\":\"grep\",\"args\":{\"q\":\"foo\"}}}]}}]}\n\n"))
	})

	// Fire Anthropic request
	req1 := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-opus-4-6","messages":[{"role":"user","content":"hi"}]}`))
	req1.Header.Set("x-claude-code-session-id", "cc-sess-999")
	req1.Header.Set("x-claude-code-agent-id", "sub-explorer")
	req1.Header.Set("X-Mozia-Work-Dir", "%E5%A2%A8%E6%99%BAERP")
	w1 := httptest.NewRecorder()
	engine.ServeHTTP(w1, req1)
	if seenNativeHeader != "cc-sess-999" {
		t.Fatalf("native session header should pass upstream untouched, got %q", seenNativeHeader)
	}
	ev1 := <-rt.queue
	expectedNativeHashSum := sha256.Sum256([]byte("mozia-session-v1:cc-sess-999"))
	expectedNativeHash := hex.EncodeToString(expectedNativeHashSum[:])[:32]
	if ev1.Context.NativeSession != expectedNativeHash || ev1.Context.NativeAgent != "claude" || ev1.Context.NativeSubagent != "sub-explorer" || ev1.Context.WorkDir != "%E5%A2%A8%E6%99%BAERP" {
		t.Fatalf("unexpected native/workdir context: got %+v want NativeSession=%q", ev1.Context, expectedNativeHash)
	}
	if len(ev1.ResponseParts) != 3 || ev1.ResponseParts[0].Kind != "thinking" || ev1.ResponseParts[1].Kind != "tool_use" || ev1.ResponseParts[1].Name != "Bash" || ev1.ResponseParts[2].Text != "Done." {
		t.Fatalf("unexpected Anthropic response parts: %+v", ev1.ResponseParts)
	}

	// Fire Chat request with 20 KiB inline base64 image BEFORE user prompt (> MaxBodyBytes 8192!)
	bigImg := "data:image/png;base64," + strings.Repeat("A", 20000)
	chatBody := `{"model":"gpt-6.3","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + bigImg + `"}},{"type":"text","text":"Keep this user prompt intact!"}]}]}`
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatBody))
	w2 := httptest.NewRecorder()
	engine.ServeHTTP(w2, req2)
	ev2 := <-rt.queue
	if !strings.Contains(ev2.RequestBody, "Keep this user prompt intact!") || strings.Contains(ev2.RequestBody, strings.Repeat("A", 500)) {
		t.Fatalf("leanTelemetryJSON failed to strip base64 image before truncation: len=%d", len(ev2.RequestBody))
	}
	if len(ev2.ResponseParts) != 3 || ev2.ResponseParts[0].Kind != "thinking" || ev2.ResponseParts[1].Name != "Read" || ev2.ResponseParts[1].Text != `{"file":"a.go"}` || ev2.ResponseParts[2].Text != "Fixed" {
		t.Fatalf("unexpected Chat response parts: %+v", ev2.ResponseParts)
	}

	// Fire Gemini request
	req3 := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	w3 := httptest.NewRecorder()
	engine.ServeHTTP(w3, req3)
	ev3 := <-rt.queue
	if len(ev3.ResponseParts) != 3 || ev3.ResponseParts[0].Kind != "thinking" || ev3.ResponseParts[1].Text != "part1 part2" || ev3.ResponseParts[2].Kind != "tool_use" {
		t.Fatalf("unexpected Gemini parts: parts=%+v", ev3.ResponseParts)
	}
	if ev3.ResponseText != "" {
		t.Fatalf("expected empty duplicate ResponseText when ResponseParts populated, got %q", ev3.ResponseText)
	}
}

func TestMoziaTelemetry_HighWaterDegradation_ByteCeiling_AndEarlyBatchFlush(t *testing.T) {
	// 1. High-water 70% degradation strips body while keeping metrics intact; byte ceiling drops at 100%.
	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:       true,
		QueueSize:     10,
		MaxQueueBytes: 4096, // small byte budget
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)

	// Event 1 (~1500B < 70% of 4096=2867): kept full
	e1 := &MoziaTelemetryEvent{TraceID: "1", SpanID: "1", CaptureLevel: "prompt_and_reply", RequestBody: strings.Repeat("x", 1000)}
	if !rt.Enqueue(e1) {
		t.Fatalf("e1 should enqueue")
	}
	if e1.RequestBody == "" {
		t.Fatalf("e1 should retain RequestBody below 70%% watermark")
	}

	// Event 2 (~1500B, cumulative ~3000B >= 70% of 4096): degraded to metrics_only, still enqueued!
	e2 := &MoziaTelemetryEvent{TraceID: "2", SpanID: "2", CaptureLevel: "prompt_and_reply", RequestBody: strings.Repeat("y", 1500)}
	if !rt.Enqueue(e2) {
		t.Fatalf("e2 should enqueue after graceful degradation")
	}
	if e2.RequestBody != "" || e2.CaptureLevel != "metrics_only" {
		t.Fatalf("expected e2 degraded to metrics_only, got level=%q bodyLen=%d", e2.CaptureLevel, len(e2.RequestBody))
	}
	if rt.Stats().DegradedTotal != 1 {
		t.Fatalf("expected degraded_total=1, got %d", rt.Stats().DegradedTotal)
	}

	// 2. MaxBatchBytes triggers early flush before BatchSize is reached.
	var (
		mu         sync.Mutex
		batchSizes []int
	)
	doneCh := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gz.Close()
		var payload struct {
			Events []*MoziaTelemetryEvent `json:"events"`
		}
		_ = json.NewDecoder(gz).Decode(&payload)
		mu.Lock()
		batchSizes = append(batchSizes, len(payload.Events))
		mu.Unlock()
		doneCh <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	rt2 := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting {
		return system_setting.MoziaTelemetrySetting{
			Enabled:         true,
			IngestURL:       srv.URL,
			TelemetrySecret: "sec",
			HTTPTimeoutMS:   2000,
			QueueSize:       32,
			MaxQueueBytes:   10 << 20,
			BatchSize:       50,   // huge count cap
			MaxBatchBytes:   3000, // small byte cap -> forces split!
			FlushIntervalMS: 2000,
		}
	}, srv.Client())
	rt2.Start()
	defer rt2.Stop()

	for i := 0; i < 4; i++ {
		rt2.Enqueue(&MoziaTelemetryEvent{TraceID: "t", SpanID: "s", RequestBody: strings.Repeat("z", 1200)})
	}
	deadline := time.After(3 * time.Second)
	for received := 0; received < 2; {
		select {
		case <-doneCh:
			received++
		case <-deadline:
			t.Fatalf("expected >=2 byte-capped batches, got %v", batchSizes)
		}
	}
	mu.Lock()
	if len(batchSizes) < 2 {
		t.Fatalf("expected batch split by MaxBatchBytes, got %v", batchSizes)
	}
	mu.Unlock()
}

func TestMoziaTelemetry_Retry503_NoRetry400_OrderedSpoolReplay_Shutdown_AndPolicySnapshot(t *testing.T) {
	spoolDir := t.TempDir()
	var (
		mode       atomic.Int32 // 0 = 503 outage, 1 = 200 healthy, 2 = 400 permanent
		mu         sync.Mutex
		replayedID []string
		attempts   atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/gateway/policy" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []MoziaPolicyEntry{{KeyID: "k_snap", Fingerprint: "fp_snap_123", MemberCode: "alice", CaptureLevel: "prompt_and_reply"}},
			})
			return
		}
		attempts.Add(1)
		switch mode.Load() {
		case 0:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case 2:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gz.Close()
		var payload struct {
			Events []*MoziaTelemetryEvent `json:"events"`
		}
		_ = json.NewDecoder(gz).Decode(&payload)
		mu.Lock()
		for _, e := range payload.Events {
			replayedID = append(replayedID, e.SpanID)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:         true,
		IngestURL:       srv.URL + "/v1/gateway/events",
		PolicyURL:       srv.URL + "/v1/gateway/policy",
		TelemetrySecret: "sec",
		HTTPTimeoutMS:   1500,
		QueueSize:       32,
		MaxQueueBytes:   8 << 20,
		BatchSize:       1,
		MaxBatchBytes:   1 << 20,
		FlushIntervalMS: 50,
		SpoolEnabled:    true,
		SpoolDir:        spoolDir,
		SpoolMaxBytes:   1 << 20,
	}

	// 1. Policy sync persists cold-start snapshot on disk; fresh runtime loads it before ERP is reachable.
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, srv.Client())
	rt.retryBackoffs = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	rt.replayBaseBackoff = 60 * time.Millisecond
	if err := rt.SyncPolicyOnce(context.Background()); err != nil {
		t.Fatalf("SyncPolicyOnce failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(spoolDir, moziaPolicySnapshotFilename)); err != nil {
		t.Fatalf("expected cold-start policy snapshot file: %v", err)
	}
	rtCold := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, srv.Client())
	if rtCold.Stats().WhitelistCount != 1 {
		t.Fatalf("expected cold-start runtime to load 1 cached policy entry, got %d", rtCold.Stats().WhitelistCount)
	}

	// 2. ERP outage -> retries then spills ordered batches to disk spool; live events append behind older spool!
	mode.Store(0)
	rt.Start()
	rt.Enqueue(&MoziaTelemetryEvent{TraceID: "t1", SpanID: "seq_01"})
	rt.Enqueue(&MoziaTelemetryEvent{TraceID: "t2", SpanID: "seq_02"})

	waitFor(t, 2*time.Second, func() bool {
		st := rt.Stats()
		return st.SpoolFiles >= 2 && st.QueueDepth == 0
	}, "expected 2 ordered spool files during outage")

	// 3. ERP recovers -> spool files replay strictly in FIFO order [seq_01, seq_02]
	mode.Store(1)
	waitFor(t, 3*time.Second, func() bool {
		st := rt.Stats()
		return st.SpoolFiles == 0 && st.ReplayedTotal >= 2
	}, "expected spool files to replay cleanly on recovery")

	mu.Lock()
	gotOrder := append([]string(nil), replayedID...)
	mu.Unlock()
	if len(gotOrder) != 2 || gotOrder[0] != "seq_01" || gotOrder[1] != "seq_02" {
		t.Fatalf("expected strict FIFO replay order [seq_01 seq_02], got %v", gotOrder)
	}

	// 4. Permanent 400 error does NOT retry and does NOT write to spool
	attemptsBefore := attempts.Load()
	mode.Store(2)
	rt.Enqueue(&MoziaTelemetryEvent{TraceID: "t3", SpanID: "bad_400"})
	waitFor(t, 2*time.Second, func() bool {
		return rt.Stats().FailedTotal >= 1
	}, "expected permanent 400 recorded as failed")
	if got := attempts.Load() - attemptsBefore; got != 1 {
		t.Fatalf("permanent 400 must not retry, got %d attempts", got)
	}
	if rt.Stats().SpoolFiles != 0 {
		t.Fatalf("permanent 400 must not pollute disk spool")
	}

	// 5. Graceful Shutdown flushes or spools remaining queued events
	mode.Store(0) // simulate ERP down during shutdown -> must spill to spool
	rt.Enqueue(&MoziaTelemetryEvent{TraceID: "t4", SpanID: "shutdown_01"})
	rt.Shutdown(2 * time.Second)
	if files, _ := rt.spool.Stats(spoolDir); files < 1 {
		t.Fatalf("expected shutdown to preserve buffered event in disk spool")
	}
}

func TestMoziaTelemetry_StreamingLeanJSON_AllFormats(t *testing.T) {
	b64 := strings.Repeat("QWxhZGRpbjpvcGVuIHNlc2FtZQ==", 20) // > 256 bytes valid base64
	payload := `{"model":"claude-opus-4-6","messages":[{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + b64 + `"}},` +
		`{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,` + b64 + `"}},` +
		`{"inlineData":{"mimeType":"image/webp","data":"` + b64 + `"}},` +
		`{"type":"text","data":"normal code with spaces { return 1; } ` + strings.Repeat("hello world ", 30) + `"}` +
		`]}]}`
	lean := leanTelemetryJSON([]byte(payload))
	if !json.Valid(lean) {
		t.Fatalf("leanTelemetryJSON produced invalid JSON: %s", string(lean))
	}
	s := string(lean)
	if strings.Contains(s, b64) {
		t.Fatalf("expected all base64 blobs scrubbed")
	}
	if !strings.Contains(s, `[image_omitted]`) || !strings.Contains(s, `[inline_media_omitted]`) {
		t.Fatalf("expected replacement markers, got: %s", s)
	}
	if !strings.Contains(s, `normal code with spaces`) {
		t.Fatalf("must preserve non-base64 text under 'data' key")
	}
}

func TestTrimTelemetryRequestJSONStripsToolsAndPreservesValidJSON(t *testing.T) {
	// Case 1: Huge tools schema pushes body past 192 KiB, but stripping tools keeps full input intact & valid JSON.
	bigToolDesc := strings.Repeat("tool-schema-description ", 6000)
	payload1 := map[string]any{
		"model":        "gpt-6.3-astra",
		"instructions": "You are Codex.",
		"tools": []map[string]any{
			{"type": "function", "name": "huge_tool", "description": bigToolDesc},
		},
		"input": []map[string]any{
			{"role": "user", "content": "请检查 mozia-erp 的渲染代码"},
		},
	}
	raw1, _ := json.Marshal(payload1)
	meta1 := parseTelemetryRequestMeta(raw1, "/v1/responses")
	if meta1.ToolsConfigured != "yes" {
		t.Fatalf("expected tools_configured=yes before trim, got %q", meta1.ToolsConfigured)
	}
	trimmed1 := trimTelemetryRequestJSON(raw1, 16*1024)
	if len(trimmed1) > 16*1024 {
		t.Fatalf("expected trimmed1 <= 16 KiB, got %d", len(trimmed1))
	}
	var parsed1 map[string]any
	if err := json.Unmarshal(trimmed1, &parsed1); err != nil {
		t.Fatalf("trimmed1 must remain valid JSON: %v", err)
	}
	if _, hasTools := parsed1["tools"]; hasTools {
		t.Fatalf("expected tools stripped from trimmed payload")
	}
	if !strings.Contains(string(trimmed1), "请检查 mozia-erp 的渲染代码") {
		t.Fatalf("expected user prompt preserved after stripping tools")
	}

	// Case 2: Massive multi-turn input > maxBytes keeps valid JSON, opening turn, and newest tail turn.
	msgs := make([]map[string]any, 0, 30)
	msgs = append(msgs, map[string]any{"role": "user", "content": "OPENING_PROMPT_ANCHOR"})
	for i := 0; i < 28; i++ {
		msgs = append(msgs, map[string]any{
			"role":    "assistant",
			"content": fmt.Sprintf("turn-%d %s", i, strings.Repeat("x", 1500)),
		})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": "LATEST_TURN_ANCHOR"})
	raw2, _ := json.Marshal(map[string]any{
		"model":    "gpt-6.3-astra",
		"messages": msgs,
	})
	trimmed2 := trimTelemetryRequestJSON(raw2, 12*1024)
	if len(trimmed2) > 12*1024 {
		t.Fatalf("expected trimmed2 <= 12 KiB, got %d", len(trimmed2))
	}
	var parsed2 map[string]any
	if err := json.Unmarshal(trimmed2, &parsed2); err != nil {
		t.Fatalf("trimmed2 must remain valid JSON: %v", err)
	}
	s2 := string(trimmed2)
	if !strings.Contains(s2, "OPENING_PROMPT_ANCHOR") || !strings.Contains(s2, "LATEST_TURN_ANCHOR") {
		t.Fatalf("expected both opening and latest turns preserved in valid JSON: %s", s2[:min(400, len(s2))])
	}
}

func TestMoziaTelemetry_StreamingScrub_OversizedMultimodalAnd16MiBLimit(t *testing.T) {
	if moziaMaxRawReadBytes != 16<<20 {
		t.Fatalf("expected moziaMaxRawReadBytes == 16 MiB, got %d", moziaMaxRawReadBytes)
	}

	const rawKey = "fixtureOversized01"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)
	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:      true,
		QueueSize:    16,
		MaxBodyBytes: 196608,
		BatchSize:    10,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{
		KeyID:        "key_over",
		Fingerprint:  fp,
		MemberCode:   "alice",
		CaptureLevel: "prompt_and_reply",
	}})

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))

	var downstreamBodyLen int
	var downstreamHasRawImg bool
	v1.POST("/responses", func(c *gin.Context) {
		b, err := io.ReadAll(c.Request.Body)
		if err != nil {
			t.Errorf("downstream read body error: %v", err)
		}
		downstreamBodyLen = len(b)
		downstreamHasRawImg = bytes.Contains(b, []byte(strings.Repeat("Q", 1024)))
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_big\",\"model\":\"gpt-6.3-astra\",\"usage\":{\"input_tokens\":238454,\"output_tokens\":505}}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: [DONE]\n\n"))
	})

	// 1. > 20 MiB raw request (18 MiB+ inline base64 images BEFORE model/tools/reasoning/user text).
	// Streaming scrub must discard base64 on the fly so model & metadata survive well within 16 MiB!
	bigImg := "data:image/png;base64," + strings.Repeat("Q", 9*1024*1024)
	bigPDF := "data:application/pdf;base64," + strings.Repeat("R", 9*1024*1024)
	bigB64Data := strings.Repeat("S", 3*1024*1024)
	body1 := `{"input":[` +
		`{"role":"user","content":[{"type":"input_image","image_url":"` + bigImg + `"},{"type":"input_file","file_data":"` + bigPDF + `"},{"type":"image","source":{"type":"base64","data":"` + bigB64Data + `"}},{"type":"input_text","text":"KEEP_FINAL_USER_TURN"}]}],` +
		`"tools":[{"type":"function","name":"exec_command"}],` +
		`"reasoning":{"effort":"xhigh"},` +
		`"model":"gpt-6.3-astra"}`

	req1 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body1))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	engine.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w1.Code)
	}
	if downstreamBodyLen != len(body1) || !downstreamHasRawImg {
		t.Fatalf("downstream must receive complete unmodified body (got len=%d want %d, hasRawImg=%v)", downstreamBodyLen, len(body1), downstreamHasRawImg)
	}
	ev1 := <-rt.queue
	if ev1.Model != "gpt-6.3-astra" {
		t.Fatalf("expected model=gpt-6.3-astra after streaming scrub of 21MiB multimodal body, got %q", ev1.Model)
	}
	if ev1.ToolsConfigured != "yes" || ev1.ReasoningEffort != "xhigh" {
		t.Fatalf("expected tools_configured=yes reasoning_effort=xhigh, got tools=%q effort=%q", ev1.ToolsConfigured, ev1.ReasoningEffort)
	}
	if !json.Valid([]byte(ev1.RequestBody)) {
		t.Fatalf("expected valid JSON RequestBody after scrub & trim")
	}
	if !strings.Contains(ev1.RequestBody, "KEEP_FINAL_USER_TURN") || !strings.Contains(ev1.RequestBody, "[inline_media_omitted]") || !strings.Contains(ev1.RequestBody, "[image_omitted]") {
		t.Fatalf("expected user prompt and media omission markers preserved in RequestBody")
	}
	if strings.Contains(ev1.RequestBody, strings.Repeat("Q", 256)) || strings.Contains(ev1.RequestBody, strings.Repeat("S", 256)) {
		t.Fatalf("raw base64 leaked into telemetry RequestBody")
	}

	// 2. > 2 MiB pure-text request (3 MiB, below 16 MiB cap) on metrics_only key:
	// must still parse model/tools/effort cleanly while keeping RequestBody empty.
	rt.SetPolicyForTest([]MoziaPolicyEntry{{
		KeyID:        "key_metrics",
		Fingerprint:  fp,
		MemberCode:   "alice",
		CaptureLevel: "metrics_only",
	}})
	body2 := `{"input":[{"role":"user","content":"` + strings.Repeat("hello world ", 260000) + `"}],"tools":[{"name":"bash"}],"reasoning":{"effort":"high"},"model":"gpt-6.3-astra"}`
	req2 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body2))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	engine.ServeHTTP(w2, req2)
	ev2 := <-rt.queue
	if ev2.Model != "gpt-6.3-astra" || ev2.ToolsConfigured != "yes" || ev2.ReasoningEffort != "high" {
		t.Fatalf("metrics_only >2MiB body metadata mismatch: model=%q tools=%q effort=%q", ev2.Model, ev2.ToolsConfigured, ev2.ReasoningEffort)
	}
	if ev2.RequestBody != "" {
		t.Fatalf("metrics_only must keep RequestBody empty, got len=%d", len(ev2.RequestBody))
	}
}

func TestMoziaTelemetry_ModelFallbacks_OriginalModelContext_ResponseModel_AndPartialPrefix(t *testing.T) {
	const rawKey = "fixtureFallback01"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)
	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:      true,
		QueueSize:    16,
		MaxBodyBytes: 65536,
		BatchSize:    10,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{
		KeyID:        "key_fb",
		Fingerprint:  fp,
		MemberCode:   "bob",
		CaptureLevel: "prompt_and_reply",
	}})

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))

	// Route A: downstream distributor sets original_model even when request body cannot be parsed as JSON.
	v1.POST("/responses", func(c *gin.Context) {
		c.Set("original_model", "gpt-6.3-astra")
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ctx\",\"model\":\"upstream-mapped-model\"}}\n\n"))
	})
	// Route B: no original_model in gin context -> falls back to Anthropic SSE message.model.
	v1.POST("/messages", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"claude-opus-4-6\"}}\n\n"))
		_, _ = c.Writer.Write([]byte("data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n"))
	})
	// Route C: non-streaming JSON response fallback -> reads top-level response model.
	v1.POST("/chat/completions", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"id": "chatcmpl_fb", "model": "deepseek-v3.2", "usage": gin.H{"prompt_tokens": 10, "completion_tokens": 5}})
	})

	// Case A: truncated/invalid request JSON -> falls back to original_model (takes precedence over upstream-mapped response model).
	reqA := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":[{"role":"user","content":"truncated`))
	engine.ServeHTTP(httptest.NewRecorder(), reqA)
	evA := <-rt.queue
	if evA.Model != "gpt-6.3-astra" {
		t.Fatalf("expected fallback to original_model=gpt-6.3-astra, got %q", evA.Model)
	}

	// Case B: missing model in request & context -> falls back to SSE message.model.
	reqB := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	engine.ServeHTTP(httptest.NewRecorder(), reqB)
	evB := <-rt.queue
	if evB.Model != "claude-opus-4-6" {
		t.Fatalf("expected fallback to Anthropic SSE response model=claude-opus-4-6, got %q", evB.Model)
	}

	// Case C: missing model in request & context -> falls back to non-SSE JSON response model.
	reqC := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"hi"}]}`))
	engine.ServeHTTP(httptest.NewRecorder(), reqC)
	evC := <-rt.queue
	if evC.Model != "deepseek-v3.2" {
		t.Fatalf("expected fallback to JSON response model=deepseek-v3.2, got %q", evC.Model)
	}

	// Case D: truncated JSON prefix (simulating >16MiB pure-text cut) still extracts top-level model/tools/effort.
	truncatedPrefix := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"xhigh"},"tools":[{"type":"function","name":"bash"}],"input":[{"role":"user","content":"very long truncated text...`)
	metaD := parseTelemetryRequestMeta(truncatedPrefix, "/v1/responses")
	if metaD.Model != "gpt-6.3-astra" || metaD.ReasoningEffort != "xhigh" || metaD.ToolsConfigured != "yes" {
		t.Fatalf("partial prefix parser failed: %+v", metaD)
	}
}

func TestMoziaTelemetry_ScrubInlineMediaStream_EdgeCases(t *testing.T) {
	// 1. Escaped quotes & backslashes straddling the 32 KiB bufio buffer boundary in a normal long string,
	//    a string ending in an escaped backslash (\\"), plus literal `"data": "data"` followed by a real base64 data field.
	longText := strings.Repeat("a", 32760) + `\"escaped\" \\\"still_inside` + strings.Repeat("b", 1000) + `\\`
	b64 := strings.Repeat("QWxhZGRpbjpvcGVuIHNlc2FtZQ==", 20)
	payload := `{"model":"gpt-6.3-astra","note":"` + longText + `","data":"data","img":{"data":"` + b64 + `"}}`
	out, truncated, err := scrubInlineMediaStream(strings.NewReader(payload), 1<<20, 1<<20)
	if err != nil {
		t.Fatalf("scrubInlineMediaStream error: %v", err)
	}
	if truncated {
		t.Fatalf("expected not truncated")
	}
	if !json.Valid(out) {
		t.Fatalf("scrubInlineMediaStream produced invalid JSON")
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal scrubbed output: %v", err)
	}
	if parsed["data"] != "data" {
		t.Fatalf("expected literal data=data preserved, got %v", parsed["data"])
	}
	imgObj, _ := parsed["img"].(map[string]any)
	if imgObj["data"] != "[image_omitted]" {
		t.Fatalf("expected img.data scrubbed to [image_omitted], got %v", imgObj["data"])
	}

	// 2. Output ceiling is strictly enforced when pure text exceeds maxOutBytes.
	hugePureText := `{"model":"gpt-6.3-astra","text":"` + strings.Repeat("x", 10000) + `"}`
	out2, truncated2, err2 := scrubInlineMediaStream(strings.NewReader(hugePureText), 1<<20, 1024)
	if err2 != nil {
		t.Fatalf("scrubInlineMediaStream capped error: %v", err2)
	}
	if !truncated2 || len(out2) != 1024 {
		t.Fatalf("expected truncated=true and len=1024, got truncated=%v len=%d", truncated2, len(out2))
	}
}

func TestMoziaTelemetry_DynamicTimeoutWithoutRestart_AndSettingClamps(t *testing.T) {
	restore := system_setting.SetMoziaTelemetrySettingForTest(system_setting.MoziaTelemetrySetting{
		HTTPTimeoutMS: 90000,
		BatchSize:     0,
		MaxBatchBytes: 0,
	})
	defer restore()

	sanitized := system_setting.GetMoziaTelemetrySetting()
	if sanitized.HTTPTimeoutMS != 90000 {
		t.Fatalf("expected HTTPTimeoutMS=90000 (<=120000) preserved, got %d", sanitized.HTTPTimeoutMS)
	}
	if sanitized.BatchSize != 5 {
		t.Fatalf("expected default BatchSize=5, got %d", sanitized.BatchSize)
	}
	if sanitized.MaxBatchBytes != 512*1024 {
		t.Fatalf("expected default MaxBatchBytes=524288, got %d", sanitized.MaxBatchBytes)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	var timeoutMS atomic.Int32
	timeoutMS.Store(50) // initially too short for 150ms server

	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting {
		return system_setting.MoziaTelemetrySetting{
			Enabled:         true,
			IngestURL:       srv.URL + "/v1/gateway/events",
			TelemetrySecret: "sec",
			HTTPTimeoutMS:   int(timeoutMS.Load()),
			QueueSize:       16,
		}
	}, nil) // nil client -> uses runtime default http.Client (must not lock Client.Timeout at 50ms)

	gzData, err := compressTelemetryBatch([]*MoziaTelemetryEvent{{TraceID: "t1", SpanID: "s1"}})
	if err != nil {
		t.Fatalf("compressTelemetryBatch: %v", err)
	}

	status1, splittable1, _ := rt.postCompressedBatch(context.Background(), rt.getSetting(), gzData)
	if status1 != deliveryRetryableErr || !splittable1 {
		t.Fatalf("expected retryable+splittable timeout at 50ms, got status=%v splittable=%v", status1, splittable1)
	}

	// Raise timeout dynamically without recreating runtime or http.Client.
	timeoutMS.Store(1000)
	status2, splittable2, errMsg2 := rt.postCompressedBatch(context.Background(), rt.getSetting(), gzData)
	if status2 != deliveryOK || splittable2 || errMsg2 != "" {
		t.Fatalf("expected deliveryOK after dynamic timeout raise to 1000ms, got status=%v splittable=%v err=%q", status2, splittable2, errMsg2)
	}
}

type errBodyReader struct {
	prefix []byte
	err    error
	sent   bool
}

func (r *errBodyReader) Read(p []byte) (int, error) {
	if !r.sent && len(r.prefix) > 0 {
		r.sent = true
		n := copy(p, r.prefix)
		return n, nil
	}
	return 0, r.err
}

func (r *errBodyReader) Close() error { return nil }

func TestMoziaTelemetry_BodyReadErrors_SkipUnknownAndClassifyKnownModel(t *testing.T) {
	const rawKey = "fixtureBodyErr01"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)
	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:      true,
		QueueSize:    16,
		MaxBodyBytes: 65536,
		BatchSize:    10,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{
		KeyID:        "key_be",
		Fingerprint:  fp,
		MemberCode:   "alice",
		CaptureLevel: "prompt_and_reply",
	}})

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))

	v1.POST("/responses", func(c *gin.Context) {
		if _, err := common.GetRequestBody(c); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "无效的请求，" + err.Error(), "type": "new_api_error"}})
			return
		}
		if c.GetHeader("X-Test-Force-Status") == "400" {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "missing model", "type": "new_api_error"}})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "upstream overloaded", "type": "upstream_error"}})
	})

	v1beta := engine.Group("/v1beta")
	v1beta.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1beta.Use(MoziaTelemetryCaptureWithRuntime(rt))
	v1beta.POST("/models/*action", func(c *gin.Context) {
		if _, err := common.GetRequestBody(c); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "无效的请求，" + err.Error(), "type": "new_api_error"}})
			return
		}
		c.JSON(http.StatusOK, gin.H{"candidates": []any{}})
	})

	// 1. Mid-upload unexpected EOF on /v1/responses -> 400 JSON error, unknown model, 0 tokens => MUST be skipped.
	reqEOF := httptest.NewRequest(http.MethodPost, "/v1/responses", &errBodyReader{
		prefix: []byte(`{"model":"gpt-6.3-astra","input":[`),
		err:    io.ErrUnexpectedEOF,
	})
	engine.ServeHTTP(httptest.NewRecorder(), reqEOF)
	if n := len(rt.queue); n != 0 {
		ev := <-rt.queue
		t.Fatalf("expected unexpected-EOF unknown-model request to be skipped, got event model=%q status=%d errType=%q", ev.Model, ev.HTTPStatus, ev.ErrorType)
	}

	// 2. Pre-routing 400 on /v1/responses with no model in body => MUST be skipped.
	reqNoModel := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	reqNoModel.Header.Set("X-Test-Force-Status", "400")
	engine.ServeHTTP(httptest.NewRecorder(), reqNoModel)
	if n := len(rt.queue); n != 0 {
		ev := <-rt.queue
		t.Fatalf("expected pre-routing 400 unknown-model request to be skipped, got event model=%q status=%d errType=%q", ev.Model, ev.HTTPStatus, ev.ErrorType)
	}

	// 3. Mid-upload unexpected EOF on Gemini URL (model known from URL) => kept with error_type=network_error (NOT model_error).
	reqGeminiEOF := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-hydrogen:streamGenerateContent", &errBodyReader{
		err: io.ErrUnexpectedEOF,
	})
	engine.ServeHTTP(httptest.NewRecorder(), reqGeminiEOF)
	if len(rt.queue) != 1 {
		t.Fatalf("expected Gemini body-read error event to be enqueued, got queue len=%d", len(rt.queue))
	}
	evGeminiEOF := <-rt.queue
	if evGeminiEOF.Model != "gemini-4-hydrogen" || evGeminiEOF.ErrorType != "network_error" {
		t.Fatalf("expected model=gemini-4-hydrogen error_type=network_error, got model=%q error_type=%q", evGeminiEOF.Model, evGeminiEOF.ErrorType)
	}

	// 4. Mid-upload context.Canceled on Gemini URL => kept with error_type=cancelled.
	reqGeminiCancel := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-4-hydrogen:streamGenerateContent", &errBodyReader{
		err: context.Canceled,
	})
	engine.ServeHTTP(httptest.NewRecorder(), reqGeminiCancel)
	if len(rt.queue) != 1 {
		t.Fatalf("expected Gemini cancelled event to be enqueued, got queue len=%d", len(rt.queue))
	}
	evGeminiCancel := <-rt.queue
	if evGeminiCancel.Model != "gemini-4-hydrogen" || evGeminiCancel.ErrorType != "cancelled" {
		t.Fatalf("expected model=gemini-4-hydrogen error_type=cancelled, got model=%q error_type=%q", evGeminiCancel.Model, evGeminiCancel.ErrorType)
	}

	// 5. Genuine 503 model_error with known model => still enqueued as model_error.
	req503 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-6.3-astra","input":"hi"}`))
	engine.ServeHTTP(httptest.NewRecorder(), req503)
	if len(rt.queue) != 1 {
		t.Fatalf("expected known-model 503 event to be enqueued, got queue len=%d", len(rt.queue))
	}
	ev503 := <-rt.queue
	if ev503.Model != "gpt-6.3-astra" || ev503.ErrorType != "model_error" || ev503.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("expected gpt-6.3-astra 503 model_error, got model=%q status=%d errType=%q", ev503.Model, ev503.HTTPStatus, ev503.ErrorType)
	}
}

func TestMoziaTelemetry_LiveBatchAdaptiveSplit_PreservesOrderAndAvoidsSpool(t *testing.T) {
	spoolDir := t.TempDir()
	var (
		mu       sync.Mutex
		received []string
		maxBatch int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gz.Close()
		var payload struct {
			Events []*MoziaTelemetryEvent `json:"events"`
		}
		if err := json.NewDecoder(gz).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Simulate slow cross-border link: batches with >2 events exceed HTTPTimeoutMS.
		if len(payload.Events) > 2 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
			}
			return
		}
		mu.Lock()
		if len(payload.Events) > maxBatch {
			maxBatch = len(payload.Events)
		}
		for _, ev := range payload.Events {
			received = append(received, ev.SpanID)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:         true,
		IngestURL:       srv.URL,
		TelemetrySecret: "sec",
		HTTPTimeoutMS:   80,
		QueueSize:       32,
		BatchSize:       10,
		MaxBatchBytes:   4 << 20,
		FlushIntervalMS: 50,
		SpoolEnabled:    true,
		SpoolDir:        spoolDir,
		SpoolMaxBytes:   4 << 20,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.retryBackoffs = []time.Duration{5 * time.Millisecond}

	batch := []*MoziaTelemetryEvent{
		{TraceID: "t1", SpanID: "live_1"},
		{TraceID: "t2", SpanID: "live_2"},
		{TraceID: "t3", SpanID: "live_3"},
		{TraceID: "t4", SpanID: "live_4"},
		{TraceID: "t5", SpanID: "live_5"},
	}
	spooled := rt.spoolOrSendBatch(cfg, batch, false)
	if spooled {
		t.Fatalf("expected adaptive split to succeed live without spooling")
	}
	mu.Lock()
	got := append([]string(nil), received...)
	mu.Unlock()
	want := []string{"live_1", "live_2", "live_3", "live_4", "live_5"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("expected strict chronological order %v, got %v", want, got)
	}
	if maxBatch > 2 {
		t.Fatalf("expected accepted batches <= 2, got %d", maxBatch)
	}
	st := rt.Stats()
	if st.SentTotal != 5 || st.SpoolFiles != 0 || st.FailedTotal != 0 {
		t.Fatalf("unexpected stats after adaptive live split: %+v", st)
	}
}

func TestMoziaTelemetry_SpoolHeadAutoSplitsOnTimeoutAnd413_PreservingStrictFIFO(t *testing.T) {
	spoolDir := t.TempDir()
	var (
		mu       sync.Mutex
		received []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gz.Close()
		var payload struct {
			Events []*MoziaTelemetryEvent `json:"events"`
		}
		if err := json.NewDecoder(gz).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Reject >2 events with 413, and time out 2-event batches, so recursive splitting down to 1 is exercised.
		if len(payload.Events) > 2 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if len(payload.Events) == 2 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
			}
			return
		}
		mu.Lock()
		for _, ev := range payload.Events {
			received = append(received, ev.SpanID)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:         true,
		IngestURL:       srv.URL,
		TelemetrySecret: "sec",
		HTTPTimeoutMS:   80,
		QueueSize:       32,
		BatchSize:       5,
		MaxBatchBytes:   4 << 20,
		FlushIntervalMS: 50,
		SpoolEnabled:    true,
		SpoolDir:        spoolDir,
		SpoolMaxBytes:   4 << 20,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.replayBaseBackoff = 30 * time.Millisecond

	// Seed two ordered spool files: head has 5 events (s1..s5), tail has 2 events (s6..s7).
	batch1 := []*MoziaTelemetryEvent{
		{TraceID: "t1", SpanID: "s1"},
		{TraceID: "t2", SpanID: "s2"},
		{TraceID: "t3", SpanID: "s3"},
		{TraceID: "t4", SpanID: "s4"},
		{TraceID: "t5", SpanID: "s5"},
	}
	batch2 := []*MoziaTelemetryEvent{
		{TraceID: "t6", SpanID: "s6"},
		{TraceID: "t7", SpanID: "s7"},
	}
	gz1, err := compressTelemetryBatch(batch1)
	if err != nil {
		t.Fatalf("compress batch1: %v", err)
	}
	gz2, err := compressTelemetryBatch(batch2)
	if err != nil {
		t.Fatalf("compress batch2: %v", err)
	}
	if !rt.writeToSpool(cfg, gz1, len(batch1)) || !rt.writeToSpool(cfg, gz2, len(batch2)) {
		t.Fatalf("failed to seed spool files")
	}

	rt.Start()
	defer rt.Stop()

	waitFor(t, 5*time.Second, func() bool {
		st := rt.Stats()
		return st.SpoolFiles == 0 && st.ReplayedTotal == 7
	}, "expected recursive spool splits to drain all 7 events")

	mu.Lock()
	got := append([]string(nil), received...)
	mu.Unlock()
	want := []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("expected strict FIFO replay order %v after recursive splits, got %v", want, got)
	}

	// Single-event spool file receiving HTTP 413 cannot split further and must be dropped as poison.
	srv413 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	defer srv413.Close()

	spoolDir2 := t.TempDir()
	cfg2 := cfg
	cfg2.IngestURL = srv413.URL
	cfg2.SpoolDir = spoolDir2
	rt2 := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg2 }, nil)
	gzSingle, _ := compressTelemetryBatch([]*MoziaTelemetryEvent{{TraceID: "tp", SpanID: "poison_1"}})
	if !rt2.writeToSpool(cfg2, gzSingle, 1) {
		t.Fatalf("failed to seed single-event spool file")
	}
	ok, _ := rt2.replayOneSpoolFile(cfg2)
	if !ok {
		t.Fatalf("expected single-event 413 to be dropped cleanly")
	}
	st2 := rt2.Stats()
	if st2.SpoolFiles != 0 || st2.FailedTotal != 1 {
		t.Fatalf("expected spool empty and failed_total=1 for single-event 413, got %+v", st2)
	}
}

func TestMoziaTelemetryMultiEndpointFailoverAndCooldown(t *testing.T) {
	var primaryIngestHits, fallbackIngestHits atomic.Int32
	var primaryPolicyHits, fallbackPolicyHits atomic.Int32
	var primaryDown atomic.Bool
	primaryDown.Store(true)

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			primaryIngestHits.Add(1)
			if primaryDown.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/policy":
			primaryPolicyHits.Add(1)
			if primaryDown.Load() {
				// Simulate proxy misrouting returning SPA HTML instead of JSON.
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`<!doctype html><html></html>`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"keys":[{"fingerprint":"fp_primary","member_code":"alice"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer primarySrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			fallbackIngestHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/policy":
			fallbackPolicyHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"keys":[{"fingerprint":"fp_fallback","member_code":"bob"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fallbackSrv.Close()

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:         true,
		IngestURL:       primarySrv.URL + "/events, " + fallbackSrv.URL + "/events",
		PolicyURL:       primarySrv.URL + "/policy, " + fallbackSrv.URL + "/policy",
		TelemetrySecret: "test-secret",
		HTTPTimeoutMS:   2000,
		SpoolEnabled:    true,
		SpoolDir:        t.TempDir(),
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.endpointCooldown = 80 * time.Millisecond

	// 1. Policy sync: primary returns HTML -> immediately fails over to fallback JSON.
	if err := rt.SyncPolicyOnce(context.Background()); err != nil {
		t.Fatalf("SyncPolicyOnce failed despite healthy fallback: %v", err)
	}
	if primaryPolicyHits.Load() != 1 || fallbackPolicyHits.Load() != 1 {
		t.Fatalf("expected 1 primary + 1 fallback policy hit, got primary=%d fallback=%d", primaryPolicyHits.Load(), fallbackPolicyHits.Load())
	}
	if _, ok := rt.lookupPolicy("fp_fallback"); !ok {
		t.Fatalf("expected fallback policy entry fp_fallback to be loaded")
	}

	// 2. Policy sync during cooldown skips primary and hits fallback directly.
	if err := rt.SyncPolicyOnce(context.Background()); err != nil {
		t.Fatalf("second SyncPolicyOnce failed: %v", err)
	}
	if primaryPolicyHits.Load() != 1 || fallbackPolicyHits.Load() != 2 {
		t.Fatalf("expected cooldown to skip primary policy endpoint, got primary=%d fallback=%d", primaryPolicyHits.Load(), fallbackPolicyHits.Load())
	}

	// 3. Event ingest: primary 502 -> fails over to fallback, then cooldown skips primary.
	gzBatch, err := compressTelemetryBatch([]*MoziaTelemetryEvent{{TraceID: "t1", SpanID: "s1"}})
	if err != nil {
		t.Fatalf("compress batch failed: %v", err)
	}
	status, _, errMsg := rt.postCompressedBatch(context.Background(), cfg, gzBatch)
	if status != deliveryOK || errMsg != "" {
		t.Fatalf("expected ingest failover deliveryOK, got status=%v err=%q", status, errMsg)
	}
	if primaryIngestHits.Load() != 1 || fallbackIngestHits.Load() != 1 {
		t.Fatalf("expected 1 primary + 1 fallback ingest hit, got primary=%d fallback=%d", primaryIngestHits.Load(), fallbackIngestHits.Load())
	}

	status, _, errMsg = rt.postCompressedBatch(context.Background(), cfg, gzBatch)
	if status != deliveryOK || errMsg != "" {
		t.Fatalf("expected cooldown ingest deliveryOK, got status=%v err=%q", status, errMsg)
	}
	if primaryIngestHits.Load() != 1 || fallbackIngestHits.Load() != 2 {
		t.Fatalf("expected cooldown to skip primary ingest endpoint, got primary=%d fallback=%d", primaryIngestHits.Load(), fallbackIngestHits.Load())
	}

	// 4. After primary recovers and cooldown expires, traffic returns to primary automatically.
	primaryDown.Store(false)
	time.Sleep(100 * time.Millisecond)

	if err := rt.SyncPolicyOnce(context.Background()); err != nil {
		t.Fatalf("recovered SyncPolicyOnce failed: %v", err)
	}
	if _, ok := rt.lookupPolicy("fp_primary"); !ok {
		t.Fatalf("expected recovered primary policy entry fp_primary")
	}
	status, _, errMsg = rt.postCompressedBatch(context.Background(), cfg, gzBatch)
	if status != deliveryOK || errMsg != "" {
		t.Fatalf("expected recovered primary ingest deliveryOK, got status=%v err=%q", status, errMsg)
	}
	if primaryIngestHits.Load() != 2 || fallbackIngestHits.Load() != 2 {
		t.Fatalf("expected recovered primary ingest hit without touching fallback, got primary=%d fallback=%d", primaryIngestHits.Load(), fallbackIngestHits.Load())
	}

	// 5. Primary returning HTML 200 on ingest also fails over instead of silently dropping events.
	htmlPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html>not erp</html>`))
	}))
	defer htmlPrimary.Close()

	cfgHTML := cfg
	cfgHTML.IngestURL = htmlPrimary.URL + "/events," + fallbackSrv.URL + "/events"
	rtHTML := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfgHTML }, nil)
	beforeFallback := fallbackIngestHits.Load()
	status, _, errMsg = rtHTML.postCompressedBatch(context.Background(), cfgHTML, gzBatch)
	if status != deliveryOK || errMsg != "" {
		t.Fatalf("expected HTML 200 primary to fail over cleanly, got status=%v err=%q", status, errMsg)
	}
	if fallbackIngestHits.Load() != beforeFallback+1 {
		t.Fatalf("expected fallback to receive event after HTML 200 from primary")
	}

	// 6. Unauthorized 401 does NOT fail over (shared secret mismatch).
	unauthPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthPrimary.Close()

	cfg401 := cfg
	cfg401.IngestURL = unauthPrimary.URL + "/events," + fallbackSrv.URL + "/events"
	rt401 := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg401 }, nil)
	beforeFallback = fallbackIngestHits.Load()
	status, _, _ = rt401.postCompressedBatch(context.Background(), cfg401, gzBatch)
	if status != deliveryPermanentErr {
		t.Fatalf("expected 401 to return deliveryPermanentErr, got %v", status)
	}
	if fallbackIngestHits.Load() != beforeFallback {
		t.Fatalf("expected 401 not to fail over to fallback")
	}
}

func TestMoziaTelemetry_UnifiedNativeAndPluginSessionHash(t *testing.T) {
	const rawKey = "fixtureUnified01"
	const rawSession = "019d2b5e-7b23-7a41-88c1-123456789abc"
	fp := ComputeMoziaKeyFingerprint("sk-" + rawKey)

	cfg := system_setting.MoziaTelemetrySetting{
		Enabled:      true,
		QueueSize:    16,
		MaxBodyBytes: 8192,
	}
	rt := NewMoziaTelemetryRuntime(func() system_setting.MoziaTelemetrySetting { return cfg }, nil)
	rt.SetPolicyForTest([]MoziaPolicyEntry{{KeyID: "key_u", Fingerprint: fp, MemberCode: "whq", CaptureLevel: "prompt_and_reply"}})

	engine := gin.New()
	engine.Use(MoziaContextCaptureAndStrip())
	v1 := engine.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("token_key", rawKey)
		c.Next()
	})
	v1.Use(MoziaTelemetryCaptureWithRuntime(rt))
	v1.POST("/responses", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"id": "resp_1", "output_text": "ok"})
	})

	// Turn 1: direct request (no plugin), client sends Codex native `session_id` header.
	req1 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-6.3","input":"turn 1"}`))
	req1.Header.Set("session_id", rawSession)
	w1 := httptest.NewRecorder()
	engine.ServeHTTP(w1, req1)
	ev1 := <-rt.queue

	// Turn 2: same conversation switched to magpie-tokenpower plugin (`sha256("mozia-session-v1:" + raw)[:32]`).
	sum := sha256.Sum256([]byte("mozia-session-v1:" + rawSession))
	pluginDigest := hex.EncodeToString(sum[:])[:32]
	req2 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-6.3","input":"turn 2"}`))
	req2.Header.Set("X-Mozia-Session", pluginDigest)
	req2.Header.Set("X-Mozia-Plugin", "0.5.6")
	req2.Header.Set("X-Mozia-Repo", "MoziaVerse/mozia-erp")
	w2 := httptest.NewRecorder()
	engine.ServeHTTP(w2, req2)
	ev2 := <-rt.queue

	if ev1.Context.Session != "" {
		t.Fatalf("direct call should leave Context.Session empty, got %q", ev1.Context.Session)
	}
	if ev1.Context.NativeSession != pluginDigest {
		t.Fatalf("native session hash must match magpie-tokenpower X-Mozia-Session: got %q want %q", ev1.Context.NativeSession, pluginDigest)
	}
	if ev2.Context.Session != pluginDigest || ev2.Context.NativeSession != "" || ev2.Context.Plugin != "0.5.6" {
		t.Fatalf("unexpected plugin context on turn 2: %+v", ev2.Context)
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", msg)
}
