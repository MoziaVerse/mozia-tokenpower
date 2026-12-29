package newapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"golang.org/x/time/rate"
)

type patCtxKey struct{}
type progressCtxKey struct{}

type ProgressFunc func(done, total float64, message string)

func WithPAT(ctx context.Context, pat string) context.Context {
	return context.WithValue(ctx, patCtxKey{}, strings.TrimSpace(pat))
}

func PATFromContext(ctx context.Context) string {
	v, _ := ctx.Value(patCtxKey{}).(string)
	return v
}

func CallerRefFromContext(ctx context.Context) string {
	return obs.TokenFingerprint(PATFromContext(ctx))
}

func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressCtxKey{}, fn)
}

func ReportProgress(ctx context.Context, done, total float64, message string) {
	if fn, ok := ctx.Value(progressCtxKey{}).(ProgressFunc); ok && fn != nil {
		fn(done, total, message)
	}
}

type Request struct {
	Route   Route
	Params  map[string]string
	Query   url.Values
	Body    any
	Timeout time.Duration
}

type Envelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Code    string          `json:"code,omitempty"`
	Data    json.RawMessage `json:"data"`
}

type ErrorKind string

const (
	ErrKindAuth            ErrorKind = "auth"
	ErrKindTokenExpired    ErrorKind = "token_expired"
	ErrKindScopeDenied     ErrorKind = "scope_denied"
	ErrKindRouteUndeclared ErrorKind = "route_undeclared"
	ErrKindSessionRequired ErrorKind = "session_required"
	ErrKindNotFound        ErrorKind = "not_found"
	ErrKindConflict        ErrorKind = "conflict"
	ErrKindRateLimited     ErrorKind = "rate_limited"
	ErrKindBadRequest      ErrorKind = "bad_request"
	ErrKindBusiness        ErrorKind = "business"
	ErrKindServer          ErrorKind = "server"
	ErrKindNetwork         ErrorKind = "network"
)

type APIError struct {
	Kind          ErrorKind
	HTTPStatus    int
	Code          string
	Message       string
	RequiredScope string
	Route         Route
}

func (e *APIError) Error() string {
	switch e.Kind {
	case ErrKindTokenExpired:
		return "TokenPower access token has expired (ACCESS_TOKEN_EXPIRED). Generate a new PAT in Personal Settings -> Access Tokens."
	case ErrKindScopeDenied:
		scope := e.RequiredScope
		if scope == "" {
			scope = e.Route.Scope
		}
		return fmt.Sprintf("PAT lacks required permission %q for %s %s. Grant this scope in TokenPower console or use a PAT with sufficient scopes.", scope, e.Route.Method, e.Route.Path)
	case ErrKindRouteUndeclared:
		return fmt.Sprintf("TokenPower rejected %s %s with ACCESS_TOKEN_ROUTE_UNDECLARED (version mismatch or missing route declaration on server).", e.Route.Method, e.Route.Path)
	case ErrKindSessionRequired:
		return fmt.Sprintf("Endpoint %s %s requires a browser login session and cannot be invoked via PAT.", e.Route.Method, e.Route.Path)
	case ErrKindRateLimited:
		return fmt.Sprintf("TokenPower rate limit reached on %s %s (HTTP 429). Retry shortly or reduce batch frequency.", e.Route.Method, e.Route.Path)
	case ErrKindConflict:
		return fmt.Sprintf("Version conflict (HTTP 409) on %s %s: %s. Reload current state and retry.", e.Route.Method, e.Route.Path, e.Message)
	case ErrKindNotFound:
		return fmt.Sprintf("Endpoint or resource not found (HTTP 404) on %s %s (check ID or TokenPower version compatibility).", e.Route.Method, e.Route.Path)
	default:
		if e.Message != "" {
			return fmt.Sprintf("TokenPower API error (%s, HTTP %d) on %s %s: %s", e.Kind, e.HTTPStatus, e.Route.Method, e.Route.Path, e.Message)
		}
		return fmt.Sprintf("TokenPower API error (%s, HTTP %d) on %s %s", e.Kind, e.HTTPStatus, e.Route.Method, e.Route.Path)
	}
}

