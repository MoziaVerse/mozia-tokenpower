package shape

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultPageSize  = 20
	MaxPageSize      = 100
	MaxResponseBytes = 60 * 1024
	MaxUntrustedLen  = 2048
)

func ClampPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	return page, pageSize
}

func QuotaToUSD(quota int64, quotaPerUnit float64) float64 {
	if quotaPerUnit <= 0 {
		quotaPerUnit = 500000
	}
	return math.Round((float64(quota)/quotaPerUnit)*1e6) / 1e6
}

func USDToQuota(usd float64, quotaPerUnit float64) (int64, error) {
	if math.IsNaN(usd) || math.IsInf(usd, 0) {
		return 0, fmt.Errorf("invalid USD amount")
	}
	if quotaPerUnit <= 0 {
		quotaPerUnit = 500000
	}
	raw := math.Round(usd * quotaPerUnit)
	if raw > float64(math.MaxInt64/2) || raw < float64(math.MinInt64/2) {
		return 0, fmt.Errorf("USD amount out of range")
	}
	return int64(raw), nil
}

func FormatUnix(ts int64, loc *time.Location) string {
	if ts <= 0 {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	return time.Unix(ts, 0).In(loc).Format("2006-01-02 15:04:05 MST")
}

func KeyFingerprint(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return "[EMPTY]"
	}
	sum := sha256.Sum256([]byte(trimmed))
	return fmt.Sprintf("[REDACTED sha256:%x]", sum[:4])
}

func RedactProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "[REDACTED_INVALID_URL]"
	}
	if parsed.User != nil {
		parsed.User = url.UserPassword("REDACTED", "REDACTED")
	}
	return parsed.String()
}

func RedactHeaderMapJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var headers map[string]any
	if err := json.Unmarshal([]byte(trimmed), &headers); err != nil {
		return "[REDACTED_RAW_HEADERS]"
	}
	sanitized := make(map[string]any, len(headers))
	for k, v := range headers {
		lower := strings.ToLower(k)
		if strings.Contains(lower, "auth") ||
			strings.Contains(lower, "key") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "secret") ||
			strings.Contains(lower, "cookie") {
			sanitized[k] = "[REDACTED]"
		} else {
			sanitized[k] = v
		}
	}
	encoded, err := json.Marshal(sanitized)
	if err != nil {
		return "[REDACTED_HEADERS]"
	}
	return string(encoded)
}

func Untrusted(s string) string {
	if len(s) <= MaxUntrustedLen {
		return s
	}
	return s[:MaxUntrustedLen] + "...[truncated]"
}

func CheckSize(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxResponseBytes {
		return nil, fmt.Errorf("response size (%d bytes) exceeds limit (%d bytes); narrow your query with filters, smaller page_size, or summary mode", len(data), MaxResponseBytes)
	}
	return data, nil
}
