package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Level string

const (
	LevelRead    Level = "read"
	LevelOperate Level = "operate"
	LevelWrite   Level = "write"
)

func (l Level) rank() int {
	switch l {
	case LevelRead:
		return 1
	case LevelOperate:
		return 2
	case LevelWrite:
		return 3
	default:
		return 0
	}
}

func (l Level) Allows(required Level) bool {
	return l.rank() >= required.rank() && required.rank() > 0
}

type Transport string

const (
	TransportHTTP  Transport = "http"
	TransportStdio Transport = "stdio"
)

var AllToolsets = []string{
	"ops",
	"logs_report",
	"pricing_mozia",
	"channel",
	"catalog_group",
	"user_token",
}

type Config struct {
	BaseURL          string
	Transport        Transport
	StdioPAT         string
	ListenAddr       string
	Allow            Level
	Toolsets         []string
	ConfirmSecret    []byte
	ConfirmTTL       time.Duration
	UpstreamRPS      float64
	UpstreamBurst    int
	UpstreamTimeout  time.Duration
	CacheTTL         time.Duration
	QuotaPerUnit     float64
	MaxBatchItems    int
	MaxQuotaDeltaUSD float64
	LogLevel         string
	Timezone         *time.Location
}

func LoadFromEnv() (Config, error) {
	return Load(os.LookupEnv)
}

func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, fallback string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return fallback
	}

	rawBase := get("NEWAPI_BASE_URL", "")
	if rawBase == "" {
		return Config{}, errors.New("NEWAPI_BASE_URL is required")
	}
	parsedBase, err := url.Parse(rawBase)
	if err != nil || (parsedBase.Scheme != "http" && parsedBase.Scheme != "https") || parsedBase.Host == "" {
		return Config{}, fmt.Errorf("NEWAPI_BASE_URL must be a valid http(s) URL: %q", rawBase)
	}
	baseURL := strings.TrimRight(rawBase, "/")
	baseURL = strings.TrimSuffix(baseURL, "/api")

	transport := Transport(strings.ToLower(get("MCP_TRANSPORT", string(TransportHTTP))))
	if transport != TransportHTTP && transport != TransportStdio {
		return Config{}, fmt.Errorf("MCP_TRANSPORT must be http or stdio, got %q", transport)
	}

	pat := get("NEWAPI_PAT", "")
	if transport == TransportHTTP && pat != "" {
		return Config{}, errors.New("NEWAPI_PAT must not be set in http mode; callers send Authorization: Bearer <pat> per request")
	}
	if transport == TransportStdio && pat == "" {
		return Config{}, errors.New("NEWAPI_PAT is required when MCP_TRANSPORT=stdio")
	}

	allow := Level(strings.ToLower(get("MCP_ALLOW", string(LevelRead))))
	if allow.rank() == 0 {
		return Config{}, fmt.Errorf("MCP_ALLOW must be read, operate, or write, got %q", allow)
	}

	toolsets, err := parseToolsets(get("MCP_TOOLSETS", ""))
	if err != nil {
		return Config{}, err
	}

	confirmSecret, err := parseConfirmSecret(get("MCP_CONFIRM_SECRET", ""))
	if err != nil {
		return Config{}, err
	}

	rps, err := parsePositiveFloat(get("MCP_UPSTREAM_RPS", "1.5"), "MCP_UPSTREAM_RPS")
	if err != nil {
		return Config{}, err
	}
	burst, err := parsePositiveInt(get("MCP_UPSTREAM_BURST", "10"), "MCP_UPSTREAM_BURST")
	if err != nil {
		return Config{}, err
	}
	timeout, err := parsePositiveDuration(get("MCP_UPSTREAM_TIMEOUT", "30s"), "MCP_UPSTREAM_TIMEOUT")
	if err != nil {
		return Config{}, err
	}
	confirmTTL, err := parsePositiveDuration(get("MCP_CONFIRM_TTL", "5m"), "MCP_CONFIRM_TTL")
	if err != nil {
		return Config{}, err
	}
	cacheTTL, err := time.ParseDuration(get("MCP_CACHE_TTL", "20s"))
	if err != nil || cacheTTL < 0 {
		return Config{}, errors.New("MCP_CACHE_TTL must be a non-negative duration")
	}
	quotaPerUnit, err := parsePositiveFloat(get("MCP_QUOTA_PER_UNIT", "500000"), "MCP_QUOTA_PER_UNIT")
	if err != nil {
		return Config{}, err
	}
	maxBatchItems, err := parsePositiveInt(get("MCP_MAX_BATCH_ITEMS", "120"), "MCP_MAX_BATCH_ITEMS")
	if err != nil {
		return Config{}, err
	}
	maxQuotaDeltaUSD, err := parsePositiveFloat(get("MCP_MAX_QUOTA_DELTA_USD", "1000"), "MCP_MAX_QUOTA_DELTA_USD")
	if err != nil {
		return Config{}, err
	}

	loc := time.Local
	if tz := get("TZ", ""); tz != "" {
		loaded, err := time.LoadLocation(tz)
		if err != nil {
			return Config{}, fmt.Errorf("invalid TZ %q: %w", tz, err)
		}
		loc = loaded
	}

	return Config{
		BaseURL:          baseURL,
		Transport:        transport,
		StdioPAT:         pat,
		ListenAddr:       get("MCP_LISTEN", ":8085"),
		Allow:            allow,
		Toolsets:         toolsets,
		ConfirmSecret:    confirmSecret,
		ConfirmTTL:       confirmTTL,
		UpstreamRPS:      rps,
		UpstreamBurst:    burst,
		UpstreamTimeout:  timeout,
		CacheTTL:         cacheTTL,
		QuotaPerUnit:     quotaPerUnit,
		MaxBatchItems:    maxBatchItems,
		MaxQuotaDeltaUSD: maxQuotaDeltaUSD,
		LogLevel:         strings.ToLower(get("MCP_LOG_LEVEL", "info")),
		Timezone:         loc,
	}, nil
}

func parseToolsets(raw string) ([]string, error) {
	if raw == "" {
		return slices.Clone(AllToolsets), nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		if !slices.Contains(AllToolsets, name) {
			return nil, fmt.Errorf("unknown toolset %q (valid: %s)", name, strings.Join(AllToolsets, ", "))
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("MCP_TOOLSETS resolved to empty list")
	}
	return out, nil
}

func parseConfirmSecret(raw string) ([]byte, error) {
	if raw == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("generate confirm secret: %w", err)
		}
		return []byte(hex.EncodeToString(buf)), nil
	}
	if len(raw) < 32 {
		return nil, errors.New("MCP_CONFIRM_SECRET must be at least 32 bytes")
	}
	return []byte(raw), nil
}

func parsePositiveFloat(raw, name string) (float64, error) {
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive number, got %q", name, raw)
	}
	return v, nil
}

func parsePositiveInt(raw, name string) (int, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", name, raw)
	}
	return v, nil
}

func parsePositiveDuration(raw, name string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration, got %q", name, raw)
	}
	return d, nil
}
