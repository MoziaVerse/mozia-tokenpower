package middleware

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

type moziaReqCtxKey struct{}

const (
	moziaBypassSkewSec           = int64(300)
	moziaMaxRawReadBytes         = 16 << 20  // 16 MiB post-scrub request body ceiling in telemetry capture
	moziaMaxStreamScanBytes      = 128 << 20 // 128 MiB raw streaming scan ceiling while stripping base64 media
	moziaEndpointCooldownDefault = 60 * time.Second
	moziaPrimaryAttemptMaxWait   = 15 * time.Second
)

// Native client session headers matching Magpie's battle-tested sessionHeaders list and priority.
// Read passively without stripping so upstream providers keep seeing native headers.
var moziaNativeSessionHeaders = []string{
	"x-opencode-session",
	"x-session-affinity",
	"x-session-id",
	"session_id",
	"session-id",
	"x-claude-code-session-id",
	"x-conversation-id",
	"x-deepseek-harness-session-id",
	"agent-session-id",
	"x-mavis-session-id",
}

func getMoziaClientContext(r *http.Request) (MoziaClientContext, bool) {
	if r == nil {
		return MoziaClientContext{}, false
	}
	v := r.Context().Value(moziaReqCtxKey{})
	if v == nil {
		return MoziaClientContext{}, false
	}
	mc, ok := v.(MoziaClientContext)
	return mc, ok
}

func setMoziaClientContext(c *gin.Context, mc MoziaClientContext) {
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), moziaReqCtxKey{}, mc))
}

var (
	moziaProjectTagRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	moziaExtraKeyRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)
	moziaGeminiPathRe = regexp.MustCompile(`/models/([^/:]+):`)
)

// MoziaClientContext holds the read-only X-Mozia-* headers (15 engineering headers, generic
// cross-department X-Mozia-Scene / X-Mozia-Ref / X-Mozia-Extra-* headers, plus passively observed
// native session/subagent hints) extracted before all X-Mozia-* headers are stripped prior to upstream relay.
type MoziaClientContext struct {
	Repo           string            `json:"repo,omitempty"`
	RepoScope      string            `json:"repo_scope,omitempty"`
	Subdir         string            `json:"subdir,omitempty"`
	Branch         string            `json:"branch,omitempty"`
	Commit         string            `json:"commit,omitempty"`
	Worktree       string            `json:"worktree,omitempty"`
	WorkDir        string            `json:"work_dir,omitempty"`
	Session        string            `json:"session,omitempty"`
	NativeSession  string            `json:"native_session,omitempty"`
	Agent          string            `json:"agent,omitempty"`
	NativeAgent    string            `json:"native_agent,omitempty"`
	Subagent       string            `json:"subagent,omitempty"`
	NativeSubagent string            `json:"native_subagent,omitempty"`
	Caller         string            `json:"caller,omitempty"`
	Via            string            `json:"via,omitempty"`
	Device         string            `json:"device,omitempty"`
	Plugin         string            `json:"plugin,omitempty"`
	ClientTs       int64             `json:"client_ts,omitempty"`
	URLProjectTag  string            `json:"url_project_tag,omitempty"`
	Scene          string            `json:"scene,omitempty"`
	Ref            string            `json:"ref,omitempty"`
	Extra          map[string]string `json:"extra,omitempty"`
	InternalBypass string            `json:"-"`
}

// MoziaCapturedPart is one normalized streaming output block (text, thinking, tool_use, tool_result, error).
type MoziaCapturedPart struct {
	Role     string `json:"role,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	CallID   string `json:"call_id,omitempty"`
	Text     string `json:"text,omitempty"`
	IsError  bool   `json:"is_error,omitempty"`
	CutChars int    `json:"cut_chars,omitempty"`
}

// MoziaPolicyEntry mirrors a single enabled row from ERP's TokenPower Telemetry Key whitelist.
type MoziaPolicyEntry struct {
	KeyID            string `json:"key_id"`
	Fingerprint      string `json:"fingerprint"`
	MemberCode       string `json:"member_code"`
	CaptureLevel     string `json:"capture_level"` // metrics_only | user_prompt | prompt_and_reply
	DefaultProject   string `json:"default_project,omitempty"`
	TelemetryProfile string `json:"telemetry_profile,omitempty"`
}

type moziaPolicySnapshot struct {
	entries map[string]MoziaPolicyEntry
}

// MoziaTelemetryEvent is shipped asynchronously from TokenPower gateway to Mozia ERP receiver.
type MoziaTelemetryEvent struct {
	TraceID         string              `json:"trace_id"`
	SpanID          string              `json:"span_id"`
	RequestID       string              `json:"request_id,omitempty"`
	ResponseID      string              `json:"response_id,omitempty"`
	KeyFingerprint  string              `json:"key_fingerprint"`
	KeyID           string              `json:"key_id,omitempty"`
	MemberCode      string              `json:"member_code,omitempty"`
	CaptureLevel    string              `json:"capture_level,omitempty"`
	DefaultProject  string              `json:"default_project,omitempty"`
	Path            string              `json:"path"`
	Protocol        string              `json:"protocol"`
	Model           string              `json:"model"`
	ResponseMode    string              `json:"response_mode"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
	ToolsConfigured string              `json:"tools_configured,omitempty"`
	StartedAtMS     int64               `json:"started_at_ms"`
	EndedAtMS       int64               `json:"ended_at_ms"`
	FirstTextMS     *int64              `json:"first_text_ms,omitempty"`
	HTTPStatus      int                 `json:"http_status"`
	ErrorType       string              `json:"error_type,omitempty"`
	InputTokens     *int64              `json:"input_tokens,omitempty"`
	OutputTokens    *int64              `json:"output_tokens,omitempty"`
	CachedTokens    *int64              `json:"cached_tokens,omitempty"`
	ReasoningTokens *int64              `json:"reasoning_tokens,omitempty"`
	Context         MoziaClientContext  `json:"context"`
	RequestBody     string              `json:"request_body,omitempty"`
	ResponseText    string              `json:"response_text,omitempty"`
	ResponseBody    string              `json:"response_body,omitempty"`
	ResponseParts   []MoziaCapturedPart `json:"response_parts,omitempty"`
	approxBytes     int64
}

// MoziaTelemetryStats exposes live operational metrics for the TokenPower gateway admin UI.
type MoziaTelemetryStats struct {
	Enabled             bool   `json:"enabled"`
	IngestURLConfigured bool   `json:"ingest_url_configured"`
	PolicyURLConfigured bool   `json:"policy_url_configured"`
	SecretConfigured    bool   `json:"secret_configured"`
	QueueDepth          int    `json:"queue_depth"`
	QueueCapacity       int    `json:"queue_capacity"`
	QueueBytes          int64  `json:"queue_bytes"`
	MaxQueueBytes       int64  `json:"max_queue_bytes"`
	WhitelistCount      int    `json:"whitelist_count"`
	EnqueuedTotal       int64  `json:"enqueued_total"`
	SentTotal           int64  `json:"sent_total"`
	DroppedTotal        int64  `json:"dropped_total"`
	DegradedTotal       int64  `json:"degraded_total"`
	FailedTotal         int64  `json:"failed_total"`
	BypassedTotal       int64  `json:"bypassed_total"`
	ReplayedTotal       int64  `json:"replayed_total"`
	SpoolFiles          int    `json:"spool_files"`
	SpoolBytes          int64  `json:"spool_bytes"`
	SpoolDroppedTotal   int64  `json:"spool_dropped_total"`
	LastPolicySyncAt    int64  `json:"last_policy_sync_at"`
	LastPolicyError     string `json:"last_policy_error"`
	LastSendAt          int64  `json:"last_send_at"`
	LastSendError       string `json:"last_send_error"`
}

// MoziaTelemetryRuntime encapsulates the policy cache, bounded queue, ordered disk spool, and async batch shipper.
type MoziaTelemetryRuntime struct {
	getSetting func() system_setting.MoziaTelemetrySetting
	httpClient *http.Client

	policyCache atomic.Pointer[moziaPolicySnapshot]

	queueMu    sync.RWMutex
	queue      chan *MoziaTelemetryEvent
	queueBytes atomic.Int64

	startOnce   sync.Once
	started     atomic.Bool
	stopCh      chan struct{}
	stopOnce    sync.Once
	shipperDone chan struct{}

	spool             *moziaDiskSpool
	alerter           *moziaAlertDeduper
	retryBackoffs     []time.Duration
	replayBaseBackoff time.Duration
	policyFailSince   atomic.Int64

	endpointMu          sync.Mutex
	endpointFailedUntil map[string]time.Time
	endpointCooldown    time.Duration

	enqueuedTotal     atomic.Int64
	sentTotal         atomic.Int64
	droppedTotal      atomic.Int64
	degradedTotal     atomic.Int64
	failedTotal       atomic.Int64
	bypassedTotal     atomic.Int64
	replayedTotal     atomic.Int64
	spoolDroppedTotal atomic.Int64

	metaMu           sync.RWMutex
	lastPolicySyncAt int64
	lastPolicyError  string
	lastSendAt       int64
	lastSendError    string
}

var (
	defaultMoziaTelemetryMu      sync.Mutex
	defaultMoziaTelemetryRuntime *MoziaTelemetryRuntime
)

// DefaultMoziaTelemetry returns the process-wide runtime singleton.
func DefaultMoziaTelemetry() *MoziaTelemetryRuntime {
	defaultMoziaTelemetryMu.Lock()
	defer defaultMoziaTelemetryMu.Unlock()
	if defaultMoziaTelemetryRuntime == nil {
		defaultMoziaTelemetryRuntime = NewMoziaTelemetryRuntime(system_setting.GetMoziaTelemetrySetting, nil)
	}
	return defaultMoziaTelemetryRuntime
}

// StartMoziaTelemetry starts background policy sync and batch shipping goroutines.
func StartMoziaTelemetry() {
	DefaultMoziaTelemetry().Start()
}

// NewMoziaTelemetryRuntime constructs an isolated runtime (used in both production and unit tests).
func NewMoziaTelemetryRuntime(getSetting func() system_setting.MoziaTelemetrySetting, client *http.Client) *MoziaTelemetryRuntime {
	if getSetting == nil {
		getSetting = system_setting.GetMoziaTelemetrySetting
	}
	cfg := getSetting()
	qSize := cfg.QueueSize
	if qSize <= 0 {
		qSize = 256
	}
	if client == nil {
		// Leave Client.Timeout unset (0) so per-request context.WithTimeout dynamically
		// honors runtime updates to mozia_telemetry.http_timeout_ms without restart.
		client = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	rt := &MoziaTelemetryRuntime{
		getSetting:        getSetting,
		httpClient:        client,
		queue:             make(chan *MoziaTelemetryEvent, qSize),
		stopCh:            make(chan struct{}),
		shipperDone:       make(chan struct{}),
		spool:               newMoziaDiskSpool(),
		alerter:             newMoziaAlertDeduper(15 * time.Minute),
		retryBackoffs:       []time.Duration{500 * time.Millisecond, 2 * time.Second, 5 * time.Second},
		replayBaseBackoff:   10 * time.Second,
		endpointFailedUntil: make(map[string]time.Time),
		endpointCooldown:    moziaEndpointCooldownDefault,
	}
	initial := map[string]MoziaPolicyEntry{}
	if cfg.SpoolEnabled && strings.TrimSpace(cfg.SpoolDir) != "" {
		if entries, savedAt, err := loadPolicySnapshot(cfg.SpoolDir); err == nil && len(entries) > 0 {
			for _, entry := range entries {
				if entry.Fingerprint != "" {
					if entry.CaptureLevel == "" {
						entry.CaptureLevel = "prompt_and_reply"
					}
					initial[entry.Fingerprint] = entry
				}
			}
			rt.lastPolicySyncAt = savedAt
		}
	}
	rt.policyCache.Store(&moziaPolicySnapshot{entries: initial})
	return rt
}

// Start launches the background policy refresher and batch exporter idempotently.
func (r *MoziaTelemetryRuntime) Start() {
	r.startOnce.Do(func() {
		r.started.Store(true)
		go r.policyLoop()
		go r.shipperLoop()
	})
}

// Shutdown signals background loops to stop and waits up to timeout for queued telemetry
// to flush (or spill cleanly to disk spool on outage) before process exit.
func (r *MoziaTelemetryRuntime) Shutdown(timeout time.Duration) {
	r.stopOnce.Do(func() {
		close(r.stopCh)
	})
	if !r.started.Load() {
		return
	}
	if timeout <= 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-r.shipperDone:
	case <-timer.C:
	}
}

// Stop terminates background loops gracefully (primarily for tests).
func (r *MoziaTelemetryRuntime) Stop() {
	r.Shutdown(2 * time.Second)
}

