package billing_setting

import (
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

const (
	maxOfficialPricingExprLen = 20000
	DefaultOfficialUSDRate    = 7.3
)

type OfficialPricing struct {
	Currency     string `json:"currency"`
	BillingExpr  string `json:"billing_expr"`
	SourceURL    string `json:"source_url"`
	VerifiedAt   string `json:"verified_at"`
	NoteMarkdown string `json:"note_markdown,omitempty"`
}

func NormalizeOfficialPricing(pricing OfficialPricing) OfficialPricing {
	return OfficialPricing{
		Currency:     strings.ToUpper(strings.TrimSpace(pricing.Currency)),
		BillingExpr:  strings.TrimSpace(pricing.BillingExpr),
		SourceURL:    strings.TrimSpace(pricing.SourceURL),
		VerifiedAt:   strings.TrimSpace(pricing.VerifiedAt),
		NoteMarkdown: strings.TrimSpace(pricing.NoteMarkdown),
	}
}

func GetOfficialPricing(model string) (OfficialPricing, bool) {
	pricing, ok := billingSetting.OfficialPricing[model]
	if !ok {
		return OfficialPricing{}, false
	}
	return pricing, true
}

func GetOfficialPricingCopy() map[string]OfficialPricing {
	return maps.Clone(billingSetting.OfficialPricing)
}

func GetConfiguredOfficialUSDRate() float64 {
	return billingSetting.OfficialUSDRate
}

// GetEffectiveOfficialUSDRate returns the CNY-per-USD settlement rate used by
// USD-denominated model pricing expressions. When an explicit official USD rate
// is not configured (> 0), it preserves legacy USDExchangeRate values (> 1) and
// defaults to DefaultOfficialUSDRate when the ledger runs in 1:1 CNY mode.
func GetEffectiveOfficialUSDRate() float64 {
	if rate := billingSetting.OfficialUSDRate; rate > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) {
		return rate
	}
	if operation_setting.USDExchangeRate > 1.000001 && !math.IsNaN(operation_setting.USDExchangeRate) && !math.IsInf(operation_setting.USDExchangeRate, 0) {
		return operation_setting.USDExchangeRate
	}
	return DefaultOfficialUSDRate
}

func ValidateOfficialUSDRateString(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("official USD rate is required")
	}
	rate, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 10000 {
		return fmt.Errorf("official USD rate must be a finite number between 0 and 10000")
	}
	return nil
}

// CurrencyToBaseUnitScale converts an amount in currency ("CNY" or "USD") into
// gateway base ledger units (where 1 base unit = common.QuotaPerUnit).
//
// In Mozia's 1:1 CNY ledger mode (USDExchangeRate = 1), 1 base unit equals ¥1 CNY,
// so CNY expressions run at exact 1.0x and USD expressions scale by GetEffectiveOfficialUSDRate().
func CurrencyToBaseUnitScale(currency string) (float64, bool) {
	if operation_setting.USDExchangeRate <= 0 || math.IsNaN(operation_setting.USDExchangeRate) || math.IsInf(operation_setting.USDExchangeRate, 0) {
		return 0, false
	}
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "CNY":
		if math.Abs(operation_setting.USDExchangeRate-1.0) < 1e-12 {
			return 1.0, true
		}
		return 1.0 / operation_setting.USDExchangeRate, true
	case "USD":
		usdRate := GetEffectiveOfficialUSDRate()
		if math.Abs(usdRate-operation_setting.USDExchangeRate) < 1e-12 {
			return 1.0, true
		}
		return usdRate / operation_setting.USDExchangeRate, true
	default:
		return 0, false
	}
}

// GetExprBaseUnitScaleForModel returns the currency-to-base-unit multiplier when
// exprStr comes from OfficialPricing[model]. Non-official or legacy base-unit
// expressions retain a scale of 1.0.
func GetExprBaseUnitScaleForModel(model string, exprStr string) float64 {
	if official, ok := GetOfficialPricing(model); ok {
		normalized := NormalizeOfficialPricing(official)
		if normalized.BillingExpr != "" && strings.TrimSpace(exprStr) == normalized.BillingExpr {
			if scale, ok := CurrencyToBaseUnitScale(normalized.Currency); ok && scale > 0 {
				return scale
			}
		}
	}
	return 1.0
}

func ValidateOfficialPricingEntry(model string, pricing OfficialPricing) error {
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 191 {
		return fmt.Errorf("official pricing model name is required")
	}
	normalized := NormalizeOfficialPricing(pricing)
	if normalized.Currency != "USD" && normalized.Currency != "CNY" {
		return fmt.Errorf("official pricing currency for model %q must be USD or CNY", model)
	}
	parsedURL, err := url.ParseRequestURI(normalized.SourceURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return fmt.Errorf("official pricing source URL for model %q is invalid", model)
	}
	if _, err := time.Parse(time.DateOnly, normalized.VerifiedAt); err != nil {
		return fmt.Errorf("official pricing verification date for model %q must use YYYY-MM-DD", model)
	}
	if normalized.BillingExpr == "" {
		return fmt.Errorf("official pricing billing expression for model %q is required", model)
	}
	if len(normalized.BillingExpr) > maxOfficialPricingExprLen {
		return fmt.Errorf("official pricing billing expression for model %q is too long", model)
	}
	if err := SmokeTestAnyBillingExpr(model, normalized.BillingExpr); err != nil {
		return fmt.Errorf("official pricing billing expression for model %q: %w", model, err)
	}
	if len(normalized.NoteMarkdown) > 20000 {
		return fmt.Errorf("official pricing note for model %q is too long", model)
	}
	return nil
}

