package model

import (
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPreviewBillingExpressionValidatesAndCompares(t *testing.T) {
	originalRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7.2
	t.Cleanup(func() { operation_setting.USDExchangeRate = originalRate })

	preview := PreviewBillingExpression(BillingExprPreviewRequest{
		ModelName:       "",
		BillingExpr:     `tier("base", p * 7.2 + c * 36)`,
		Currency:        "CNY",
		CompareTarget:   "expr",
		CompareExpr:     `tier("base", p * 2 + c * 10)`,
		CompareCurrency: "USD",
	})
	require.True(t, preview.Valid)
	assert.False(t, preview.IsDynamicFallback)
	require.Len(t, preview.Items, 2)
	assert.InDelta(t, 1.0, *preview.Items[0].OurAmountUSD, 1e-6)
	assert.InDelta(t, 5.0, *preview.Items[1].OurAmountUSD, 1e-6)
	require.NotNil(t, preview.Comparison)
	assert.True(t, preview.Comparison.Matched)
	assert.True(t, preview.Comparison.Uniform)
	assert.Equal(t, "0.5", preview.Comparison.MinDiscount)

	invalid := PreviewBillingExpression(BillingExprPreviewRequest{
		BillingExpr: "p *",
		Currency:    "USD",
	})
	assert.False(t, invalid.Valid)
	assert.NotEmpty(t, invalid.Error)
}