// SetPolicyForTest replaces the in-memory whitelist cache directly in tests.
func (r *MoziaTelemetryRuntime) SetPolicyForTest(entries []MoziaPolicyEntry) {
	m := make(map[string]MoziaPolicyEntry, len(entries))
	for _, entry := range entries {
		if entry.Fingerprint != "" {
			m[entry.Fingerprint] = entry
		}
	}
	r.policyCache.Store(&moziaPolicySnapshot{entries: m})
}

func (r *MoziaTelemetryRuntime) lookupPolicy(fingerprint string) (MoziaPolicyEntry, bool) {
	snap := r.policyCache.Load()
	if snap == nil || len(snap.entries) == 0 {
		return MoziaPolicyEntry{}, false
	}
	entry, ok := snap.entries[fingerprint]
	return entry, ok
}

// ComputeMoziaKeyFingerprint computes SHA256(SHA256("mozia-telemetry-v1:sk-" + bareKey)),
// matching ERP's TokenPower Telemetry Key.fingerprint verbatim.
func ComputeMoziaKeyFingerprint(rawKey string) string {
	k := strings.TrimSpace(rawKey)
	k = strings.TrimPrefix(k, "sk-")
	if idx := strings.IndexByte(k, '-'); idx > 0 {
		k = k[:idx]
	}
	if k == "" {
		return ""
	}
	stage1 := sha256.Sum256([]byte("mozia-telemetry-v1:sk-" + k))
	stage1Hex := hex.EncodeToString(stage1[:])
	stage2 := sha256.Sum256([]byte(stage1Hex))
	return hex.EncodeToString(stage2[:])
}

// hashNativeSession derives the same 32-hex digest as magpie-tokenpower's X-Mozia-Session
// (`sha256("mozia-session-v1:" + trimmed)[:32]`) so conversations switching mid-flight
// between direct gateway calls and the Magpie plugin stay on one unified session_id.
// Per-call origin remains tracked separately via `session_origin` ('native_header' vs 'magpie').
func hashNativeSession(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > 128 {
		trimmed = trimmed[:128]
	}
	sum := sha256.Sum256([]byte("mozia-session-v1:" + trimmed))
	return hex.EncodeToString(sum[:])[:32]
}

// SignMoziaInternalBypass produces a signed X-Mozia-Internal-Bypass header value for anti-loop #2.
func SignMoziaInternalBypass(secret string, now time.Time) string {
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("mozia-bypass-v1:" + ts))
	return ts + "." + hex.EncodeToString(mac.Sum(nil))
}

// VerifyMoziaInternalBypass validates the HMAC signature and timestamp window (±5 min).
func VerifyMoziaInternalBypass(headerVal, secret string, now time.Time) bool {
	if headerVal == "" || secret == "" {
		return false
	}
	tsStr, sigHex, ok := strings.Cut(strings.TrimSpace(headerVal), ".")
	if !ok || tsStr == "" || len(sigHex) != 64 {
		return false
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return false
	}
	delta := now.Unix() - ts
	if delta < -moziaBypassSkewSec || delta > moziaBypassSkewSec {
		return false
	}
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("mozia-bypass-v1:" + tsStr))
	return hmac.Equal(sigBytes, mac.Sum(nil))
}

func parseTelemetryEndpointURLs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		u := strings.TrimSpace(part)
		if u == "" {
			continue
		}
		lower := strings.ToLower(u)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func (r *MoziaTelemetryRuntime) orderedEndpoints(raw string) []string {
	endpoints := parseTelemetryEndpointURLs(raw)
	if len(endpoints) <= 1 {
		return endpoints
	}
	now := time.Now()
	healthy := make([]string, 0, len(endpoints))
	cooling := make([]string, 0, len(endpoints))

	r.endpointMu.Lock()
	for _, ep := range endpoints {
		until, ok := r.endpointFailedUntil[ep]
		if ok && until.After(now) {
			cooling = append(cooling, ep)
		} else {
			if ok {
				delete(r.endpointFailedUntil, ep)
			}
			healthy = append(healthy, ep)
		}
	}
	r.endpointMu.Unlock()
	return append(healthy, cooling...)
}

func (r *MoziaTelemetryRuntime) markEndpointFailed(endpoint string) {
	cooldown := r.endpointCooldown
	if cooldown <= 0 {
		cooldown = moziaEndpointCooldownDefault
	}
	r.endpointMu.Lock()
	if r.endpointFailedUntil == nil {
		r.endpointFailedUntil = make(map[string]time.Time)
	}
	r.endpointFailedUntil[endpoint] = time.Now().Add(cooldown)
	r.endpointMu.Unlock()
}

func (r *MoziaTelemetryRuntime) markEndpointHealthy(endpoint string) {
	r.endpointMu.Lock()
	delete(r.endpointFailedUntil, endpoint)
	r.endpointMu.Unlock()
}

func attemptHTTPTimeout(cfg system_setting.MoziaTelemetrySetting, isLast bool) time.Duration {
	d := effectiveHTTPTimeout(cfg)
	if !isLast && d > moziaPrimaryAttemptMaxWait {
		return moziaPrimaryAttemptMaxWait
	}
	return d
}

func (r *MoziaTelemetryRuntime) fetchPolicyFromEndpoint(ctx context.Context, cfg system_setting.MoziaTelemetrySetting, endpoint string, isLast bool) ([]MoziaPolicyEntry, error) {
	reqCtx, cancel := context.WithTimeout(ctx, attemptHTTPTimeout(cfg, isLast))
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.TelemetrySecret)
	req.Header.Set("Accept", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("policy sync HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Keys []MoziaPolicyEntry `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Keys, nil
}

// SyncPolicyOnce fetches the active whitelist from Mozia ERP and atomically swaps the cache.
// Supports comma-separated priority URLs with automatic failover and cooldown.
// On network/ERP failure across all endpoints, the previous cache snapshot is preserved intact.
func (r *MoziaTelemetryRuntime) SyncPolicyOnce(ctx context.Context) error {
	cfg := r.getSetting()
	endpoints := r.orderedEndpoints(cfg.PolicyURL)
	if !cfg.Enabled || len(endpoints) == 0 || cfg.TelemetrySecret == "" {
		return nil
	}

	var (
		keys    []MoziaPolicyEntry
		lastErr error
	)
	for i, endpoint := range endpoints {
		isLast := i == len(endpoints)-1
		fetched, err := r.fetchPolicyFromEndpoint(ctx, cfg, endpoint, isLast)
		if err == nil {
			r.markEndpointHealthy(endpoint)
			keys = fetched
			lastErr = nil
			break
		}
		lastErr = err
		if ctx.Err() != nil {
			r.recordPolicyError(err.Error())
			return err
		}
		if len(endpoints) > 1 {
			r.markEndpointFailed(endpoint)
		}
	}
	if lastErr != nil {
		r.recordPolicyError(lastErr.Error())
		return lastErr
	}

	next := make(map[string]MoziaPolicyEntry, len(keys))
	normalized := make([]MoziaPolicyEntry, 0, len(keys))
	for _, entry := range keys {
		if entry.Fingerprint != "" {
			if entry.CaptureLevel == "" {
				entry.CaptureLevel = "prompt_and_reply"
			}
			next[entry.Fingerprint] = entry
			normalized = append(normalized, entry)
		}
	}
	r.policyCache.Store(&moziaPolicySnapshot{entries: next})
	if cfg.SpoolEnabled && strings.TrimSpace(cfg.SpoolDir) != "" {
		_ = savePolicySnapshot(cfg.SpoolDir, normalized)
	}

	r.policyFailSince.Store(0)
	r.metaMu.Lock()
	r.lastPolicySyncAt = time.Now().Unix()
	r.lastPolicyError = ""
	r.metaMu.Unlock()
	return nil
}

func (r *MoziaTelemetryRuntime) recordPolicyError(msg string) {
	now := time.Now().Unix()
	r.metaMu.Lock()
	r.lastPolicyError = truncateString(msg, 240)
	r.metaMu.Unlock()

	if r.policyFailSince.CompareAndSwap(0, now) {
		return
	}
	if since := r.policyFailSince.Load(); since > 0 && now-since >= 300 {
		cfg := r.getSetting()
		r.alerter.Notify(
			cfg.AlertWebhookURL,
			"policy_sync_failed",
			"ERP 白名单策略连续同步失败超过 5 分钟",
			fmt.Sprintf("最近错误: %s（已继续沿用旧白名单快照采集）", truncateString(msg, 180)),
		)
	}
}

func (r *MoziaTelemetryRuntime) policyLoop() {
	_ = r.SyncPolicyOnce(context.Background())
	for {
		cfg := r.getSetting()
		interval := time.Duration(cfg.PolicyRefreshSeconds) * time.Second
		timer := time.NewTimer(interval)
		select {
		case <-r.stopCh:
			timer.Stop()
			return
		case <-timer.C:
			_ = r.SyncPolicyOnce(context.Background())
		}
	}
}

func estimateEventBytes(evt *MoziaTelemetryEvent) int64 {
	if evt == nil {
		return 0
	}
	n := int64(512 + len(evt.RequestBody) + len(evt.ResponseBody) + len(evt.ResponseText))
	for i := range evt.ResponseParts {
		n += int64(64 + len(evt.ResponseParts[i].Text) + len(evt.ResponseParts[i].Name) + len(evt.ResponseParts[i].CallID))
	}
	return n
}

func stripEventBodies(evt *MoziaTelemetryEvent) bool {
	if evt == nil {
		return false
	}
	hadBody := evt.RequestBody != "" || evt.ResponseBody != "" || evt.ResponseText != "" || len(evt.ResponseParts) > 0
	if !hadBody {
		return false
	}
	evt.RequestBody = ""
	evt.ResponseBody = ""
	evt.ResponseText = ""
	evt.ResponseParts = nil
	evt.CaptureLevel = "metrics_only"
	return true
}

func effectiveMaxQueueBytes(cfg system_setting.MoziaTelemetrySetting) int64 {
	if cfg.MaxQueueBytes > 0 {
		return int64(cfg.MaxQueueBytes)
	}
	return 32 * 1024 * 1024
}

func effectiveHTTPTimeout(cfg system_setting.MoziaTelemetrySetting) time.Duration {
	timeoutMS := cfg.HTTPTimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 30000
	}
	return time.Duration(timeoutMS) * time.Millisecond
}

func effectiveMaxBatchBytes(cfg system_setting.MoziaTelemetrySetting) int64 {
	if cfg.MaxBatchBytes > 0 {
		return int64(cfg.MaxBatchBytes)
	}
	return 512 * 1024
}

// Enqueue places an event into the bounded queue without blocking.
// Above 70% queue count or byte watermark, bulky prompt/reply bodies are stripped first to preserve
// 100% accurate token/latency metrics before ever dropping events at 100%.
func (r *MoziaTelemetryRuntime) Enqueue(evt *MoziaTelemetryEvent) bool {
	if evt == nil {
		return false
	}
	cfg := r.getSetting()
	maxBytes := effectiveMaxQueueBytes(cfg)

	r.queueMu.RLock()
	q := r.queue
	r.queueMu.RUnlock()

	qLen := len(q)
	qCap := cap(q)
	curBytes := r.queueBytes.Load()
	evBytes := estimateEventBytes(evt)

	// High-water graceful degradation (>= 70% count or bytes): preserve metrics, drop bulky text.
	highWaterCount := qCap >= 4 && (qLen+1)*10 >= qCap*7
	highWaterBytes := maxBytes > 0 && (curBytes+evBytes)*10 >= maxBytes*7
	if highWaterCount || highWaterBytes {
		if stripEventBodies(evt) {
			evBytes = estimateEventBytes(evt)
			r.degradedTotal.Add(1)
			r.alerter.Notify(
				cfg.AlertWebhookURL,
				"queue_high_water_degraded",
				"遥测内存队列超 70% 高水位，已自动剥离正文保指标",
				fmt.Sprintf("当前队列: %d/%d 条, 内存: %.1f/%.1f MiB", qLen, qCap, float64(curBytes)/(1024*1024), float64(maxBytes)/(1024*1024)),
			)
		}
	}

	if maxBytes > 0 && curBytes+evBytes > maxBytes {
		r.droppedTotal.Add(1)
		r.alerter.Notify(
			cfg.AlertWebhookURL,
			"queue_dropped",
			"遥测内存队列达到上限，发生事件丢弃",
			fmt.Sprintf("当前队列: %d/%d 条, 内存: %.1f/%.1f MiB, 累计丢弃: %d", qLen, qCap, float64(curBytes)/(1024*1024), float64(maxBytes)/(1024*1024), r.droppedTotal.Load()),
		)
		return false
	}

	evt.approxBytes = evBytes
	select {
	case q <- evt:
		r.queueBytes.Add(evBytes)
		r.enqueuedTotal.Add(1)
		return true
	default:
		r.droppedTotal.Add(1)
		r.alerter.Notify(
			cfg.AlertWebhookURL,
			"queue_dropped",
			"遥测内存队列已满，发生事件丢弃",
			fmt.Sprintf("当前队列: %d/%d 条, 累计丢弃: %d", qLen, qCap, r.droppedTotal.Load()),
		)
		return false
	}
}