type Client interface {
	Do(ctx context.Context, req Request, out any) (*Envelope, error)
}

type HTTPClient struct {
	baseURL        string
	httpClient     *http.Client
	defaultTimeout time.Duration
	limiter        *rate.Limiter
	metrics        *obs.Metrics
}

func NewHTTPClient(baseURL string, rps float64, burst int, defaultTimeout time.Duration, metrics *obs.Metrics) *HTTPClient {
	if defaultTimeout <= 0 {
		defaultTimeout = 30 * time.Second
	}
	return &HTTPClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				// Refuse redirects that could strip Authorization or drop POST/PUT bodies.
				return http.ErrUseLastResponse
			},
		},
		defaultTimeout: defaultTimeout,
		limiter:        rate.NewLimiter(rate.Limit(rps), burst),
		metrics:        metrics,
	}
}

var validPathParamRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func buildPath(pattern string, params map[string]string) (string, error) {
	if !strings.Contains(pattern, ":") {
		return pattern, nil
	}
	parts := strings.Split(pattern, "/")
	for i, part := range parts {
		name, isParam := strings.CutPrefix(part, ":")
		if !isParam {
			continue
		}
		val := strings.TrimSpace(params[name])
		if val == "" || !validPathParamRe.MatchString(val) || val == "." || val == ".." {
			return "", fmt.Errorf("invalid path parameter %q: %q", name, val)
		}
		parts[i] = url.PathEscape(val)
	}
	return strings.Join(parts, "/"), nil
}

func (c *HTTPClient) Do(ctx context.Context, req Request, out any) (*Envelope, error) {
	pat := PATFromContext(ctx)
	if req.Route.Scope != "" && pat == "" {
		return nil, &APIError{
			Kind:       ErrKindAuth,
			HTTPStatus: http.StatusUnauthorized,
			Message:    "missing PAT credential in request context",
			Route:      req.Route,
		}
	}

	resolvedPath, err := buildPath(req.Route.Path, req.Params)
	if err != nil {
		return nil, err
	}

	targetURL := c.baseURL + resolvedPath
	if len(req.Query) > 0 {
		targetURL += "?" + req.Query.Encode()
	}

	var bodyBytes []byte
	if req.Body != nil {
		bodyBytes, err = json.Marshal(req.Body)
		if err != nil {
			return nil, fmt.Errorf("marshal request body: %w", err)
		}
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = c.defaultTimeout
	}

	maxAttempts := 1
	if req.Route.Method == http.MethodGet {
		maxAttempts = 2
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limiter wait canceled: %w", err)
		}
		env, apiErr, retryAfter := c.doOnce(ctx, req.Route, targetURL, pat, bodyBytes, timeout, out)
		if apiErr == nil {
			return env, nil
		}
		lastErr = apiErr
		var ae *APIError
		if !errors.As(apiErr, &ae) {
			return nil, apiErr
		}
		if attempt >= maxAttempts {
			return nil, apiErr
		}
		if ae.Kind == ErrKindRateLimited {
			wait := retryAfter
			if wait <= 0 || wait > 5*time.Second {
				wait = time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		if ae.Kind == ErrKindServer && req.Route.Method == http.MethodGet {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		return nil, apiErr
	}
	return nil, lastErr
}

func (c *HTTPClient) doOnce(
	ctx context.Context,
	route Route,
	targetURL string,
	pat string,
	bodyBytes []byte,
	timeout time.Duration,
	out any,
) (*Envelope, error, time.Duration) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, route.Method, targetURL, bodyReader)
	if err != nil {
		return nil, err, 0
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "tokenpower-mcp/1.0")
	if len(bodyBytes) > 0 {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if pat != "" {
		httpReq.Header.Set("Authorization", "Bearer "+pat)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		c.recordError(ErrKindNetwork)
		return nil, &APIError{Kind: ErrKindNetwork, Message: err.Error(), Route: route}, 0
	}
	defer resp.Body.Close()

	// Cap upstream response reading to 8 MiB to protect memory.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		c.recordError(ErrKindNetwork)
		return nil, &APIError{Kind: ErrKindNetwork, HTTPStatus: resp.StatusCode, Message: err.Error(), Route: route}, 0
	}

	c.recordRequest(route, resp.StatusCode)

	var retryAfter time.Duration
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if secs, parseErr := strconv.Atoi(ra); parseErr == nil && secs > 0 {
			retryAfter = time.Duration(secs) * time.Second
		}
	}

	var env Envelope
	hasEnvelope := json.Unmarshal(raw, &env) == nil && (len(env.Data) > 0 || env.Message != "" || env.Code != "" || strings.Contains(string(raw), `"success"`))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		apiErr := &APIError{
			Kind:       ErrKindServer,
			HTTPStatus: resp.StatusCode,
			Message:    fmt.Sprintf("unexpected redirect to %q (check NEWAPI_BASE_URL; connect directly to TokenPower internal port)", resp.Header.Get("Location")),
			Route:      route,
		}
		c.recordError(apiErr.Kind)
		return nil, apiErr, 0
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := classifyError(route, resp.StatusCode, env, string(raw))
		c.recordError(apiErr.Kind)
		return nil, apiErr, retryAfter
	}

	if hasEnvelope && !env.Success {
		apiErr := classifyError(route, resp.StatusCode, env, string(raw))
		c.recordError(apiErr.Kind)
		return nil, apiErr, 0
	}

	if out != nil {
		payload := env.Data
		if !hasEnvelope {
			payload = raw
		}
		if len(payload) > 0 && string(payload) != "null" {
			if err := json.Unmarshal(payload, out); err != nil {
				return nil, fmt.Errorf("decode response for %s %s: %w", route.Method, route.Path, err), 0
			}
		}
	}
	return &env, nil, 0
}

