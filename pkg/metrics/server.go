package metrics

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var metricsServerState struct {
	sync.Mutex
	server *http.Server
}

// Start starts the internal metrics listener when TOKENPOWER_METRICS_BIND is set.
// A missing bind address keeps local development unchanged. A configured listener
// requires a bearer token so an accidental public bind cannot expose metrics.
func Start() error {
	Init()
	bind := strings.TrimSpace(os.Getenv("TOKENPOWER_METRICS_BIND"))
	if bind == "" {
		return nil
	}
	token := strings.TrimSpace(os.Getenv("TOKENPOWER_METRICS_TOKEN"))
	if token == "" {
		return errors.New("TOKENPOWER_METRICS_TOKEN is required when TOKENPOWER_METRICS_BIND is set")
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", bearerTokenHandler(token, promhttp.Handler()))
	mux.HandleFunc("/readyz", readinessHandler)
	server := &http.Server{
		Addr:              bind,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	metricsServerState.Lock()
	if metricsServerState.server != nil {
		metricsServerState.Unlock()
		return errors.New("TokenPower metrics server is already running")
	}
	metricsServerState.server = server
	metricsServerState.Unlock()

	SetReady(false)
	go func() {
		err := server.ListenAndServe()
		if !errors.Is(err, http.ErrServerClosed) {
			metricsServerState.Lock()
			if metricsServerState.server == server {
				metricsServerState.server = nil
			}
			metricsServerState.Unlock()
		}
	}()
	return nil
}

func Shutdown(ctx context.Context) error {
	SetReady(false)
	metricsServerState.Lock()
	server := metricsServerState.server
	metricsServerState.server = nil
	metricsServerState.Unlock()
	if server == nil {
		return nil
	}
	return server.Shutdown(ctx)
}

func bearerTokenHandler(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := strings.TrimSpace(r.Header.Get("Authorization"))
		prefix := "Bearer "
		if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
			unauthorized(w)
			return
		}
		provided := strings.TrimSpace(value[len(prefix):])
		if subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func readinessHandler(w http.ResponseWriter, _ *http.Request) {
	if !readyState.Load() {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