func (r *MoziaTelemetryRuntime) releaseQueuedBytes(evt *MoziaTelemetryEvent) {
	if evt == nil || evt.approxBytes <= 0 {
		return
	}
	if r.queueBytes.Add(-evt.approxBytes) < 0 {
		r.queueBytes.Store(0)
	}
}

type moziaDeliveryStatus int

const (
	deliveryOK moziaDeliveryStatus = iota
	deliveryRetryableErr
	deliveryPermanentErr
)

func compressTelemetryBatch(batch []*MoziaTelemetryEvent) ([]byte, error) {
	raw, err := json.Marshal(struct {
		Events []*MoziaTelemetryEvent `json:"events"`
	}{Events: batch})
	if err != nil {
		return nil, err
	}
	var gzBuf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return gzBuf.Bytes(), nil
}

func decompressTelemetryBatch(gzData []byte) ([]*MoziaTelemetryEvent, error) {
	gz, err := gzip.NewReader(bytes.NewReader(gzData))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	var payload struct {
		Events []*MoziaTelemetryEvent `json:"events"`
	}
	if err := json.NewDecoder(io.LimitReader(gz, 32<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Events, nil
}

func isSplittableTransportError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (r *MoziaTelemetryRuntime) postCompressedBatchToEndpoint(ctx context.Context, cfg system_setting.MoziaTelemetrySetting, endpoint string, gzData []byte, isLast bool) (moziaDeliveryStatus, bool, bool, string) {
	reqCtx, cancel := context.WithTimeout(ctx, attemptHTTPTimeout(cfg, isLast))
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(gzData))
	if err != nil {
		return deliveryPermanentErr, false, true, err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+cfg.TelemetrySecret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return deliveryRetryableErr, isSplittableTransportError(err), true, err.Error()
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
			return deliveryRetryableErr, false, true, "ingest unexpected text/html response"
		}
		return deliveryOK, false, false, ""
	}
	errMsg := fmt.Sprintf("ingest HTTP %d", resp.StatusCode)
	switch {
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return deliveryPermanentErr, true, true, errMsg
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusGatewayTimeout:
		return deliveryRetryableErr, true, true, errMsg
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return deliveryRetryableErr, false, true, errMsg
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		// If a proxy relay misroutes or rejects by IP allowlist, allow failing over to the direct fallback URL.
		return deliveryPermanentErr, false, true, errMsg
	default:
		return deliveryPermanentErr, false, false, errMsg
	}
}

func (r *MoziaTelemetryRuntime) postCompressedBatch(ctx context.Context, cfg system_setting.MoziaTelemetrySetting, gzData []byte) (moziaDeliveryStatus, bool, string) {
	endpoints := r.orderedEndpoints(cfg.IngestURL)
	if len(endpoints) == 0 {
		return deliveryPermanentErr, false, "ingest_url not configured"
	}

	var (
		lastStatus     moziaDeliveryStatus = deliveryRetryableErr
		lastSplittable bool
		lastErrMsg     string
	)
	for i, endpoint := range endpoints {
		isLast := i == len(endpoints)-1
		status, splittable, canFailover, errMsg := r.postCompressedBatchToEndpoint(ctx, cfg, endpoint, gzData, isLast)
		if status == deliveryOK {
			r.markEndpointHealthy(endpoint)
			return deliveryOK, false, ""
		}
		lastStatus, lastSplittable, lastErrMsg = status, splittable, errMsg
		if ctx.Err() != nil || isLast || !canFailover {
			return status, splittable, errMsg
		}
		r.markEndpointFailed(endpoint)
	}
	return lastStatus, lastSplittable, lastErrMsg
}

func (r *MoziaTelemetryRuntime) sleepOrStop(d time.Duration) bool {
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-r.stopCh:
		return false
	case <-timer.C:
		return true
	}
}

func (r *MoziaTelemetryRuntime) retryCompressedAfterFirstFailure(ctx context.Context, cfg system_setting.MoziaTelemetrySetting, gzData []byte, lastErr string) (moziaDeliveryStatus, bool, string) {
	errMsg := lastErr
	for _, backoff := range r.retryBackoffs {
		if !r.sleepOrStop(backoff) {
			return deliveryRetryableErr, false, errMsg
		}
		if ctx.Err() != nil {
			return deliveryRetryableErr, false, errMsg
		}
		status, splittable, retryErr := r.postCompressedBatch(ctx, cfg, gzData)
		if status != deliveryRetryableErr || splittable {
			return status, splittable, retryErr
		}
		errMsg = retryErr
	}
	return deliveryRetryableErr, false, errMsg
}

func (r *MoziaTelemetryRuntime) writeToSpool(cfg system_setting.MoziaTelemetrySetting, gzData []byte, eventCount int) bool {
	if !cfg.SpoolEnabled || strings.TrimSpace(cfg.SpoolDir) == "" {
		return false
	}
	evicted, err := r.spool.WriteBatch(cfg.SpoolDir, int64(cfg.SpoolMaxBytes), gzData, eventCount)
	if err != nil {
		r.recordSendError("spool write failed: " + err.Error())
		return false
	}
	if evicted > 0 {
		r.spoolDroppedTotal.Add(evicted)
	}
	files, bytesUsed := r.spool.Stats(cfg.SpoolDir)
	maxBytes := int64(cfg.SpoolMaxBytes)
	if maxBytes <= 0 {
		maxBytes = 80 * 1024 * 1024
	}
	if bytesUsed*10 >= maxBytes*7 {
		r.alerter.Notify(
			cfg.AlertWebhookURL,
			"spool_high_water",
			"遥测磁盘 Spool 水位超过 70%",
			fmt.Sprintf("积压文件: %d 个, 已用: %.1f/%.1f MiB, 轮转丢弃事件: %d", files, float64(bytesUsed)/(1024*1024), float64(maxBytes)/(1024*1024), r.spoolDroppedTotal.Load()),
		)
	}
	return true
}

func (r *MoziaTelemetryRuntime) shipperLoop() {
	defer close(r.shipperDone)

	var replayBackoff time.Duration
	var nextReplayAt time.Time

	for {
		r.queueMu.RLock()
		q := r.queue
		r.queueMu.RUnlock()

		select {
		case <-r.stopCh:
			r.drainOnShutdown(q)
			return
		default:
		}

		cfg := r.getSetting()
		flushInterval := time.Duration(cfg.FlushIntervalMS) * time.Millisecond
		if flushInterval <= 0 {
			flushInterval = 2 * time.Second
		}
		batchSize := cfg.BatchSize
		if batchSize <= 0 {
			batchSize = 5
		}
		maxBatchBytes := effectiveMaxBatchBytes(cfg)

		spoolActive := cfg.SpoolEnabled && strings.TrimSpace(cfg.SpoolDir) != "" && r.spool.HasFiles(cfg.SpoolDir)

		// If spool has pending files and backoff elapsed, replay oldest file first (strict FIFO ordering).
		if spoolActive && (nextReplayAt.IsZero() || !time.Now().Before(nextReplayAt)) {
			ok, errMsg := r.replayOneSpoolFile(cfg)
			if ok {
				replayBackoff = 0
				nextReplayAt = time.Time{}
				// Interleave draining live queue into spool tail so RAM never fills while replaying.
				if len(q) > 0 {
					batch := r.drainBatchNonBlocking(q, batchSize, maxBatchBytes)
					if len(batch) > 0 {
						r.spoolOrSendBatch(cfg, batch, true)
					}
				}
				continue
			}
			if errMsg != "" {
				if replayBackoff <= 0 {
					replayBackoff = r.replayBaseBackoff
					if replayBackoff <= 0 {
						replayBackoff = 10 * time.Second
					}
				} else {
					replayBackoff *= 2
					if replayBackoff > 60*time.Second {
						replayBackoff = 60 * time.Second
					}
				}
				nextReplayAt = time.Now().Add(replayBackoff)
			}
		}

		batch := make([]*MoziaTelemetryEvent, 0, batchSize)
		var batchBytes int64

		if spoolActive {
			waitDur := time.Until(nextReplayAt)
			if waitDur < 50*time.Millisecond {
				waitDur = 50 * time.Millisecond
			}
			replayTimer := time.NewTimer(waitDur)
			select {
			case <-r.stopCh:
				replayTimer.Stop()
				r.drainOnShutdown(q)
				return
			case first := <-q:
				replayTimer.Stop()
				r.releaseQueuedBytes(first)
				batch = append(batch, first)
				batchBytes += first.approxBytes
			case <-replayTimer.C:
				continue
			}
		} else {
			select {
			case <-r.stopCh:
				r.drainOnShutdown(q)
				return
			case first := <-q:
				r.releaseQueuedBytes(first)
				batch = append(batch, first)
				batchBytes += first.approxBytes
			}
		}

		timer := time.NewTimer(flushInterval)
	collect:
		for len(batch) < batchSize && batchBytes < maxBatchBytes {
			select {
			case <-r.stopCh:
				timer.Stop()
				if len(batch) > 0 {
					r.flushBatchForShutdown(cfg, batch, spoolActive)
				}
				r.drainOnShutdown(q)
				return
			case evt := <-q:
				r.releaseQueuedBytes(evt)
				batch = append(batch, evt)
				batchBytes += evt.approxBytes
			case <-timer.C:
				break collect
			}
		}
		timer.Stop()

		if len(batch) > 0 {
			spooled := r.spoolOrSendBatch(cfg, batch, spoolActive)
			if spooled && nextReplayAt.IsZero() {
				base := r.replayBaseBackoff
				if base <= 0 {
					base = 10 * time.Second
				}
				replayBackoff = base
				nextReplayAt = time.Now().Add(replayBackoff)
			}
		}
	}
}

func (r *MoziaTelemetryRuntime) drainBatchNonBlocking(q chan *MoziaTelemetryEvent, maxCount int, maxBytes int64) []*MoziaTelemetryEvent {
	batch := make([]*MoziaTelemetryEvent, 0, maxCount)
	var bytesAcc int64
	for len(batch) < maxCount && bytesAcc < maxBytes {
		select {
		case evt := <-q:
			r.releaseQueuedBytes(evt)
			batch = append(batch, evt)
			bytesAcc += evt.approxBytes
		default:
			return batch
		}
	}
	return batch
}

func (r *MoziaTelemetryRuntime) spoolEvents(cfg system_setting.MoziaTelemetrySetting, batch []*MoziaTelemetryEvent) bool {
	if len(batch) == 0 {
		return false
	}
	gzData, err := compressTelemetryBatch(batch)
	if err != nil {
		r.failedTotal.Add(int64(len(batch)))
		r.recordSendError(err.Error())
		return false
	}
	if r.writeToSpool(cfg, gzData, len(batch)) {
		return true
	}
	r.failedTotal.Add(int64(len(batch)))
	return false
}

// spoolOrSendBatch sends a live batch (or appends to spool tail when spool is active to preserve
// strict chronological ordering for session prefix diffing). Returns true if written to spool.
func (r *MoziaTelemetryRuntime) spoolOrSendBatch(cfg system_setting.MoziaTelemetrySetting, batch []*MoziaTelemetryEvent, spoolActive bool) bool {
	if !cfg.Enabled || len(parseTelemetryEndpointURLs(cfg.IngestURL)) == 0 || cfg.TelemetrySecret == "" || len(batch) == 0 {
		return false
	}
	if spoolActive {
		return r.spoolEvents(cfg, batch)
	}
	return r.sendLiveBatchAdaptive(context.Background(), cfg, batch)
}

