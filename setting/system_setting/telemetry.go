package system_setting

import (
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/setting/config"
)

// MoziaTelemetrySetting controls the TokenPower gateway telemetry capture,
// whitelist policy cache, bounded memory/disk buffering, and async batch delivery to Mozia ERP.
type MoziaTelemetrySetting struct {
	Enabled              bool   `json:"enabled"`
	IngestURL            string `json:"ingest_url"`
	PolicyURL            string `json:"policy_url"`
	TelemetrySecret      string `json:"telemetry_secret"`
	PolicyRefreshSeconds int    `json:"policy_refresh_seconds"`
	HTTPTimeoutMS        int    `json:"http_timeout_ms"`
	QueueSize            int    `json:"queue_size"`
	MaxQueueBytes        int    `json:"max_queue_bytes"`
	MaxBodyBytes         int    `json:"max_body_bytes"`
	BatchSize            int    `json:"batch_size"`
	MaxBatchBytes        int    `json:"max_batch_bytes"`
	FlushIntervalMS      int    `json:"flush_interval_ms"`
	SpoolEnabled         bool   `json:"spool_enabled"`
	SpoolDir             string `json:"spool_dir"`
	SpoolMaxBytes        int    `json:"spool_max_bytes"`
	AlertWebhookURL      string `json:"alert_webhook_url"`
}

var (
	moziaTelemetryMu      sync.RWMutex
	defaultMoziaTelemetry = MoziaTelemetrySetting{
		Enabled:              false,
		IngestURL:            "",
		PolicyURL:            "",
		TelemetrySecret:      "",
		PolicyRefreshSeconds: 60,
		HTTPTimeoutMS:        30000,
		QueueSize:            256,
		MaxQueueBytes:        32 * 1024 * 1024, // 32 MiB hard memory ceiling
		MaxBodyBytes:         196608,           // 192 KiB per payload
		BatchSize:            5,
		MaxBatchBytes:        512 * 1024, // 512 KiB uncompressed (~100-180 KiB gzipped; resilient on cross-border links)
		FlushIntervalMS:      2000,
		SpoolEnabled:         true,
		SpoolDir:             "telemetry_spool", // /data/telemetry_spool inside container WORKDIR /data
		SpoolMaxBytes:        80 * 1024 * 1024,  // 80 MiB FIFO disk spool cap
		AlertWebhookURL:      "",
	}
)

func init() {
	applyMoziaTelemetryEnv(&defaultMoziaTelemetry)
	config.GlobalConfig.Register("mozia_telemetry", &defaultMoziaTelemetry)
}

func applyMoziaTelemetryEnv(s *MoziaTelemetrySetting) {
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_ENABLED")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			s.Enabled = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_INGEST_URL")); v != "" {
		s.IngestURL = v
	}
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_POLICY_URL")); v != "" {
		s.PolicyURL = v
	}
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_SECRET")); v != "" {
		s.TelemetrySecret = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_POLICY_REFRESH_SECONDS"); v > 0 {
		s.PolicyRefreshSeconds = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_TIMEOUT_MS"); v > 0 {
		s.HTTPTimeoutMS = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_QUEUE_SIZE"); v > 0 {
		s.QueueSize = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_MAX_QUEUE_BYTES"); v > 0 {
		s.MaxQueueBytes = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_MAX_BODY_BYTES"); v > 0 {
		s.MaxBodyBytes = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_BATCH_SIZE"); v > 0 {
		s.BatchSize = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_MAX_BATCH_BYTES"); v > 0 {
		s.MaxBatchBytes = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_FLUSH_INTERVAL_MS"); v > 0 {
		s.FlushIntervalMS = v
	}
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_SPOOL_ENABLED")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			s.SpoolEnabled = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_SPOOL_DIR")); v != "" {
		s.SpoolDir = v
	}
	if v := parsePositiveEnvInt("MOZIA_TELEMETRY_SPOOL_MAX_BYTES"); v > 0 {
		s.SpoolMaxBytes = v
	}
	if v := strings.TrimSpace(os.Getenv("MOZIA_TELEMETRY_ALERT_WEBHOOK_URL")); v != "" {
		s.AlertWebhookURL = v
	}
}

func parsePositiveEnvInt(key string) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func clampInt(val, fallback, minVal, maxVal int) int {
	if val <= 0 {
		val = fallback
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

// GetMoziaTelemetrySetting returns a sanitized snapshot copy of current gateway telemetry config.
func GetMoziaTelemetrySetting() MoziaTelemetrySetting {
	moziaTelemetryMu.RLock()
	cp := defaultMoziaTelemetry
	moziaTelemetryMu.RUnlock()

	cp.IngestURL = strings.TrimSpace(cp.IngestURL)
	cp.PolicyURL = strings.TrimSpace(cp.PolicyURL)
	cp.TelemetrySecret = strings.TrimSpace(cp.TelemetrySecret)
	cp.AlertWebhookURL = strings.TrimSpace(cp.AlertWebhookURL)
	cp.SpoolDir = strings.TrimSpace(cp.SpoolDir)
	if cp.SpoolDir == "" {
		cp.SpoolDir = "telemetry_spool"
	}
	cp.PolicyRefreshSeconds = clampInt(cp.PolicyRefreshSeconds, 60, 10, 3600)
	cp.HTTPTimeoutMS = clampInt(cp.HTTPTimeoutMS, 30000, 500, 120000)
	cp.QueueSize = clampInt(cp.QueueSize, 256, 64, 65536)
	cp.MaxQueueBytes = clampInt(cp.MaxQueueBytes, 32*1024*1024, 1*1024*1024, 256*1024*1024)
	cp.MaxBodyBytes = clampInt(cp.MaxBodyBytes, 196608, 4096, 4194304)
	cp.BatchSize = clampInt(cp.BatchSize, 5, 1, 200)
	cp.MaxBatchBytes = clampInt(cp.MaxBatchBytes, 512*1024, 65536, 8*1024*1024)
	cp.FlushIntervalMS = clampInt(cp.FlushIntervalMS, 2000, 200, 30000)
	cp.SpoolMaxBytes = clampInt(cp.SpoolMaxBytes, 80*1024*1024, 4*1024*1024, 1024*1024*1024)
	return cp
}

// SetMoziaTelemetrySettingForTest overrides the setting safely in tests.
func SetMoziaTelemetrySettingForTest(next MoziaTelemetrySetting) func() {
	moziaTelemetryMu.Lock()
	prev := defaultMoziaTelemetry
	defaultMoziaTelemetry = next
	moziaTelemetryMu.Unlock()
	return func() {
		moziaTelemetryMu.Lock()
		defaultMoziaTelemetry = prev
		moziaTelemetryMu.Unlock()
	}
}