func ValidateOfficialPricingJSONString(raw string) error {
	configs := make(map[string]OfficialPricing)
	if err := common.UnmarshalJsonStr(raw, &configs); err != nil {
		return fmt.Errorf("invalid official pricing JSON: %w", err)
	}
	for model, pricing := range configs {
		if err := ValidateOfficialPricingEntry(model, pricing); err != nil {
			return err
		}
	}
	return nil
}

// SmokeTestAnyBillingExpr validates both standard token/fixed expressions and
// task usage expressions (using u("...")). For task expressions, it validates
// against a matching plugin schema when loaded, or falls back to AST-inferred
// smoke vectors so official/cost pricing can be configured independently of
// channel bindings.
func SmokeTestAnyBillingExpr(model string, exprStr string) error {
	exprStr = strings.TrimSpace(exprStr)
	if exprStr == "" {
		return fmt.Errorf("billing expression is required")
	}
	if _, err := billingexpr.CompileFromCache(exprStr); err != nil {
		return err
	}

	usedUsageKeys := billingexpr.UsedUsageKeys(exprStr)
	if len(usedUsageKeys) == 0 && !billingexpr.UsedVars(exprStr)["u"] {
		return SmokeTestExpr(exprStr)
	}
	if billingexpr.UsesFixedPricing(exprStr) {
		return fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	if billingexpr.UsesChatQuantities(exprStr) {
		return fmt.Errorf("task usage expressions cannot read chat request quantities such as token counts or image_count")
	}

	if schema := lookupModelUsageSchema(model); len(schema) > 0 {
		allDeclared := true
		for key := range usedUsageKeys {
			if _, ok := schema[key]; !ok {
				allDeclared = false
				break
			}
		}
		if allDeclared {
			return SmokeTestTaskExpr(exprStr, schema)
		}
	}

	vectors := syntheticTaskUsageSmokeVectors(exprStr, usedUsageKeys)
	for _, usage := range vectors {
		for _, request := range billingExprSmokeRequests() {
			request.Usage = usage
			result, _, err := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{}, request)
			if err != nil {
				return fmt.Errorf("usage vector %v: run failed: %w", usage, err)
			}
			if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
				return fmt.Errorf("usage vector %v: result must be finite and non-negative, got %f", usage, result)
			}
		}
	}
	return nil
}

func lookupModelUsageSchema(model string) map[string]jsplugin.UsageFieldSchema {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	generation := jsplugin.DefaultRegistry.Generation()
	if generation == nil {
		return nil
	}
	target := model
	if canonical, ok := generation.CanonicalModel(model); ok {
		target = canonical
	}
	plugins := generation.PluginsByModel(target)
	if len(plugins) == 0 {
		return nil
	}
	schema, _ := plugins[0].Meta.UsageForModel(target)
	return schema
}

func syntheticTaskUsageSmokeVectors(exprStr string, usedUsageKeys map[string]bool) []map[string]any {
	if len(usedUsageKeys) == 0 {
		return []map[string]any{{}}
	}
	_, body := billingexpr.ParseExprVersion(exprStr)
	enumStrings := make(map[string][]string)
	boolKeys := make(map[string]bool)
	if tree, err := parser.Parse(body); err == nil {
		ast.Walk(&tree.Node, &usageHintCollector{
			enumStrings: enumStrings,
			boolKeys:    boolKeys,
		})
	}

	keys := make([]string, 0, len(usedUsageKeys))
	for key := range usedUsageKeys {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	dimensions := make([]usageSmokeDimension, 0, len(keys))
	for _, key := range keys {
		if values := enumStrings[key]; len(values) > 0 {
			candidates := make([]any, 0, len(values)+1)
			for _, v := range values {
				candidates = append(candidates, v)
			}
			candidates = append(candidates, "")
			dimensions = append(dimensions, usageSmokeDimension{name: key, values: candidates})
			continue
		}
		if boolKeys[key] {
			dimensions = append(dimensions, usageSmokeDimension{name: key, values: []any{false, true}})
			continue
		}
		dimensions = append(dimensions, usageSmokeDimension{name: key, values: []any{float64(0), float64(1), float64(10)}})
	}

	vectors := make([]map[string]any, 0, maxTaskExprSmokeTests)
	var build func(int, map[string]any)
	build = func(index int, current map[string]any) {
		if len(vectors) >= maxTaskExprSmokeTests {
			return
		}
		if index == len(dimensions) {
			vector := make(map[string]any, len(current))
			maps.Copy(vector, current)
			vectors = append(vectors, vector)
			return
		}
		for _, value := range dimensions[index].values {
			current[dimensions[index].name] = value
			build(index+1, current)
		}
		delete(current, dimensions[index].name)
	}
	build(0, make(map[string]any, len(dimensions)))
	return vectors
}

type usageHintCollector struct {
	enumStrings map[string][]string
	boolKeys    map[string]bool
}

func (c *usageHintCollector) Visit(node *ast.Node) {
	binary, ok := (*node).(*ast.BinaryNode)
	if !ok || (binary.Operator != "==" && binary.Operator != "!=") {
		return
	}
	checkPair := func(callSide, litSide ast.Node) {
		call, ok := callSide.(*ast.CallNode)
		if !ok || call.Callee.String() != "u" || len(call.Arguments) != 1 {
			return
		}
		keyNode, ok := call.Arguments[0].(*ast.StringNode)
		if !ok || strings.TrimSpace(keyNode.Value) == "" {
			return
		}
		switch lit := litSide.(type) {
		case *ast.StringNode:
			if !slices.Contains(c.enumStrings[keyNode.Value], lit.Value) {
				c.enumStrings[keyNode.Value] = append(c.enumStrings[keyNode.Value], lit.Value)
			}
		case *ast.BoolNode:
			c.boolKeys[keyNode.Value] = true
		}
	}
	checkPair(binary.Left, binary.Right)
	checkPair(binary.Right, binary.Left)
}