func (r *MoziaTelemetryRuntime) sendLiveBatchAdaptive(ctx context.Context, cfg system_setting.MoziaTelemetrySetting, batch []*MoziaTelemetryEvent) bool {
	if len(batch) == 0 {
		return false
	}
	gzData, err := compressTelemetryBatch(batch)
	if err != nil {
		r.failedTotal.Add(int64(len(batch)))
		r.recordSendError(err.Error())
		return false
	}

	status, splittable, errMsg := r.postCompressedBatch(ctx, cfg, gzData)
	if status == deliveryRetryableErr && (!splittable || len(batch) <= 1) {
		status, splittable, errMsg = r.retryCompressedAfterFirstFailure(ctx, cfg, gzData, errMsg)
	}

	if splittable && len(batch) > 1 && status != deliveryOK {
		mid := len(batch) / 2
		r.recordSendError("batch split after " + errMsg)
		leftSpooled := r.sendLiveBatchAdaptive(ctx, cfg, batch[:mid])
		if leftSpooled {
			// Preserve strict FIFO ordering: never send right half ahead of spooled left half.
			_ = r.spoolEvents(cfg, batch[mid:])
			return true
		}
		return r.sendLiveBatchAdaptive(ctx, cfg, batch[mid:])
	}

	switch status {
	case deliveryOK:
		r.sentTotal.Add(int64(len(batch)))
		r.metaMu.Lock()
		r.lastSendAt = time.Now().Unix()
		r.lastSendError = ""
		r.metaMu.Unlock()
		return false
	case deliveryRetryableErr:
		r.recordSendError(errMsg)
		if r.writeToSpool(cfg, gzData, len(batch)) {
			r.alerter.Notify(
				cfg.AlertWebhookURL,
				"erp_delivery_spooled",
				"ERP 遥测接收端不可达，已切换至本地磁盘 Spool 暂存",
				fmt.Sprintf("错误: %s（本批 %d 条已安全落盘，ERP 恢复后自动按序重放）", truncateString(errMsg, 180), len(batch)),
			)
			return true
		}
		r.failedTotal.Add(int64(len(batch)))
		r.alerter.Notify(
			cfg.AlertWebhookURL,
			"erp_delivery_failed",
			"ERP 遥测推送失败且未启用磁盘缓冲，发生丢数",
			fmt.Sprintf("错误: %s, 累计失败: %d", truncateString(errMsg, 180), r.failedTotal.Load()),
		)
		return false
	default:
		// Permanent 4xx error: do not retry and do not poison the spool.
		r.failedTotal.Add(int64(len(batch)))
		r.recordSendError(errMsg)
		r.alerter.Notify(
			cfg.AlertWebhookURL,
			"erp_delivery_permanent_error",
			"ERP 遥测推送返回永久性 4xx 错误",
			fmt.Sprintf("错误: %s（请检查共享密钥或协议版本，累计失败: %d）", truncateString(errMsg, 180), r.failedTotal.Load()),
		)
		return false
	}
}

func (r *MoziaTelemetryRuntime) trySplitSpoolFile(cfg system_setting.MoziaTelemetrySetting, file *moziaSpoolFile, gzData []byte) bool {
	if file == nil {
		return false
	}
	events, err := decompressTelemetryBatch(gzData)
	if err != nil || len(events) <= 1 {
		return false
	}
	mid := len(events) / 2
	leftGz, err := compressTelemetryBatch(events[:mid])
	if err != nil {
		return false
	}
	rightGz, err := compressTelemetryBatch(events[mid:])
	if err != nil {
		return false
	}
	return r.spool.ReplaceWithSplit(cfg.SpoolDir, file, leftGz, mid, rightGz, len(events)-mid) == nil
}

func (r *MoziaTelemetryRuntime) replayOneSpoolFile(cfg system_setting.MoziaTelemetrySetting) (bool, string) {
	if !cfg.Enabled || len(parseTelemetryEndpointURLs(cfg.IngestURL)) == 0 || cfg.TelemetrySecret == "" {
		return false, ""
	}
	oldest, _, _, err := r.spool.PeekOldest(cfg.SpoolDir)
	if err != nil || oldest == nil {
		return false, ""
	}
	gzData, err := os.ReadFile(oldest.Path)
	if err != nil {
		_ = r.spool.Remove(oldest.Path)
		return true, ""
	}
	status, splittable, errMsg := r.postCompressedBatch(context.Background(), cfg, gzData)
	switch status {
	case deliveryOK:
		_ = r.spool.Remove(oldest.Path)
		r.sentTotal.Add(int64(oldest.EventCount))
		r.replayedTotal.Add(int64(oldest.EventCount))
		r.metaMu.Lock()
		r.lastSendAt = time.Now().Unix()
		r.lastSendError = ""
		r.metaMu.Unlock()
		return true, ""
	case deliveryPermanentErr:
		if splittable && r.trySplitSpoolFile(cfg, oldest, gzData) {
			r.recordSendError("spool split after " + errMsg)
			return true, ""
		}
		_ = r.spool.Remove(oldest.Path)
		r.failedTotal.Add(int64(oldest.EventCount))
		r.recordSendError("spool poison dropped: " + errMsg)
		return true, ""
	default:
		if splittable && r.trySplitSpoolFile(cfg, oldest, gzData) {
			r.recordSendError("spool split after " + errMsg)
			return true, ""
		}
		r.recordSendError(errMsg)
		return false, errMsg
	}
}

func (r *MoziaTelemetryRuntime) flushBatchForShutdown(cfg system_setting.MoziaTelemetrySetting, batch []*MoziaTelemetryEvent, spoolActive bool) {
	if len(batch) == 0 || !cfg.Enabled || len(parseTelemetryEndpointURLs(cfg.IngestURL)) == 0 || cfg.TelemetrySecret == "" {
		return
	}
	gzData, err := compressTelemetryBatch(batch)
	if err != nil {
		r.failedTotal.Add(int64(len(batch)))
		return
	}
	if !spoolActive {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		status, _, errMsg := r.postCompressedBatch(ctx, cfg, gzData)
		cancel()
		if status == deliveryOK {
			r.sentTotal.Add(int64(len(batch)))
			r.metaMu.Lock()
			r.lastSendAt = time.Now().Unix()
			r.lastSendError = ""
			r.metaMu.Unlock()
			return
		}
		if status == deliveryPermanentErr {
			r.failedTotal.Add(int64(len(batch)))
			r.recordSendError(errMsg)
			return
		}
	}
	if !r.writeToSpool(cfg, gzData, len(batch)) {
		r.failedTotal.Add(int64(len(batch)))
	}
}

func (r *MoziaTelemetryRuntime) drainOnShutdown(q chan *MoziaTelemetryEvent) {
	cfg := r.getSetting()
	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = 5
	}
	maxBatchBytes := effectiveMaxBatchBytes(cfg)
	spoolActive := cfg.SpoolEnabled && strings.TrimSpace(cfg.SpoolDir) != "" && r.spool.HasFiles(cfg.SpoolDir)
	for {
		batch := r.drainBatchNonBlocking(q, batchSize, maxBatchBytes)
		if len(batch) == 0 {
			return
		}
		r.flushBatchForShutdown(cfg, batch, spoolActive)
		if !spoolActive && cfg.SpoolEnabled && strings.TrimSpace(cfg.SpoolDir) != "" {
			spoolActive = r.spool.HasFiles(cfg.SpoolDir)
		}
	}
}

func (r *MoziaTelemetryRuntime) recordSendError(msg string) {
	r.metaMu.Lock()
	r.lastSendError = truncateString(msg, 240)
	r.metaMu.Unlock()
}

// Stats returns a thread-safe operational snapshot for the TokenPower gateway admin UI.
func (r *MoziaTelemetryRuntime) Stats() MoziaTelemetryStats {
	cfg := r.getSetting()
	snap := r.policyCache.Load()
	wlCount := 0
	if snap != nil {
		wlCount = len(snap.entries)
	}
	r.queueMu.RLock()
	qLen := len(r.queue)
	qCap := cap(r.queue)
	r.queueMu.RUnlock()

	spoolFiles, spoolBytes := 0, int64(0)
	if cfg.SpoolEnabled && strings.TrimSpace(cfg.SpoolDir) != "" {
		spoolFiles, spoolBytes = r.spool.Stats(cfg.SpoolDir)
	}

	r.metaMu.RLock()
	lastSyncAt := r.lastPolicySyncAt
	lastPolicyErr := r.lastPolicyError
	lastSendAt := r.lastSendAt
	lastSendErr := r.lastSendError
	r.metaMu.RUnlock()

	return MoziaTelemetryStats{
		Enabled:             cfg.Enabled,
		IngestURLConfigured: len(parseTelemetryEndpointURLs(cfg.IngestURL)) > 0,
		PolicyURLConfigured: len(parseTelemetryEndpointURLs(cfg.PolicyURL)) > 0,
		SecretConfigured:    cfg.TelemetrySecret != "",
		QueueDepth:          qLen,
		QueueCapacity:       qCap,
		QueueBytes:          r.queueBytes.Load(),
		MaxQueueBytes:       effectiveMaxQueueBytes(cfg),
		WhitelistCount:      wlCount,
		EnqueuedTotal:       r.enqueuedTotal.Load(),
		SentTotal:           r.sentTotal.Load(),
		DroppedTotal:        r.droppedTotal.Load(),
		DegradedTotal:       r.degradedTotal.Load(),
		FailedTotal:         r.failedTotal.Load(),
		BypassedTotal:       r.bypassedTotal.Load(),
		ReplayedTotal:       r.replayedTotal.Load(),
		SpoolFiles:          spoolFiles,
		SpoolBytes:          spoolBytes,
		SpoolDroppedTotal:   r.spoolDroppedTotal.Load(),
		LastPolicySyncAt:    lastSyncAt,
		LastPolicyError:     lastPolicyErr,
		LastSendAt:          lastSendAt,
		LastSendError:       lastSendErr,
	}
}

func extractNativeSessionHeader(hdr http.Header) (string, string) {
	for _, name := range moziaNativeSessionHeaders {
		if v := strings.TrimSpace(hdr.Get(name)); v != "" {
			inferredAgent := ""
			switch name {
			case "x-claude-code-session-id":
				inferredAgent = "claude"
			case "x-opencode-session":
				inferredAgent = "opencode"
			case "x-conversation-id":
				inferredAgent = "workbuddy"
			case "x-deepseek-harness-session-id":
				inferredAgent = "dsh"
			}
			return hashNativeSession(v), inferredAgent
		}
	}
	return "", ""
}

func inferNativeAgentFromUA(hdr http.Header) string {
	ua := strings.ToLower(strings.TrimSpace(hdr.Get("User-Agent")))
	switch {
	case strings.Contains(ua, "claude-cli"), strings.Contains(ua, "claude-code"):
		return "claude"
	case strings.Contains(ua, "codex"):
		return "codex"
	case strings.Contains(ua, "opencode"):
		return "opencode"
	case strings.Contains(ua, "cursor"):
		return "cursor"
	case strings.Contains(ua, "workbuddy"), strings.Contains(ua, "codebuddy"):
		return "workbuddy"
	case strings.Contains(ua, "curl"):
		return "curl"
	case strings.Contains(ua, "python"), strings.Contains(ua, "openai-python"), strings.Contains(ua, "anthropic-python"):
		return "python-sdk"
	case strings.Contains(ua, "openai-node"), strings.Contains(ua, "anthropic-typescript"), strings.Contains(ua, "node"):
		return "node-sdk"
	default:
		return ""
	}
}

// MoziaContextCaptureAndStrip extracts all 15 X-Mozia-* context headers + X-Mozia-Internal-Bypass
// (and passively inspects native client session headers) into Gin context, then IMMEDIATELY strips
// every X-Mozia-* header before upstream relay.
func MoziaContextCaptureAndStrip() gin.HandlerFunc {
	return func(c *gin.Context) {
		hdr := c.Request.Header
		// Preserve already-captured context on re-entrant engine.HandleContext (e.g. /p/:project/*proxyPath).
		if _, ok := getMoziaClientContext(c.Request); ok {
			stripMoziaHeaders(hdr)
			c.Next()
			return
		}

		ctx := MoziaClientContext{
			Repo:           truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Repo")), 128),
			RepoScope:      truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Repo-Scope")), 24),
			Subdir:         truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Subdir")), 128),
			Branch:         truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Branch")), 96),
			Commit:         truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Commit")), 16),
			Worktree:       truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Worktree")), 8),
			WorkDir:        truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Work-Dir")), 256),
			Session:        truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Session")), 64),
			Agent:          truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Agent")), 64),
			Subagent:       truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Subagent")), 64),
			Caller:         truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Caller")), 64),
			Via:            truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Via")), 64),
			Device:         truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Device")), 64),
			Plugin:         truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Plugin")), 32),
			Scene:          truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Scene")), 64),
			Ref:            truncateString(strings.TrimSpace(hdr.Get("X-Mozia-Ref")), 128),
			Extra:          extractMoziaExtraHeaders(hdr),
			InternalBypass: strings.TrimSpace(hdr.Get("X-Mozia-Internal-Bypass")),
		}
		if rawTs := strings.TrimSpace(hdr.Get("X-Mozia-Client-Ts")); rawTs != "" {
			if parsed, err := strconv.ParseInt(rawTs, 10, 64); err == nil && parsed > 0 {
				ctx.ClientTs = parsed
			}
		}

		// Passive native session/subagent fallback for non-Magpie clients (never stripped from upstream).
		if ctx.Session == "" {
			natSess, natAgent := extractNativeSessionHeader(hdr)
			ctx.NativeSession = natSess
			if ctx.Agent == "" {
				if natAgent != "" {
					ctx.NativeAgent = natAgent
				} else {
					ctx.NativeAgent = inferNativeAgentFromUA(hdr)
				}
			}
		}
		if ctx.Subagent == "" {
			if rawSub := strings.TrimSpace(hdr.Get("x-claude-code-agent-id")); rawSub != "" {
				ctx.NativeSubagent = truncateString(rawSub, 64)
			}
		}

		// Strip EVERY X-Mozia-* header unconditionally so nothing leaks upstream.
		stripMoziaHeaders(hdr)

		setMoziaClientContext(c, ctx)
		c.Next()
	}
}

