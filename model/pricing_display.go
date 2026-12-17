package model

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

const PricingDisplayVersion = "price-comparison-v1"

type PricingDisplay struct {
	Version  string                  `json:"version"`
	Items    []PricingDisplayItem    `json:"items"`
	Official *PricingDisplayOfficial `json:"official,omitempty"`
}

type PricingDisplayOfficial struct {
	Currency     string `json:"currency"`
	BillingExpr  string `json:"billing_expr,omitempty"`
	SourceURL    string `json:"source_url"`
	VerifiedAt   string `json:"verified_at"`
	NoteMarkdown string `json:"note_markdown,omitempty"`
}

type PricingDisplayItem struct {
	Key               string   `json:"key"`
	Item              string   `json:"item"`
	Unit              string   `json:"unit"`
	Condition         string   `json:"condition,omitempty"`
	Note              string   `json:"note,omitempty"`
	FreeCount         *int     `json:"free_count,omitempty"`
	OurAmountUSD      *float64 `json:"our_amount_usd,omitempty"`
	OfficialAmountUSD *float64 `json:"official_amount_usd,omitempty"`
}

type PricingOfficialDiscount struct {
	Editable bool   `json:"editable"`
	BaseMin  string `json:"base_min"`
	BaseMax  string `json:"base_max"`
}

func resolveCustomerPricingDisplay(
	pricing Pricing,
	baseExprScale float64,
	resolved MoziaResolvedCustomerPricing,
) (factor float64, discountFactor float64, discountSource string, customExpr string, compareWholeRequest bool) {
	factor = resolved.OfficialFactor * baseExprScale
	if resolved.Mode == MoziaPriceBookItemModeCustomExpr && resolved.CustomExpr != "" {
		factor, _ = billing_setting.CurrencyToBaseUnitScale(resolved.CustomCurrency)
		if factor <= 0 {
			factor = 1
		}
		customExpr = resolved.CustomExpr
		discountSource = "custom_expr"
		if resolved.HasOverride && resolved.OverrideDiscount > 0 {
			base, scale, err := ActivePriceBookBaseline(pricing.ModelName, false, nil)
			if err == nil && base != "" {
				offerFactor := scale * resolved.OverrideDiscount
				contract := extractExprPricingItems(resolved.CustomExpr, factor, pricing.BillingUsageSchema)
				offer := extractExprPricingItems(base, offerFactor, pricing.BillingUsageSchema)
				if len(contract) == 1 && len(offer) == 1 && contract[0].Key == offer[0].Key &&
					(contract[0].Key == "task:request" || contract[0].Key == "task:image") &&
					contract[0].OurAmountUSD != nil && offer[0].OurAmountUSD != nil {
					if *offer[0].OurAmountUSD < *contract[0].OurAmountUSD {
						customExpr, factor = base, offerFactor
						discountFactor = resolved.OverrideDiscount
						discountSource = "user_override"
					}
				} else {
					compareWholeRequest = true
				}
			}
		}
		return factor, discountFactor, discountSource, customExpr, compareWholeRequest
	}
	if resolved.OfficialFactor > 0 && math.Abs(resolved.OfficialFactor-1.0) > 1e-9 {
		discountFactor = resolved.OfficialFactor
		if resolved.HasOverride && math.Abs(resolved.OfficialFactor-resolved.OverrideDiscount) <= 1e-9 {
			discountSource = "user_override"
		} else if resolved.PriceBookCode != "" && !resolved.IsDefaultPriceBook {
			discountSource = "price_book"
		} else {
			discountSource = "default_price_book"
		}
	}
	return factor, discountFactor, discountSource, "", false
}

func (pricing *Pricing) ApplyCustomerPricing(groups map[string]float64, resolved MoziaResolvedCustomerPricing) float64 {
	pricing.CustomerDiscountFactor = 0
	pricing.CustomerDiscountSource = ""
	pricing.GroupDiscountFactors = nil
	pricing.GroupDiscountSources = nil
	pricing.GroupBillingOverrides = nil
	factor, discountFactor, discountSource, customExpr, compareWholeRequest := resolveCustomerPricingDisplay(
		*pricing,
		platformExprBaseUnitScale(*pricing),
		resolved,
	)
	if customExpr != "" {
		pricing.BillingMode = billing_setting.BillingModeTieredExpr
		pricing.BillingExpr = customExpr
		pricing.BillingPluginVariants = nil
		pricing.CompareWholeRequest = compareWholeRequest
	}
	pricing.CustomerDiscountFactor = discountFactor
	pricing.CustomerDiscountSource = discountSource
	if factor != 1 && len(groups) > 0 {
		pricing.GroupRatio = make(map[string]float64, len(groups))
		for group, ratio := range groups {
			pricing.GroupRatio[group] = ratio * factor
		}
	}
	return factor
}

