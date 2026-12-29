package newapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPClientErrorClassificationAndSafety(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/api/channel/":
			if r.Method == http.MethodPost {
				// HTTP 200 with success=false must fail.
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"success":false,"message":"invalid channel payload"}`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"code":"ACCESS_TOKEN_SCOPE_DENIED","message":"lacks channel:read"}`))
		case "/api/system/mozia-telemetry/status":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"code":"ACCESS_TOKEN_ROUTE_UNDECLARED","message":"undeclared"}`))
		case "/api/user/self":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"code":"ACCESS_TOKEN_EXPIRED","message":"expired"}`))
		case "/api/option/model_pricing":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"success":false,"message":"version conflict"}`))
		case "/api/status":
			if hits.Load() == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"version":"v1.0"}}`))
		case "/api/group/":
			http.Redirect(w, r, "http://evil.example/api/group/", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewHTTPClient(srv.URL, 100, 100, 5*time.Second, obs.NewMetrics())
	authedCtx := WithPAT(context.Background(), "nap_test_secret_token")

	t.Run("missing PAT fails closed without network call", func(t *testing.T) {
		before := hits.Load()
		_, err := client.Do(context.Background(), Request{Route: RouteChannelList}, nil)
		require.Error(t, err)
		var ae *APIError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, ErrKindAuth, ae.Kind)
		assert.Equal(t, before, hits.Load())
	})

	t.Run("path traversal rejected before network call", func(t *testing.T) {
		before := hits.Load()
		for _, bad := range []string{"", "../admin", "1/2", "..", "1?x=1"} {
			_, err := client.Do(authedCtx, Request{Route: RouteChannelGet, Params: map[string]string{"id": bad}}, nil)
			require.Error(t, err, "expected error for %q", bad)
		}
		assert.Equal(t, before, hits.Load())
	})

	t.Run("HTTP 200 success=false becomes APIError and never retries POST", func(t *testing.T) {
		before := hits.Load()
		_, err := client.Do(authedCtx, Request{Route: RouteChannelCreate, Body: map[string]any{"mode": "single"}}, nil)
		require.Error(t, err)
		var ae *APIError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, ErrKindBusiness, ae.Kind)
		assert.Contains(t, ae.Error(), "invalid channel payload")
		assert.Equal(t, before+1, hits.Load())
	})

	t.Run("classifies scope denied, undeclared route, expired token, conflict, and redirect", func(t *testing.T) {
		_, err := client.Do(authedCtx, Request{Route: RouteChannelList}, nil)
		var ae *APIError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, ErrKindScopeDenied, ae.Kind)
		assert.Contains(t, ae.Error(), "channel:read")

		_, err = client.Do(authedCtx, Request{Route: RouteTelemetryStatus}, nil)
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, ErrKindRouteUndeclared, ae.Kind)

		_, err = client.Do(authedCtx, Request{Route: RouteUserSelf}, nil)
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, ErrKindTokenExpired, ae.Kind)

		_, err = client.Do(authedCtx, Request{Route: RouteModelPricingPatch, Body: map[string]any{}}, nil)
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, ErrKindConflict, ae.Kind)

		_, err = client.Do(authedCtx, Request{Route: RouteGroupList}, nil)
		require.ErrorAs(t, err, &ae)
		assert.Contains(t, ae.Error(), "redirect")
	})

	t.Run("safe GET retries once on 5xx", func(t *testing.T) {
		hits.Store(0)
		var out struct {
			Version string `json:"version"`
		}
		_, err := client.Do(context.Background(), Request{Route: RouteStatus}, &out)
		require.NoError(t, err)
		assert.Equal(t, "v1.0", out.Version)
		assert.Equal(t, int32(2), hits.Load())
	})
}