func extractMoziaExtraHeaders(hdr http.Header) map[string]string {
	const prefix = "x-mozia-extra-"
	var extra map[string]string
	for name, vals := range hdr {
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, prefix) || len(vals) == 0 {
			continue
		}
		key := lower[len(prefix):]
		if !moziaExtraKeyRe.MatchString(key) {
			continue
		}
		val := truncateString(strings.TrimSpace(vals[0]), 128)
		if val == "" || strings.Contains(strings.ToLower(val), "sk-") {
			continue
		}
		if extra == nil {
			extra = make(map[string]string, 4)
		}
		if len(extra) >= 12 {
			break
		}
		extra[key] = val
	}
	return extra
}

func stripMoziaHeaders(hdr http.Header) {
	for name := range hdr {
		if strings.HasPrefix(strings.ToLower(name), "x-mozia-") {
			delete(hdr, name)
		}
	}
}

// MoziaProjectPrefixProxy rewrites /p/:project/v1/... and /p/:project/v1beta/...
// to the canonical relay route while recording url_project_tag in request context.
func MoziaProjectPrefixProxy(engine *gin.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		project := strings.TrimSpace(c.Param("project"))
		proxyPath := c.Param("proxyPath")
		if !moziaProjectTagRe.MatchString(project) ||
			(!strings.HasPrefix(proxyPath, "/v1/") && !strings.HasPrefix(proxyPath, "/v1beta/")) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"error": gin.H{"message": "Invalid project relay path", "type": "invalid_request_error"},
			})
			return
		}
		mc, _ := getMoziaClientContext(c.Request)
		mc.URLProjectTag = project
		setMoziaClientContext(c, mc)
		c.Request.URL.Path = proxyPath
		engine.HandleContext(c)
		c.Abort()
	}
}

// MoziaTelemetryCapture runs right after TokenAuth() on relay routes.
// Non-whitelisted keys and bypassed internal calls incur near-zero overhead.
func MoziaTelemetryCapture() gin.HandlerFunc {
	return MoziaTelemetryCaptureWithRuntime(DefaultMoziaTelemetry())
}

// MoziaTelemetryCaptureWithRuntime returns the capture middleware bound to a specific runtime.
func MoziaTelemetryCaptureWithRuntime(rt *MoziaTelemetryRuntime) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost || !isTelemetryRelayPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		cfg := rt.getSetting()
		if !cfg.Enabled {
			c.Next()
			return
		}

		clientCtx, _ := getMoziaClientContext(c.Request)

		// Anti-Loop Safeguard #2: valid HMAC internal bypass skips capture completely.
		if clientCtx.InternalBypass != "" && VerifyMoziaInternalBypass(clientCtx.InternalBypass, cfg.TelemetrySecret, time.Now()) {
			rt.bypassedTotal.Add(1)
			c.Next()
			return
		}

		tokenKey := c.GetString("token_key")
		fingerprint := ComputeMoziaKeyFingerprint(tokenKey)
		if fingerprint == "" {
			c.Next()
			return
		}
		entry, ok := rt.lookupPolicy(fingerprint)
		if !ok {
			c.Next()
			return
		}

		started := time.Now()
		captureLevel := entry.CaptureLevel
		if captureLevel == "" {
			captureLevel = "prompt_and_reply"
		}
		rawReqBytes, bodyReadErr := captureRequestBodyBounded(c, cfg.MaxBodyBytes)
		reqMeta := parseTelemetryRequestMeta(rawReqBytes, c.Request.URL.Path)
		var reqBytes []byte
		if captureLevel != "metrics_only" && len(rawReqBytes) > 0 {
			reqBytes = trimTelemetryRequestJSON(rawReqBytes, cfg.MaxBodyBytes)
		}
		rawReqBytes = nil

		protocol := inferTelemetryProtocol(c.Request.URL.Path)
		tee := newMoziaResponseTee(c.Writer, started, protocol, cfg.MaxBodyBytes, captureLevel == "prompt_and_reply")
		c.Writer = tee
		c.Next()
		tee.Finalize()

		ended := time.Now()
		status := tee.Status()
		if status == 0 {
			status = http.StatusOK
		}

		reqID := c.GetString(common.RequestIdKey)
		if reqID == "" {
			reqID = strings.TrimSpace(tee.Header().Get("X-Oneapi-Request-Id"))
		}

		errType := tee.errorType
		if bodyReadErr != nil {
			switch {
			case errors.Is(bodyReadErr, context.Canceled) || errors.Is(c.Request.Context().Err(), context.Canceled):
				errType = "cancelled"
			case common.IsRequestBodyTooLargeError(bodyReadErr):
				errType = "http_error"
			default:
				errType = "network_error"
			}
		} else if errType == "" && status >= 400 {
			errType = "http_error"
		}

		model := reqMeta.Model
		if model == "" || model == "unknown" {
			if ctxModel := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyOriginalModel)); ctxModel != "" {
				model = truncateString(ctxModel, 128)
			}
		}
		if model == "" || model == "unknown" {
			if respModel := strings.TrimSpace(tee.responseModel); respModel != "" {
				model = truncateString(respModel, 128)
			}
		}
		if model == "" {
			model = "unknown"
		}
		if model == "unknown" && tee.inputTokens == nil && tee.outputTokens == nil && (bodyReadErr != nil || status >= 400) {
			return
		}

		evt := &MoziaTelemetryEvent{
			TraceID:         randomHex(16),
			SpanID:          randomHex(8),
			RequestID:       truncateString(reqID, 96),
			ResponseID:      truncateString(tee.responseID, 96),
			KeyFingerprint:  fingerprint,
			KeyID:           entry.KeyID,
			MemberCode:      entry.MemberCode,
			CaptureLevel:    captureLevel,
			DefaultProject:  entry.DefaultProject,
			Path:            c.Request.URL.Path,
			Protocol:        protocol,
			Model:           model,
			ResponseMode:    tee.responseMode(),
			ReasoningEffort: reqMeta.ReasoningEffort,
			ToolsConfigured: reqMeta.ToolsConfigured,
			StartedAtMS:     started.UnixMilli(),
			EndedAtMS:       ended.UnixMilli(),
			FirstTextMS:     tee.firstTextMS,
			HTTPStatus:      status,
			ErrorType:       errType,
			InputTokens:     tee.inputTokens,
			OutputTokens:    tee.outputTokens,
			CachedTokens:    tee.cachedTokens,
			ReasoningTokens: tee.reasoningTokens,
			Context:         clientCtx,
		}
		if captureLevel != "metrics_only" && len(reqBytes) > 0 {
			evt.RequestBody = string(reqBytes)
		}
		if captureLevel == "prompt_and_reply" {
			if tee.isSSE {
				// Store exactly ONE authoritative reply payload matching ERP extract_response_parts precedence
				// (eliminates 2x-3x duplicate memory/JSON/gzip overhead on low-spec gateway hosts).
				if len(tee.responsesCompletedBody) > 0 {
					evt.ResponseBody = string(tee.responsesCompletedBody)
				} else if parts := tee.buildStreamParts(); len(parts) > 0 {
					evt.ResponseParts = parts
				} else if tee.replyText.Len() > 0 {
					evt.ResponseText = tee.replyText.String()
				}
			} else if tee.jsonBuf.Len() > 0 {
				evt.ResponseBody = tee.jsonBuf.String()
			}
		}

		rt.Enqueue(evt)
	}
}

func isTelemetryRelayPath(path string) bool {
	if path == "/v1/responses" || path == "/v1/chat/completions" || path == "/v1/completions" || path == "/v1/messages" {
		return true
	}
	return (strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) &&
		strings.Contains(path, ":")
}

func inferTelemetryProtocol(path string) string {
	switch {
	case strings.HasPrefix(path, "/v1beta/models/"), strings.HasPrefix(path, "/v1/models/"):
		return "gemini"
	case strings.HasSuffix(path, "/responses"):
		return "responses"
	case strings.HasSuffix(path, "/messages"):
		return "messages"
	default:
		return "completions"
	}
}

type telemetryReqMeta struct {
	Model           string
	ReasoningEffort string
	ToolsConfigured string
}

type telemetryReqMetaPayload struct {
	Model           string          `json:"model"`
	Tools           json.RawMessage `json:"tools"`
	Functions       json.RawMessage `json:"functions"`
	ReasoningEffort string          `json:"reasoning_effort"`
	Reasoning       *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	OutputConfig *struct {
		Effort string `json:"effort"`
	} `json:"output_config"`
	GenerationConfig *struct {
		ThinkingConfig *struct {
			ThinkingLevel string `json:"thinkingLevel"`
		} `json:"thinkingConfig"`
	} `json:"generationConfig"`
}

func hasNonEmptyJSONArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 2 && trimmed[0] == '['
}

func normalizeReasoningEffort(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return effort
	default:
		return ""
	}
}

func parseTelemetryRequestMeta(reqBytes []byte, path string) telemetryReqMeta {
	meta := telemetryReqMeta{Model: "unknown"}
	if m := moziaGeminiPathRe.FindStringSubmatch(path); len(m) == 2 && m[1] != "" {
		meta.Model = truncateString(m[1], 128)
	}
	if len(reqBytes) == 0 {
		return meta
	}
	var payload telemetryReqMetaPayload
	if err := json.Unmarshal(reqBytes, &payload); err != nil {
		parseTelemetryRequestMetaPartial(reqBytes, &meta)
		return meta
	}
	if model := strings.TrimSpace(payload.Model); model != "" {
		meta.Model = truncateString(model, 128)
	}
	if hasNonEmptyJSONArray(payload.Tools) || hasNonEmptyJSONArray(payload.Functions) {
		meta.ToolsConfigured = "yes"
	} else {
		meta.ToolsConfigured = "no"
	}
	var effort string
	if payload.Reasoning != nil && payload.Reasoning.Effort != "" {
		effort = payload.Reasoning.Effort
	}
	if effort == "" && payload.ReasoningEffort != "" {
		effort = payload.ReasoningEffort
	}
	if effort == "" && payload.OutputConfig != nil && payload.OutputConfig.Effort != "" {
		effort = payload.OutputConfig.Effort
	}
	if effort == "" && payload.GenerationConfig != nil && payload.GenerationConfig.ThinkingConfig != nil {
		effort = payload.GenerationConfig.ThinkingConfig.ThinkingLevel
	}
	meta.ReasoningEffort = normalizeReasoningEffort(effort)
	return meta
}

func skipJSONWhitespace(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
		i++
	}
	return i
}

// scanJSONStringEnd returns the index of the closing '"' for a JSON string literal starting at raw[start] == '"',
// or -1 if the string is truncated before closing.
func scanJSONStringEnd(raw []byte, start int) int {
	n := len(raw)
	for j := start + 1; j < n; j++ {
		if raw[j] == '\\' {
			j++
			continue
		}
		if raw[j] == '"' {
			return j
		}
	}
	return -1
}