func (pricing *Pricing) ApplyCustomerPricingByGroup(
	groups map[string]float64,
	resolveForGroup func(group string) MoziaResolvedCustomerPricing,
) {
	pricing.CustomerDiscountFactor = 0
	pricing.CustomerDiscountSource = ""
	pricing.GroupDiscountFactors = nil
	pricing.GroupDiscountSources = nil
	pricing.GroupBillingOverrides = nil
	pricing.CompareWholeRequest = false

	targetGroups := make([]string, 0, len(groups))
	if len(pricing.EnableGroup) > 0 && !slices.Contains(pricing.EnableGroup, "all") {
		for _, g := range pricing.EnableGroup {
			if _, ok := groups[g]; ok && !slices.Contains(targetGroups, g) {
				targetGroups = append(targetGroups, g)
			}
		}
	}
	if len(targetGroups) == 0 {
		for g := range groups {
			targetGroups = append(targetGroups, g)
		}
	}
	if len(targetGroups) == 0 {
		if resolveForGroup != nil {
			pricing.ApplyCustomerPricing(groups, resolveForGroup(""))
		}
		return
	}
	slices.Sort(targetGroups)

	baseExprScale := platformExprBaseUnitScale(*pricing)
	effectiveRatios := make(map[string]float64, len(targetGroups))
	groupDiscountFactors := make(map[string]float64)
	groupDiscountSources := make(map[string]string)
	groupBillingOverrides := make(map[string]PricingGroupBillingOverride)

	anyFactorDiffers := false
	allSameCustomExpr := true
	sharedCustomExpr := ""
	sharedCompareWhole := false

	for _, group := range targetGroups {
		resolved := resolveForGroup(group)
		factor, discFactor, discSource, customExpr, compareWhole := resolveCustomerPricingDisplay(
			*pricing,
			baseExprScale,
			resolved,
		)
		baseRatio := groups[group]
		effectiveRatios[group] = baseRatio * factor
		if math.Abs(factor-1.0) > 1e-12 {
			anyFactorDiffers = true
		}
		if discFactor > 0 {
			groupDiscountFactors[group] = discFactor
		}
		if discSource != "" {
			groupDiscountSources[group] = discSource
		}
		if customExpr != "" {
			groupBillingOverrides[group] = PricingGroupBillingOverride{
				BillingExpr:         customExpr,
				Factor:              factor,
				CompareWholeRequest: compareWhole,
			}
			if sharedCustomExpr == "" {
				sharedCustomExpr = customExpr
				sharedCompareWhole = compareWhole
			} else if sharedCustomExpr != customExpr || sharedCompareWhole != compareWhole {
				allSameCustomExpr = false
			}
		} else {
			allSameCustomExpr = false
		}
	}

	if anyFactorDiffers {
		pricing.GroupRatio = effectiveRatios
	}
	if len(groupDiscountFactors) > 0 {
		pricing.GroupDiscountFactors = groupDiscountFactors
	}
	if len(groupDiscountSources) > 0 {
		pricing.GroupDiscountSources = groupDiscountSources
	}
	if len(groupBillingOverrides) > 0 {
		if allSameCustomExpr && sharedCustomExpr != "" {
			pricing.BillingMode = billing_setting.BillingModeTieredExpr
			pricing.BillingExpr = sharedCustomExpr
			pricing.BillingPluginVariants = nil
			pricing.CompareWholeRequest = sharedCompareWhole
		} else {
			pricing.GroupBillingOverrides = groupBillingOverrides
		}
	}

	bestGroup := ""
	bestRatio := math.Inf(1)
	for _, passPositiveOnly := range []bool{true, false} {
		for _, group := range targetGroups {
			if passPositiveOnly && groups[group] <= 0 {
				continue
			}
			if ratio := effectiveRatios[group]; ratio < bestRatio {
				bestRatio = ratio
				bestGroup = group
			}
		}
		if bestGroup != "" {
			break
		}
	}
	if bestGroup != "" {
		pricing.CustomerDiscountFactor = groupDiscountFactors[bestGroup]
		pricing.CustomerDiscountSource = groupDiscountSources[bestGroup]
	}
}

