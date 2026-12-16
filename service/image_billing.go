package service

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// PrepareImageBillingForRequest reserves the effective outbound image quantity
// before each attempt, including channel retries and parameter overrides. The
// client request body stays frozen; only the independent quantity is refreshed.
func PrepareImageBillingForRequest(c *gin.Context, info *relaycommon.RelayInfo, count int) *types.NewAPIError {
	if count < 1 || count > dto.MaxImageN {
		return types.NewErrorWithStatusCode(fmt.Errorf("image_count must be an integer between 1 and %d", dto.MaxImageN), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	info.ImageRequestCount = count
	info.BillingImageCount = nil
	var quota int
	var err error
	if snap := info.TieredBillingSnapshot; snap != nil && snap.BillingMode == "tiered_expr" {
		// Token-only image expressions must not acquire a quantity multiplier.
		if snap.EstimatedImageCount == nil && (info.OverrideBillingSnapshot == nil || info.OverrideBillingSnapshot.EstimatedImageCount == nil) {
			return nil
		}
		request := billingexpr.RequestInput{}
		if info.BillingRequestInput != nil {
			request = *info.BillingRequestInput
		}
		request.ImageCount = &count
		for _, quote := range []*billingexpr.BillingSnapshot{snap, info.OverrideBillingSnapshot} {
			if quote == nil || quote.EstimatedImageCount == nil {
				continue
			}
			cost, trace, runErr := billingexpr.RunExprByHashWithRequest(quote.ExprString, quote.ExprHash, billingexpr.TokenParams{
				P: float64(quote.EstimatedPromptTokens), C: float64(quote.EstimatedCompletionTokens), Len: float64(quote.EstimatedPromptTokens),
			}, request)
			if runErr != nil {
				return types.NewErrorWithStatusCode(runErr, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			beforeGroup := cost / 1_000_000 * quote.QuotaPerUnit
			if trace.BillingUnit != billingexpr.BillingUnitRequest && quote.PreConsumeMultiplier != 0 {
				beforeGroup *= quote.PreConsumeMultiplier
			}
			if quote == snap {
				quote.GroupRatio = info.PriceData.GroupRatioInfo.GroupRatio
			}
			amount, quoteErr := billingexpr.QuotaRoundStrict(beforeGroup * quote.GroupRatio)
			if quoteErr != nil {
				return types.NewErrorWithStatusCode(quoteErr, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			quote.EstimatedImageCount = trace.ImageCount
			quote.EstimatedQuotaBeforeGroup = beforeGroup
			quote.EstimatedQuotaAfterGroup = amount
			quote.EstimatedTier = trace.MatchedTier
			quote.EstimatedBillingUnit = trace.BillingUnit
			quote.EstimatedFixedPrice = trace.FixedPrice
		}
		quota = estimatedBillingQuote(info).EstimatedQuotaAfterGroup
	} else {
		quantity := 1
		if info.PriceData.UsePrice {
			quantity = count
		}
		// Overwrite the per-attempt ratio so a failed attempt cannot leak its
		// quantity into another channel.
		info.PriceData.AddOtherRatio("n", float64(quantity))
		base := info.ImageQuotaBeforeGroup
		if info.PriceData.UsePrice {
			base = info.PriceData.ModelPrice * common.QuotaPerUnit
		}
		quota, err = common.QuotaFromFloatStrict(info.PriceData.ApplyOtherRatiosToFloat(base * info.PriceData.GroupRatioInfo.GroupRatio))
	}
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	info.PriceData.QuotaToPreConsume = quota
	if quota == 0 && info.Billing == nil {
		return nil
	}
	info.PriceData.FreeModel = false
	if info.Billing == nil {
		return PreConsumeBilling(c, quota, info)
	}
	if err := info.Billing.Reserve(quota); err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	info.FinalPreConsumedQuota = info.Billing.GetPreConsumedQuota()
	return nil
}