// scanJSONValueEnd returns the index right AFTER a complete JSON value starting at raw[start],
// or -1 if the value is truncated or malformed before completion.
func scanJSONValueEnd(raw []byte, start int) int {
	n := len(raw)
	if start >= n {
		return -1
	}
	switch raw[start] {
	case '"':
		end := scanJSONStringEnd(raw, start)
		if end < 0 {
			return -1
		}
		return end + 1
	case '{', '[':
		depth := 0
		for i := start; i < n; i++ {
			switch raw[i] {
			case '"':
				end := scanJSONStringEnd(raw, i)
				if end < 0 {
					return -1
				}
				i = end
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
		return -1
	default:
		i := start
		for i < n && raw[i] != ',' && raw[i] != '}' && raw[i] != ']' &&
			raw[i] != ' ' && raw[i] != '\t' && raw[i] != '\r' && raw[i] != '\n' {
			i++
		}
		if i == start {
			return -1
		}
		return i
	}
}

func decodeJSONStringRaw(literal []byte) (string, bool) {
	if len(literal) < 2 || literal[0] != '"' || literal[len(literal)-1] != '"' {
		return "", false
	}
	inner := literal[1 : len(literal)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return string(inner), true
	}
	var s string
	if err := json.Unmarshal(literal, &s); err != nil {
		return "", false
	}
	return s, true
}

// parseTelemetryRequestMetaPartial extracts top-level metadata from a truncated JSON prefix
// when even the post-scrub body exceeded moziaMaxRawReadBytes.
func parseTelemetryRequestMetaPartial(raw []byte, meta *telemetryReqMeta) {
	n := len(raw)
	i := skipJSONWhitespace(raw, 0)
	if i >= n || raw[i] != '{' {
		return
	}
	i++
	for i < n {
		for i < n && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n' || raw[i] == ',') {
			i++
		}
		if i >= n || raw[i] == '}' || raw[i] != '"' {
			return
		}
		keyEnd := scanJSONStringEnd(raw, i)
		if keyEnd < 0 {
			return
		}
		key, ok := decodeJSONStringRaw(raw[i : keyEnd+1])
		if !ok {
			return
		}
		i = skipJSONWhitespace(raw, keyEnd+1)
		if i >= n || raw[i] != ':' {
			return
		}
		i = skipJSONWhitespace(raw, i+1)
		if i >= n {
			return
		}
		valStart := i
		valEnd := scanJSONValueEnd(raw, valStart)

		switch key {
		case "model":
			if valEnd > valStart && raw[valStart] == '"' {
				if model, ok := decodeJSONStringRaw(raw[valStart:valEnd]); ok {
					if trimmed := strings.TrimSpace(model); trimmed != "" {
						meta.Model = truncateString(trimmed, 128)
					}
				}
			}
		case "reasoning_effort":
			if meta.ReasoningEffort == "" && valEnd > valStart && raw[valStart] == '"' {
				if s, ok := decodeJSONStringRaw(raw[valStart:valEnd]); ok {
					if eff := normalizeReasoningEffort(s); eff != "" {
						meta.ReasoningEffort = eff
					}
				}
			}
		case "tools", "functions":
			if raw[valStart] == '[' {
				p := skipJSONWhitespace(raw, valStart+1)
				if p < n && raw[p] != ']' {
					meta.ToolsConfigured = "yes"
				}
			}
		case "reasoning", "output_config":
			if meta.ReasoningEffort == "" && valEnd > valStart && raw[valStart] == '{' {
				var obj struct {
					Effort string `json:"effort"`
				}
				if json.Unmarshal(raw[valStart:valEnd], &obj) == nil {
					if eff := normalizeReasoningEffort(obj.Effort); eff != "" {
						meta.ReasoningEffort = eff
					}
				}
			}
		case "generationConfig":
			if meta.ReasoningEffort == "" && valEnd > valStart && raw[valStart] == '{' {
				var obj struct {
					ThinkingConfig *struct {
						ThinkingLevel string `json:"thinkingLevel"`
					} `json:"thinkingConfig"`
				}
				if json.Unmarshal(raw[valStart:valEnd], &obj) == nil && obj.ThinkingConfig != nil {
					if eff := normalizeReasoningEffort(obj.ThinkingConfig.ThinkingLevel); eff != "" {
						meta.ReasoningEffort = eff
					}
				}
			}
		}

		if valEnd < 0 {
			return
		}
		i = valEnd
	}
}

// leanTelemetryJSON strips bulky inline base64 images/binary payloads BEFORE truncating
// to maxBytes using the streaming JSON string scanner (zero map[string]any tree allocation).
func leanTelemetryJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	if !bytes.Contains(raw, []byte("data:image/")) &&
		!bytes.Contains(raw, []byte("data:audio/")) &&
		!bytes.Contains(raw, []byte("data:application/pdf;base64,")) &&
		!bytes.Contains(raw, []byte(`"base64"`)) &&
		!bytes.Contains(raw, []byte(`"inlineData"`)) &&
		!bytes.Contains(raw, []byte(`"inline_data"`)) {
		return raw
	}
	out, _, err := scrubInlineMediaStream(bytes.NewReader(raw), int64(len(raw)), len(raw))
	if err != nil {
		return raw
	}
	return out
}

func looksLikeBase64Payload(content []byte) bool {
	sample := content
	if len(sample) > 128 {
		sample = sample[:128]
	}
	for _, b := range sample {
		isB64 := (b >= 'A' && b <= 'Z') ||
			(b >= 'a' && b <= 'z') ||
			(b >= '0' && b <= '9') ||
			b == '+' || b == '/' || b == '=' || b == '-' || b == '_'
		if !isB64 {
			return false
		}
	}
	return true
}

func updateTrailingBackslashes(prev int, chunk []byte) int {
	n := 0
	for i := len(chunk) - 1; i >= 0 && chunk[i] == '\\'; i-- {
		n++
	}
	if n == len(chunk) {
		return prev + n
	}
	return n
}

// scrubInlineMediaStream reads JSON from r (memory or disk BodyStorage) through a small buffered reader,
// stripping bulky inline base64 images/audio/PDF strings in-flight without materializing raw media
// payloads in Go heap memory, and capping the post-scrub output at maxOutBytes.
func scrubInlineMediaStream(r io.Reader, maxRawBytes int64, maxOutBytes int) ([]byte, bool, error) {
	if maxRawBytes <= 0 {
		maxRawBytes = moziaMaxStreamScanBytes
	}
	if maxOutBytes <= 0 {
		maxOutBytes = moziaMaxRawReadBytes
	}

	br := bufio.NewReaderSize(io.LimitReader(r, maxRawBytes), 32*1024)
	var out bytes.Buffer
	strBuf := make([]byte, 0, 272)
	expectingDataVal := false
	truncated := false

	writeByte := func(b byte) bool {
		if out.Len() >= maxOutBytes {
			truncated = true
			return false
		}
		_ = out.WriteByte(b)
		return true
	}
	writeBytes := func(p []byte) bool {
		if len(p) == 0 {
			return true
		}
		rem := maxOutBytes - out.Len()
		if rem <= 0 {
			truncated = true
			return false
		}
		if len(p) > rem {
			_, _ = out.Write(p[:rem])
			truncated = true
			return false
		}
		_, _ = out.Write(p)
		return true
	}

	for {
		b, err := br.ReadByte()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
		if b != '"' {
			if expectingDataVal && b != ' ' && b != '\t' && b != '\r' && b != '\n' && b != ':' {
				expectingDataVal = false
			}
			if !writeByte(b) {
				break
			}
			continue
		}

		// Phase A: read up to 257 content bytes (and finish any trailing escape pair) to classify this string.
		strBuf = strBuf[:0]
		escaped := false
		closed := false
		hitEOF := false
		for len(strBuf) <= 256 || escaped {
			c, rerr := br.ReadByte()
			if rerr == io.EOF {
				hitEOF = true
				truncated = true
				break
			}
			if rerr != nil {
				return nil, false, rerr
			}
			if escaped {
				strBuf = append(strBuf, c)
				escaped = false
				continue
			}
			if c == '\\' {
				strBuf = append(strBuf, c)
				escaped = true
				continue
			}
			if c == '"' {
				closed = true
				break
			}
			strBuf = append(strBuf, c)
		}

		if hitEOF {
			_ = writeByte('"')
			_ = writeBytes(strBuf)
			break
		}

		// Short string (<= 256 content bytes): never scrubbed; only check if it is the "data" key.
		if closed {
			if !writeByte('"') || !writeBytes(strBuf) || !writeByte('"') {
				break
			}
			if bytes.Equal(strBuf, []byte("data")) {
				expectingDataVal = false
				hitLimit := false
				for {
					nb, rerr := br.ReadByte()
					if rerr == io.EOF {
						break
					}
					if rerr != nil {
						return nil, false, rerr
					}
					if nb == ' ' || nb == '\t' || nb == '\r' || nb == '\n' {
						if !writeByte(nb) {
							hitLimit = true
							break
						}
						continue
					}
					if nb == ':' {
						expectingDataVal = true
						if !writeByte(nb) {
							hitLimit = true
						}
						break
					}
					_ = br.UnreadByte()
					break
				}
				if hitLimit {
					break
				}
			} else {
				expectingDataVal = false
			}
			continue
		}

		// Long string (> 256 content bytes): decide whether to skip in-stream and replace, or copy through.
		var replacement []byte
		if bytes.HasPrefix(strBuf, []byte("data:image/")) ||
			bytes.HasPrefix(strBuf, []byte("data:audio/")) ||
			bytes.HasPrefix(strBuf, []byte("data:application/pdf;base64,")) {
			replacement = []byte(`"[inline_media_omitted]"`)
		} else if expectingDataVal && looksLikeBase64Payload(strBuf) {
			replacement = []byte(`"[image_omitted]"`)
		}
		expectingDataVal = false

		if replacement != nil {
			trailingSlashes := 0
			closedInSkip := false
			for {
				slice, rerr := br.ReadSlice('"')
				if rerr == bufio.ErrBufferFull {
					trailingSlashes = updateTrailingBackslashes(trailingSlashes, slice)
					continue
				}
				if rerr == nil {
					bs := updateTrailingBackslashes(trailingSlashes, slice[:len(slice)-1])
					if bs%2 == 1 {
						trailingSlashes = 0
						continue
					}
					closedInSkip = true
					break
				}
				if rerr == io.EOF {
					truncated = true
					break
				}
				return nil, false, rerr
			}
			if !closedInSkip {
				break
			}
			if !writeBytes(replacement) {
				break
			}
			continue
		}

		// Normal long string: emit prefix and stream-copy until the unescaped closing quote.
		if !writeByte('"') || !writeBytes(strBuf) {
			break
		}
		trailingSlashes := 0
		stopAll := false
		for {
			slice, rerr := br.ReadSlice('"')
			if len(slice) > 0 && !writeBytes(slice) {
				stopAll = true
				break
			}
			if rerr == bufio.ErrBufferFull {
				trailingSlashes = updateTrailingBackslashes(trailingSlashes, slice)
				continue
			}
			if rerr == nil {
				bs := updateTrailingBackslashes(trailingSlashes, slice[:len(slice)-1])
				if bs%2 == 1 {
					trailingSlashes = 0
					continue
				}
				break
			}
			if rerr == io.EOF {
				truncated = true
				stopAll = true
				break
			}
			return nil, false, rerr
		}
		if stopAll {
			break
		}
	}

	return out.Bytes(), truncated, nil
}

func captureRequestBodyBounded(c *gin.Context, maxBytes int) ([]byte, error) {
	seeker, err := common.GetRequestBody(c)
	if err != nil {
		return nil, err
	}
	if seeker == nil {
		return nil, nil
	}
	reader, ok := seeker.(io.Reader)
	if !ok {
		return nil, nil
	}
	outLimit := maxBytes
	if outLimit < moziaMaxRawReadBytes {
		outLimit = moziaMaxRawReadBytes
	}
	rawScanLimit := int64(moziaMaxStreamScanBytes)
	if constant.MaxRequestBodyMB > 0 {
		if configured := int64(constant.MaxRequestBodyMB) << 20; configured > rawScanLimit {
			rawScanLimit = configured
		}
	}
	data, _, readErr := scrubInlineMediaStream(reader, rawScanLimit, outLimit)
	_, _ = seeker.Seek(0, io.SeekStart)
	// Keep c.Request.Body readable for handlers that read it directly instead of common.GetRequestBody.
	c.Request.Body = io.NopCloser(reader)
	if readErr != nil {
		return nil, readErr
	}
	return data, nil
}