func platformExprBaseUnitScale(pricing Pricing) float64 {
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		return billing_setting.GetExprBaseUnitScaleForModel(pricing.ModelName, pricing.BillingExpr)
	}
	return 1.0
}

func buildPlatformDisplayItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	if customerRatio < 0 {
		customerRatio = 0
	}
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		exprScale := billing_setting.GetExprBaseUnitScaleForModel(pricing.ModelName, pricing.BillingExpr)
		items := extractExprPricingItems(pricing.BillingExpr, exprScale*customerRatio, pricing.BillingUsageSchema)
		if len(items) > 0 {
			return items
		}
		return []PricingDisplayItem{{
			Key: "dynamic", Item: "动态计费", Unit: "dynamic",
			Condition: "按请求内容、参数与实际用量", Note: "以实际账单为准",
		}}
	}
	if pricing.QuotaType == 1 {
		return buildFixedPricingItems(pricing, customerRatio)
	}
	return buildTokenPricingItems(pricing, customerRatio)
}

func formatOfficialDiscount(rate float64) string {
	return strconv.FormatFloat(math.Round(rate*1e6)/1e6, 'f', -1, 64)
}

func buildTokenPricingItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	inputPrice := pricing.ModelRatio * 2 * customerRatio
	items := []PricingDisplayItem{
		pricingAmountItem("token:input", "输入 Token", "million_tokens", "全部请求", "", inputPrice),
		pricingAmountItem("token:output", "输出 Token", "million_tokens", "全部请求", "", inputPrice*pricing.CompletionRatio),
	}
	optional := []struct {
		key   string
		item  string
		ratio *float64
	}{
		{key: "token:cache_read", item: "缓存读取", ratio: pricing.CacheRatio},
		{key: "token:cache_write", item: "缓存写入", ratio: pricing.CreateCacheRatio},
		{key: "token:image_input", item: "图片输入", ratio: pricing.ImageRatio},
		{key: "token:audio_input", item: "音频输入", ratio: pricing.AudioRatio},
		{key: "token:audio_output", item: "音频输出", ratio: pricing.AudioCompletionRatio},
	}
	for _, rate := range optional {
		if rate.ratio == nil {
			continue
		}
		items = append(items, pricingAmountItem(rate.key, rate.item, "million_tokens", "全部请求", "", inputPrice**rate.ratio))
	}
	return items
}

func buildFixedPricingItems(pricing Pricing, customerRatio float64) []PricingDisplayItem {
	return []PricingDisplayItem{
		pricingAmountItem("task:request", "模型调用", "request", "", "", pricing.ModelPrice*customerRatio),
	}
}

func attachOfficialItemsFromExpr(
	items []PricingDisplayItem,
	officialExpr string,
	officialUSDScale float64,
	usageSchema map[string]jsplugin.UsageFieldSchema,
) {
	officialItems := extractExprPricingItems(officialExpr, officialUSDScale, usageSchema)
	if len(officialItems) == 0 {
		return
	}
	byKey := make(map[string]float64, len(officialItems))
	for _, item := range officialItems {
		if item.OurAmountUSD != nil {
			byKey[item.Key] = *item.OurAmountUSD
		}
	}
	for index := range items {
		item := &items[index]
		if item.OurAmountUSD == nil {
			continue
		}
		officialUSD, exists := byKey[item.Key]
		if !exists {
			continue
		}
		value := officialUSD
		item.OfficialAmountUSD = &value
	}
}

func officialPriceToUSD(amount float64, currency string) (float64, bool) {
	scale, ok := currencyToUSDScale(currency)
	if !ok {
		return 0, false
	}
	return amount * scale, true
}

func pricingAmountItem(key string, item string, unit string, condition string, note string, amount float64) PricingDisplayItem {
	return PricingDisplayItem{
		Key: key, Item: item, Unit: unit, Condition: condition, Note: note, OurAmountUSD: &amount,
	}
}
