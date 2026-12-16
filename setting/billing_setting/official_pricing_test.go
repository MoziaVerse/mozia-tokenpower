package billing_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateOfficialPricingJSONString(t *testing.T) {
	require.NoError(t, ValidateOfficialPricingJSONString(`{
		"claude-sonnet": {
			"currency": "USD",
			"billing_expr": "len <= 200000 ? tier(\"standard\", p * 3 + c * 15 + cr * 0.3 + cc * 3.75 + cc1h * 6) : tier(\"long_context\", p * 6 + c * 22.5 + cr * 0.6 + cc * 7.5 + cc1h * 12)",
			"source_url": "https://example.com/pricing",
			"verified_at": "2026-12-03"
		},
		"search-api": {
			"currency": "USD",
			"billing_expr": "tier(\"request\", fixed(0.005))",
			"source_url": "https://example.com/pricing",
			"verified_at": "2026-12-03"
		},
		"video-model": {
			"currency": "CNY",
			"billing_expr": "u(\"resolution\") == \"1080p\" ? tier(\"1080p\", u(\"seconds\") * 0.8) : tier(\"720p\", u(\"seconds\") * 0.4)",
			"source_url": "https://example.com/video-pricing",
			"verified_at": "2026-12-03"
		}
	}`))

	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"EUR","billing_expr":"tier(\"base\", p * 3)","source_url":"https://example.com","verified_at":"2026-12-03"}}`))
	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"USD","billing_expr":"tier(\"base\", p * 3)","source_url":"javascript:alert(1)","verified_at":"2026-12-03"}}`))
	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"USD","billing_expr":"tier(\"base\", p * 3)","source_url":"https://example.com","verified_at":"2026/12/03"}}`))
	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"USD","billing_expr":"","source_url":"https://example.com","verified_at":"2026-12-03"}}`))
	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"USD","billing_expr":"p *","source_url":"https://example.com","verified_at":"2026-12-03"}}`))
	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"USD","billing_expr":"tier(\"base\", p * -1)","source_url":"https://example.com","verified_at":"2026-12-03"}}`))
	assert.Error(t, ValidateOfficialPricingJSONString(`{"model":{"currency":"USD","billing_expr":"u(\"seconds\") * p","source_url":"https://example.com","verified_at":"2026-12-03"}}`))
}