// trimTelemetryRequestJSON strips bulky tool schemas (already recorded in tools_configured) and,
// when the body still exceeds maxBytes, trims oversized instructions and middle conversation turns
// so the shipped RequestBody ALWAYS remains valid JSON parseable by Mozia ERP.
func trimTelemetryRequestJSON(raw []byte, maxBytes int) []byte {
	if len(raw) == 0 || maxBytes <= 0 {
		return raw
	}
	hasTools := bytes.Contains(raw, []byte(`"tools"`)) || bytes.Contains(raw, []byte(`"functions"`))
	if len(raw) <= maxBytes && !hasTools {
		return raw
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		if len(raw) <= maxBytes {
			return raw
		}
		return truncateUTF8Bytes(raw, maxBytes)
	}

	// Step 1: Drop tool/function JSON schemas (ERP only stores tools_configured=yes|no).
	delete(obj, "tools")
	delete(obj, "functions")
	if out, err := json.Marshal(obj); err == nil && len(out) <= maxBytes {
		return out
	}

	// Step 2: Cap long top-level instructions/system strings (ERP stores up to 4000 chars per system block).
	const sysCap = 6000
	for _, key := range []string{"instructions", "system"} {
		if rawVal, ok := obj[key]; ok && len(rawVal) > sysCap {
			var s string
			if json.Unmarshal(rawVal, &s) == nil && len(s) > sysCap {
				if clipped, err := json.Marshal(truncateString(s, sysCap)); err == nil {
					obj[key] = clipped
				}
			}
		}
	}
	if out, err := json.Marshal(obj); err == nil && len(out) <= maxBytes {
		return out
	}

	// Step 3: Preserve opening turns (for session inference) + most recent turns in input/messages/contents.
	for _, listKey := range []string{"input", "messages", "contents"} {
		rawList, ok := obj[listKey]
		if !ok {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(rawList, &items) != nil || len(items) == 0 {
			continue
		}
		// Measure base overhead without this array.
		obj[listKey] = json.RawMessage("[]")
		baseBytes, err := json.Marshal(obj)
		if err != nil {
			continue
		}
		budget := maxBytes - len(baseBytes) - 64
		if budget < 1024 {
			budget = 1024
		}

		// Keep up to first 2 non-huge head items + newest tail items fitting inside budget.
		var kept []json.RawMessage
		used := 0
		headCount := 0
		for i := 0; i < len(items) && i < 2; i++ {
			if len(items[i]) <= budget/3 {
				kept = append(kept, items[i])
				used += len(items[i]) + 1
				headCount++
			}
		}
		var tail []json.RawMessage
		for i := len(items) - 1; i >= headCount; i-- {
			itemSize := len(items[i]) + 1
			if used+itemSize > budget {
				if len(tail) == 0 {
					// Ensure at least the newest turn survives even if slightly large
					if itemSize <= budget {
						tail = append(tail, items[i])
					}
				}
				break
			}
			tail = append(tail, items[i])
			used += itemSize
		}
		// Reverse tail back into chronological order
		for l, r := 0, len(tail)-1; l < r; l, r = l+1, r-1 {
			tail[l], tail[r] = tail[r], tail[l]
		}
		kept = append(kept, tail...)
		if encoded, err := json.Marshal(kept); err == nil {
			obj[listKey] = encoded
		}
		if out, err := json.Marshal(obj); err == nil && len(out) <= maxBytes {
			return out
		}
	}

	// Final fallback: keep model + previous_response_id + minimal latest item if still oversized.
	if out, err := json.Marshal(obj); err == nil {
		if len(out) <= maxBytes {
			return out
		}
		return truncateUTF8Bytes(out, maxBytes)
	}
	return truncateUTF8Bytes(raw, maxBytes)
}

func truncateUTF8Bytes(b []byte, maxBytes int) []byte {
	if len(b) <= maxBytes {
		return b
	}
	return []byte(truncateString(string(b), maxBytes))
}

type streamBlockAcc struct {
	order    int
	role     string
	kind     string
	name     string
	callID   string
	buf      bytes.Buffer
	cutChars int
}

// moziaResponseTee wraps gin.ResponseWriter to observe SSE/JSON responses with zero forwarding delay.
type moziaResponseTee struct {
	gin.ResponseWriter
	started      time.Time
	protocol     string
	maxBodyBytes int
	captureReply bool

	isSSE     bool
	sseLine   bytes.Buffer
	sseOver   bool
	jsonBuf   bytes.Buffer
	replyText bytes.Buffer

	// Structured streaming reconstruction across all 4 protocols
	streamBudgetUsed       int
	nextOrder              int
	anthropicBlocks        map[int]*streamBlockAcc
	chatToolCalls          map[int]*streamBlockAcc
	chatThinking           *streamBlockAcc
	chatText               *streamBlockAcc
	responsesCompleted     []json.RawMessage
	responsesCompletedBody []byte
	responsesThinking      *streamBlockAcc
	responsesText          *streamBlockAcc
	responsesCalls         map[string]*streamBlockAcc
	geminiThinking         *streamBlockAcc
	geminiText             *streamBlockAcc
	geminiExtraParts       []MoziaCapturedPart
	streamErrors           []string

	responseID      string
	responseModel   string
	firstTextMS     *int64
	inputTokens     *int64
	outputTokens    *int64
	cachedTokens    *int64
	reasoningTokens *int64
	errorType       string
}

func newMoziaResponseTee(w gin.ResponseWriter, started time.Time, protocol string, maxBodyBytes int, captureReply bool) *moziaResponseTee {
	return &moziaResponseTee{
		ResponseWriter: w,
		started:        started,
		protocol:       protocol,
		maxBodyBytes:   maxBodyBytes,
		captureReply:   captureReply,
	}
}

func (t *moziaResponseTee) detectMode() {
	if !t.isSSE {
		ct := strings.ToLower(t.Header().Get("Content-Type"))
		if strings.Contains(ct, "text/event-stream") {
			t.isSSE = true
		}
	}
}

func (t *moziaResponseTee) responseMode() string {
	t.detectMode()
	if t.isSSE {
		return "sse"
	}
	return "json"
}

func (t *moziaResponseTee) Write(p []byte) (int, error) {
	// Always write downstream first for zero latency impact.
	n, err := t.ResponseWriter.Write(p)
	if n > 0 {
		t.observeChunk(p[:n])
	}
	return n, err
}

func (t *moziaResponseTee) WriteString(s string) (int, error) {
	n, err := t.ResponseWriter.WriteString(s)
	if n > 0 {
		t.observeChunk([]byte(s[:n]))
	}
	return n, err
}

func (t *moziaResponseTee) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (t *moziaResponseTee) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := t.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, fmt.Errorf("response writer does not support hijacking")
}

func (t *moziaResponseTee) observeChunk(chunk []byte) {
	t.detectMode()
	if !t.isSSE {
		rem := t.maxBodyBytes - t.jsonBuf.Len()
		if rem > 0 {
			if len(chunk) > rem {
				chunk = chunk[:rem]
			}
			_, _ = t.jsonBuf.Write(chunk)
		}
		return
	}
	for _, b := range chunk {
		if b == '\n' {
			if !t.sseOver {
				t.parseSSELine(t.sseLine.Bytes())
			}
			t.sseLine.Reset()
			t.sseOver = false
			continue
		}
		if t.sseLine.Len() < 1<<20 {
			_ = t.sseLine.WriteByte(b)
		} else {
			t.sseOver = true
		}
	}
}

func (t *moziaResponseTee) Finalize() {
	t.detectMode()
	if t.isSSE {
		if !t.sseOver && t.sseLine.Len() > 0 {
			t.parseSSELine(t.sseLine.Bytes())
			t.sseLine.Reset()
		}
		if t.captureReply && len(t.responsesCompleted) > 0 {
			b, err := json.Marshal(map[string]any{"output": t.responsesCompleted})
			if err == nil && len(b) <= t.maxBodyBytes {
				t.responsesCompletedBody = b
			}
		}
		return
	}
	if t.jsonBuf.Len() > 0 {
		t.parsePayloadJSON(t.jsonBuf.Bytes(), false)
	}
}

func (t *moziaResponseTee) parseSSELine(line []byte) {
	trimmed := bytes.TrimSpace(line)
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(trimmed[5:])
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return
	}
	t.parsePayloadJSON(data, true)
}

func (t *moziaResponseTee) appendBounded(acc *streamBlockAcc, s string) {
	if s == "" || acc == nil {
		return
	}
	rem := t.maxBodyBytes - t.streamBudgetUsed
	if rem <= 0 {
		acc.cutChars += len([]rune(s))
		return
	}
	if len(s) > rem {
		acc.cutChars += len([]rune(s[rem:]))
		s = s[:rem]
	}
	_, _ = acc.buf.WriteString(s)
	t.streamBudgetUsed += len(s)
}

func (t *moziaResponseTee) newAcc(role, kind, name, callID string) *streamBlockAcc {
	t.nextOrder++
	return &streamBlockAcc{
		order:  t.nextOrder,
		role:   role,
		kind:   kind,
		name:   truncateString(name, 128),
		callID: truncateString(callID, 128),
	}
}

func (t *moziaResponseTee) markFirstText() {
	if t.firstTextMS == nil {
		ms := max(int64(0), time.Since(t.started).Milliseconds())
		t.firstTextMS = &ms
	}
}

func (t *moziaResponseTee) appendReplyText(s string) {
	if s == "" {
		return
	}
	t.markFirstText()
	if !t.captureReply || t.replyText.Len() >= t.maxBodyBytes {
		return
	}
	rem := t.maxBodyBytes - t.replyText.Len()
	if len(s) > rem {
		s = s[:rem]
	}
	_, _ = t.replyText.WriteString(s)
}

func (t *moziaResponseTee) parsePayloadJSON(raw []byte, isStream bool) {
	var event map[string]any
	if err := json.Unmarshal(raw, &event); err != nil {
		return
	}
	if errVal, hasErr := event["error"]; hasErr && errVal != nil {
		t.errorType = "model_error"
		if isStream && t.captureReply && len(t.streamErrors) < 4 {
			if b, err := json.Marshal(errVal); err == nil {
				t.streamErrors = append(t.streamErrors, truncateString(string(b), 2048))
			}
		}
	}
	// Capture response ID (OpenAI Responses / Chat / Anthropic)
	if t.responseID == "" {
		if respObj, ok := event["response"].(map[string]any); ok {
			if id, ok := respObj["id"].(string); ok && strings.TrimSpace(id) != "" {
				t.responseID = strings.TrimSpace(id)
			}
		} else if id, ok := event["id"].(string); ok && strings.TrimSpace(id) != "" {
			t.responseID = strings.TrimSpace(id)
		}
	}
	// Capture response model as fallback if request-body parsing could not resolve model.
	if t.responseModel == "" {
		var candidate string
		if respObj, ok := event["response"].(map[string]any); ok {
			if m, ok := respObj["model"].(string); ok {
				candidate = strings.TrimSpace(m)
			}
		}
		if candidate == "" {
			if msgObj, ok := event["message"].(map[string]any); ok {
				if m, ok := msgObj["model"].(string); ok {
					candidate = strings.TrimSpace(m)
				}
			}
		}
		if candidate == "" {
			if m, ok := event["model"].(string); ok {
				candidate = strings.TrimSpace(m)
			}
		}
		if candidate == "" {
			if m, ok := event["modelVersion"].(string); ok {
				candidate = strings.TrimSpace(m)
			}
		}
		if candidate != "" {
			t.responseModel = truncateString(candidate, 128)
		}
	}

	if typ, ok := event["type"].(string); ok {
		if typ == "error" || typ == "response.failed" || typ == "response.incomplete" {
			t.errorType = "model_error"
		}
	}

	if isStream {
		t.observeStreamEvent(event, raw)
	}
	t.extractUsage(event)
}