func classifyError(route Route, status int, env Envelope, raw string) *APIError {
	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = strings.TrimSpace(raw)
		if len(msg) > 256 {
			msg = msg[:256]
		}
	}
	ae := &APIError{
		HTTPStatus: status,
		Code:       env.Code,
		Message:    msg,
		Route:      route,
	}
	switch {
	case env.Code == "ACCESS_TOKEN_EXPIRED":
		ae.Kind = ErrKindTokenExpired
	case env.Code == "ACCESS_TOKEN_ROUTE_UNDECLARED":
		ae.Kind = ErrKindRouteUndeclared
	case env.Code == "ACCESS_TOKEN_SCOPE_DENIED":
		ae.Kind = ErrKindScopeDenied
		ae.RequiredScope = route.Scope
	case env.Code == "AUTH_SESSION_REQUIRED":
		ae.Kind = ErrKindSessionRequired
	case status == http.StatusUnauthorized:
		ae.Kind = ErrKindAuth
	case status == http.StatusForbidden:
		ae.Kind = ErrKindScopeDenied
		ae.RequiredScope = route.Scope
	case status == http.StatusNotFound:
		ae.Kind = ErrKindNotFound
	case status == http.StatusConflict:
		ae.Kind = ErrKindConflict
	case status == http.StatusTooManyRequests:
		ae.Kind = ErrKindRateLimited
	case status >= 400 && status < 500:
		ae.Kind = ErrKindBadRequest
	case status >= 500:
		ae.Kind = ErrKindServer
	default:
		ae.Kind = ErrKindBusiness
	}
	return ae
}

func (c *HTTPClient) recordRequest(route Route, status int) {
	if c.metrics == nil {
		return
	}
	class := fmt.Sprintf("%dxx", status/100)
	c.metrics.UpstreamRequests.WithLabelValues(route.Method, route.Path, class).Inc()
}

func (c *HTTPClient) recordError(kind ErrorKind) {
	if c.metrics == nil {
		return
	}
	c.metrics.UpstreamErrors.WithLabelValues(string(kind)).Inc()
}