func (t *moziaResponseTee) observeStreamEvent(event map[string]any, raw []byte) {
	typ, _ := event["type"].(string)

	// 1. OpenAI Responses SSE
	switch typ {
	case "response.output_text.delta":
		if d, ok := event["delta"].(string); ok && d != "" {
			t.appendReplyText(d)
			if t.captureReply {
				if t.responsesText == nil {
					t.responsesText = t.newAcc("assistant", "text", "", "")
				}
				t.appendBounded(t.responsesText, d)
			}
		}
		return
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if d, ok := event["delta"].(string); ok && d != "" && t.captureReply {
			if t.responsesThinking == nil {
				t.responsesThinking = t.newAcc("assistant", "thinking", "", "")
			}
			t.appendBounded(t.responsesThinking, d)
		}
		return
	case "response.output_item.added":
		if t.captureReply {
			if item, ok := event["item"].(map[string]any); ok {
				itemType, _ := item["type"].(string)
				if itemType == "function_call" || itemType == "custom_tool_call" {
					itemID, _ := item["id"].(string)
					callID, _ := item["call_id"].(string)
					name, _ := item["name"].(string)
					key := itemID
					if key == "" {
						key = callID
					}
					if key != "" {
						if t.responsesCalls == nil {
							t.responsesCalls = map[string]*streamBlockAcc{}
						}
						t.responsesCalls[key] = t.newAcc("assistant", "tool_use", name, callID)
					}
				}
			}
		}
		return
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if d, ok := event["delta"].(string); ok && d != "" && t.captureReply {
			itemID, _ := event["item_id"].(string)
			if itemID == "" {
				itemID = "_default"
			}
			if t.responsesCalls == nil {
				t.responsesCalls = map[string]*streamBlockAcc{}
			}
			acc := t.responsesCalls[itemID]
			if acc == nil {
				acc = t.newAcc("assistant", "tool_use", "", itemID)
				t.responsesCalls[itemID] = acc
			}
			t.appendBounded(acc, d)
		}
		return
	case "response.output_item.done":
		if t.captureReply {
			var wrap struct {
				Item json.RawMessage `json:"item"`
			}
			if json.Unmarshal(raw, &wrap) == nil && len(wrap.Item) > 0 {
				t.responsesCompleted = append(t.responsesCompleted, wrap.Item)
			}
		}
		return
	case "response.completed":
		if t.captureReply {
			var wrap struct {
				Response struct {
					Output []json.RawMessage `json:"output"`
				} `json:"response"`
			}
			if json.Unmarshal(raw, &wrap) == nil && len(wrap.Response.Output) > 0 {
				t.responsesCompleted = wrap.Response.Output
			}
		}
		return
	}

	// 2. Anthropic Messages SSE
	switch typ {
	case "content_block_start":
		if t.captureReply {
			idx, _ := asInt64(event["index"])
			if blk, ok := event["content_block"].(map[string]any); ok {
				bType, _ := blk["type"].(string)
				if t.anthropicBlocks == nil {
					t.anthropicBlocks = map[int]*streamBlockAcc{}
				}
				switch bType {
				case "text":
					acc := t.newAcc("assistant", "text", "", "")
					if txt, ok := blk["text"].(string); ok && txt != "" {
						t.appendReplyText(txt)
						t.appendBounded(acc, txt)
					}
					t.anthropicBlocks[int(idx)] = acc
				case "thinking":
					acc := t.newAcc("assistant", "thinking", "", "")
					if th, ok := blk["thinking"].(string); ok && th != "" {
						t.appendBounded(acc, th)
					}
					t.anthropicBlocks[int(idx)] = acc
				case "redacted_thinking":
					acc := t.newAcc("assistant", "thinking", "redacted", "")
					t.appendBounded(acc, "[redacted_thinking]")
					t.anthropicBlocks[int(idx)] = acc
				case "tool_use", "server_tool_use":
					name, _ := blk["name"].(string)
					id, _ := blk["id"].(string)
					t.anthropicBlocks[int(idx)] = t.newAcc("assistant", "tool_use", name, id)
				}
			}
		}
		return
	case "content_block_delta":
		idx, _ := asInt64(event["index"])
		if delta, ok := event["delta"].(map[string]any); ok {
			dType, _ := delta["type"].(string)
			switch dType {
			case "text_delta":
				if txt, ok := delta["text"].(string); ok && txt != "" {
					t.appendReplyText(txt)
					if t.captureReply {
						if t.anthropicBlocks == nil {
							t.anthropicBlocks = map[int]*streamBlockAcc{}
						}
						acc := t.anthropicBlocks[int(idx)]
						if acc == nil {
							acc = t.newAcc("assistant", "text", "", "")
							t.anthropicBlocks[int(idx)] = acc
						}
						t.appendBounded(acc, txt)
					}
				}
			case "thinking_delta":
				if th, ok := delta["thinking"].(string); ok && th != "" && t.captureReply {
					if t.anthropicBlocks == nil {
						t.anthropicBlocks = map[int]*streamBlockAcc{}
					}
					acc := t.anthropicBlocks[int(idx)]
					if acc == nil {
						acc = t.newAcc("assistant", "thinking", "", "")
						t.anthropicBlocks[int(idx)] = acc
					}
					t.appendBounded(acc, th)
				}
			case "input_json_delta":
				if pj, ok := delta["partial_json"].(string); ok && pj != "" && t.captureReply {
					if t.anthropicBlocks == nil {
						t.anthropicBlocks = map[int]*streamBlockAcc{}
					}
					acc := t.anthropicBlocks[int(idx)]
					if acc == nil {
						acc = t.newAcc("assistant", "tool_use", "", "")
						t.anthropicBlocks[int(idx)] = acc
					}
					t.appendBounded(acc, pj)
				}
			default:
				if txt, ok := delta["text"].(string); ok && txt != "" {
					t.appendReplyText(txt)
				}
			}
		}
		return
	}

	// 3. OpenAI Chat Completions SSE
	if choices, ok := event["choices"].([]any); ok && len(choices) > 0 {
		if c0, ok := choices[0].(map[string]any); ok {
			if delta, ok := c0["delta"].(map[string]any); ok {
				if content, ok := delta["content"].(string); ok && content != "" {
					t.appendReplyText(content)
					if t.captureReply {
						if t.chatText == nil {
							t.chatText = t.newAcc("assistant", "text", "", "")
						}
						t.appendBounded(t.chatText, content)
					}
				}
				if t.captureReply {
					for _, rk := range []string{"reasoning_content", "reasoning"} {
						if rtxt, ok := delta[rk].(string); ok && rtxt != "" {
							if t.chatThinking == nil {
								t.chatThinking = t.newAcc("assistant", "thinking", "", "")
							}
							t.appendBounded(t.chatThinking, rtxt)
						}
					}
					if tcs, ok := delta["tool_calls"].([]any); ok {
						if t.chatToolCalls == nil {
							t.chatToolCalls = map[int]*streamBlockAcc{}
						}
						for pos, rawTC := range tcs {
							tc, ok := rawTC.(map[string]any)
							if !ok {
								continue
							}
							idx := pos
							if idxVal, ok := asInt64(tc["index"]); ok {
								idx = int(idxVal)
							}
							acc := t.chatToolCalls[idx]
							if acc == nil {
								acc = t.newAcc("assistant", "tool_use", "", "")
								t.chatToolCalls[idx] = acc
							}
							if id, ok := tc["id"].(string); ok && id != "" {
								acc.callID = truncateString(id, 128)
							}
							if fn, ok := tc["function"].(map[string]any); ok {
								if name, ok := fn["name"].(string); ok && name != "" {
									acc.name = truncateString(name, 128)
								}
								if args, ok := fn["arguments"].(string); ok && args != "" {
									t.appendBounded(acc, args)
								}
							}
						}
					}
				}
			}
		}
		return
	}

	// 4. Gemini SSE (iterate ALL parts; never return on first text)
	if cands, ok := event["candidates"].([]any); ok && len(cands) > 0 {
		if c0, ok := cands[0].(map[string]any); ok {
			if content, ok := c0["content"].(map[string]any); ok {
				if parts, ok := content["parts"].([]any); ok {
					for _, p := range parts {
						pm, ok := p.(map[string]any)
						if !ok {
							continue
						}
						thought, _ := pm["thought"].(bool)
						if txt, ok := pm["text"].(string); ok && txt != "" {
							if thought {
								if t.captureReply {
									if t.geminiThinking == nil {
										t.geminiThinking = t.newAcc("assistant", "thinking", "", "")
									}
									t.appendBounded(t.geminiThinking, txt)
								}
							} else {
								t.appendReplyText(txt)
								if t.captureReply {
									if t.geminiText == nil {
										t.geminiText = t.newAcc("assistant", "text", "", "")
									}
									t.appendBounded(t.geminiText, txt)
								}
							}
						}
						if t.captureReply {
							if fc, ok := pm["functionCall"].(map[string]any); ok {
								name, _ := fc["name"].(string)
								callID, _ := fc["id"].(string)
								argsJSON, _ := json.Marshal(fc["args"])
								if t.streamBudgetUsed < t.maxBodyBytes {
									txt := truncateString(string(argsJSON), t.maxBodyBytes-t.streamBudgetUsed)
									t.streamBudgetUsed += len(txt)
									t.geminiExtraParts = append(t.geminiExtraParts, MoziaCapturedPart{
										Role:   "assistant",
										Kind:   "tool_use",
										Name:   truncateString(name, 128),
										CallID: truncateString(callID, 128),
										Text:   txt,
									})
								}
							}
							if fr, ok := pm["functionResponse"].(map[string]any); ok {
								name, _ := fr["name"].(string)
								callID, _ := fr["id"].(string)
								resJSON, _ := json.Marshal(fr["response"])
								if t.streamBudgetUsed < t.maxBodyBytes {
									txt := truncateString(string(resJSON), t.maxBodyBytes-t.streamBudgetUsed)
									t.streamBudgetUsed += len(txt)
									t.geminiExtraParts = append(t.geminiExtraParts, MoziaCapturedPart{
										Role:   "tool",
										Kind:   "tool_result",
										Name:   truncateString(name, 128),
										CallID: truncateString(callID, 128),
										Text:   txt,
									})
								}
							}
						}
					}
				}
			}
		}
		return
	}

	// Fallback for generic delta.text SSE payloads
	if delta, ok := event["delta"].(map[string]any); ok {
		if txt, ok := delta["text"].(string); ok && txt != "" {
			t.appendReplyText(txt)
		}
	}
}

func (t *moziaResponseTee) buildStreamParts() []MoziaCapturedPart {
	var accs []*streamBlockAcc
	collect := func(a *streamBlockAcc) {
		if a != nil && (a.buf.Len() > 0 || a.name != "") {
			accs = append(accs, a)
		}
	}
	for _, a := range t.anthropicBlocks {
		collect(a)
	}
	collect(t.chatThinking)
	collect(t.chatText)
	for _, a := range t.chatToolCalls {
		collect(a)
	}
	collect(t.responsesThinking)
	collect(t.responsesText)
	for _, a := range t.responsesCalls {
		collect(a)
	}
	collect(t.geminiThinking)
	collect(t.geminiText)

	sort.Slice(accs, func(i, j int) bool { return accs[i].order < accs[j].order })
	out := make([]MoziaCapturedPart, 0, len(accs)+len(t.geminiExtraParts)+len(t.streamErrors))
	for _, a := range accs {
		out = append(out, MoziaCapturedPart{
			Role:     a.role,
			Kind:     a.kind,
			Name:     a.name,
			CallID:   a.callID,
			Text:     a.buf.String(),
			CutChars: a.cutChars,
		})
	}
	out = append(out, t.geminiExtraParts...)
	for _, e := range t.streamErrors {
		out = append(out, MoziaCapturedPart{
			Role:    "assistant",
			Kind:    "error",
			Text:    e,
			IsError: true,
		})
	}
	return out
}

func (t *moziaResponseTee) extractUsage(event map[string]any) {
	var usage map[string]any
	if respObj, ok := event["response"].(map[string]any); ok {
		if u, ok := respObj["usage"].(map[string]any); ok {
			usage = u
		}
	}
	if usage == nil {
		if msgObj, ok := event["message"].(map[string]any); ok {
			if u, ok := msgObj["usage"].(map[string]any); ok {
				usage = u
			}
		}
	}
	if usage == nil {
		if u, ok := event["usage"].(map[string]any); ok {
			usage = u
		}
	}
	if usage == nil {
		if u, ok := event["usageMetadata"].(map[string]any); ok {
			usage = u
		}
	}
	if usage == nil {
		return
	}

	if in, ok := firstInt64(usage, "input_tokens", "prompt_tokens", "promptTokenCount"); ok {
		cacheRead, _ := asInt64(usage["cache_read_input_tokens"])
		cacheCreate, _ := asInt64(usage["cache_creation_input_tokens"])
		total := in + cacheRead + cacheCreate
		t.inputTokens = &total
	}
	if out, ok := firstInt64(usage, "output_tokens", "completion_tokens", "candidatesTokenCount"); ok {
		thoughts, _ := asInt64(usage["thoughtsTokenCount"])
		total := out + thoughts
		t.outputTokens = &total
	}
	if cached, ok := nestedInt64(usage, "input_tokens_details", "cached_tokens"); ok {
		t.cachedTokens = &cached
	} else if cached, ok := nestedInt64(usage, "prompt_tokens_details", "cached_tokens"); ok {
		t.cachedTokens = &cached
	} else if cached, ok := firstInt64(usage, "cache_read_input_tokens", "cachedContentTokenCount"); ok {
		t.cachedTokens = &cached
	}
	if reasoning, ok := nestedInt64(usage, "output_tokens_details", "reasoning_tokens"); ok {
		t.reasoningTokens = &reasoning
	} else if reasoning, ok := nestedInt64(usage, "completion_tokens_details", "reasoning_tokens"); ok {
		t.reasoningTokens = &reasoning
	} else if reasoning, ok := firstInt64(usage, "thoughtsTokenCount"); ok {
		t.reasoningTokens = &reasoning
	}
}

func firstInt64(m map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		if v, ok := asInt64(m[k]); ok {
			return v, true
		}
	}
	return 0, false
}

func nestedInt64(m map[string]any, parent, child string) (int64, bool) {
	if sub, ok := m[parent].(map[string]any); ok {
		return asInt64(sub[child])
	}
	return 0, false
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		if n >= 0 && n <= 2147483647 {
			return int64(n), true
		}
	case int64:
		if n >= 0 && n <= 2147483647 {
			return n, true
		}
	case int:
		if n >= 0 {
			return int64(n), true
		}
	}
	return 0, false
}

func randomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
