package model

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

type tokenDimensionMeta struct {
	variable string
	key      string
	label    string
}

var tokenDimensions = []tokenDimensionMeta{
	{"p", "input", "输入 Token"},
	{"c", "output", "输出 Token"},
	{"cr", "cache_read", "缓存读取"},
	{"cc", "cache_write", "缓存写入"},
	{"cc1h", "cache_write_1h", "缓存写入（1 小时）"},
	{"cc12h", "cache_write_12h", "缓存写入（12 小时）"},
	{"img", "image_input", "图片输入"},
	{"img_cr", "image_cache_read", "图片缓存读取"},
	{"img_o", "image_output", "图片输出"},
	{"ai", "audio_input", "音频输入"},
	{"ao", "audio_output", "音频输出"},
}

type exprBranch struct {
	keySuffix   string
	labelPrefix string
	condition   string
	note        string
	leaf        ast.Node
}

type lenConstraint struct {
	op    string // "<", "<=", ">", ">="
	value float64
}

type enumConstraint struct {
	key     string
	value   string
	negated bool
}

type BillingExprDiscountSummary struct {
	Matched     bool   `json:"matched"`
	Complete    bool   `json:"complete"`
	Uniform     bool   `json:"uniform"`
	MinDiscount string `json:"min_discount,omitempty"`
	MaxDiscount string `json:"max_discount,omitempty"`
	Method      string `json:"method,omitempty"` // "items" | "probe"
}

type BillingExprPreviewRequest struct {
	ModelName       string `json:"model_name"`
	BillingExpr     string `json:"billing_expr"`
	Currency        string `json:"currency"`
	CompareTarget   string `json:"compare_target,omitempty"` // "" | "platform" | "official" | "expr"
	CompareExpr     string `json:"compare_expr,omitempty"`
	CompareCurrency string `json:"compare_currency,omitempty"`
}

type BillingExprPreviewResult struct {
	Valid             bool                        `json:"valid"`
	Error             string                      `json:"error,omitempty"`
	Currency          string                      `json:"currency"`
	USDExchangeRate   float64                     `json:"usd_exchange_rate"`
	Items             []PricingDisplayItem        `json:"items"`
	IsDynamicFallback bool                        `json:"is_dynamic_fallback"`
	Comparison        *BillingExprDiscountSummary `json:"comparison,omitempty"`
	ComparisonItems   []PricingDisplayItem        `json:"comparison_items,omitempty"`
}

// extractExprPricingItems parses canonical billingexpr expressions into
// structured PricingDisplayItems scaled to USD (or caller's unit via scale).
// Returns nil when the expression uses constructs that cannot be represented
// faithfully as flat display items (caller falls back to "dynamic").
func extractExprPricingItems(expression string, scale float64, usageSchema map[string]jsplugin.UsageFieldSchema) []PricingDisplayItem {
	expression = strings.TrimSpace(expression)
	if expression == "" || math.IsNaN(scale) || math.IsInf(scale, 0) || scale < 0 {
		return nil
	}
	if _, err := billingexpr.CompileFromCache(expression); err != nil {
		return nil
	}
	_, body := billingexpr.ParseExprVersion(expression)
	tree, err := parser.Parse(body)
	if err != nil {
		return nil
	}

	node, multiplier, perImage, ok := unwrapOuterMultipliers(tree.Node)
	if !ok {
		return nil
	}
	totalScale := scale * multiplier
	if math.IsNaN(totalScale) || math.IsInf(totalScale, 0) || totalScale < 0 {
		return nil
	}

	branches, ok := flattenExprBranches(node)
	if !ok || len(branches) == 0 {
		return nil
	}

	items := make([]PricingDisplayItem, 0, len(branches)*3)
	for _, branch := range branches {
		branchItems, ok := extractLeafPricingItems(branch, totalScale, perImage, usageSchema)
		if !ok || len(branchItems) == 0 {
			return nil
		}
		items = append(items, branchItems...)
	}
	return items
}

func unwrapOuterMultipliers(node ast.Node) (ast.Node, float64, bool, bool) {
	scale := 1.0
	perImage := false
	for {
		binary, ok := node.(*ast.BinaryNode)
		if !ok || binary.Operator != "*" {
			break
		}
		// Keep single-term multiplication like `p * 3` or `u("seconds") * 0.4` intact.
		if isSinglePricingTerm(binary) {
			break
		}
		if ratio, valid := pricingNumber(binary.Right); valid {
			scale *= ratio
			node = binary.Left
			continue
		}
		if ratio, valid := pricingNumber(binary.Left); valid {
			scale *= ratio
			node = binary.Right
			continue
		}
		if ident, isIdent := binary.Right.(*ast.IdentifierNode); isIdent && ident.Value == "image_count" && !perImage {
			perImage = true
			node = binary.Left
			continue
		}
		if ident, isIdent := binary.Left.(*ast.IdentifierNode); isIdent && ident.Value == "image_count" && !perImage {
			perImage = true
			node = binary.Right
			continue
		}
		return nil, 0, false, false
	}
	return node, scale, perImage, true
}

func isSinglePricingTerm(node ast.Node) bool {
	binary, ok := node.(*ast.BinaryNode)
	if !ok || binary.Operator != "*" {
		return false
	}
	if ident, ok := binary.Left.(*ast.IdentifierNode); ok && ident.Value != "image_count" {
		return true
	}
	if ident, ok := binary.Right.(*ast.IdentifierNode); ok && ident.Value != "image_count" {
		return true
	}
	_, ok = parseUsageMul(binary)
	return ok
}

func flattenExprBranches(node ast.Node) ([]exprBranch, bool) {
	cond, isCond := node.(*ast.ConditionalNode)
	if !isCond {
		return []exprBranch{{
			condition: "全部请求",
			leaf:      node,
		}}, true
	}

	// 1. Time-based conditional (preserves existing time_tier keys & formatting).
	if schedule := pricingTimeSchedule(cond.Cond); schedule != "" {
		// Time schedule supports two leaf branches.
		if _, leftNested := cond.Exp1.(*ast.ConditionalNode); leftNested {
			return nil, false
		}
		if _, rightNested := cond.Exp2.(*ast.ConditionalNode); rightNested {
			return nil, false
		}
		return []exprBranch{
			{
				keySuffix: "time_tier=0",
				condition: schedule,
				note:      "按结算时所在时段计费",
				leaf:      cond.Exp1,
			},
			{
				keySuffix: "time_tier=1",
				condition: "除「" + schedule + "」以外的时段",
				note:      "按结算时所在时段计费",
				leaf:      cond.Exp2,
			},
		}, true
	}

	// 2. Context length (`len`) conditional tree.
	if branches, ok := flattenLenBranches(node, nil); ok {
		return branches, true
	}

	// 3. Task usage enum/bool (`u(...)`) conditional tree.
	if branches, ok := flattenEnumBranches(node, nil); ok {
		return branches, true
	}

	return nil, false
}

func flattenLenBranches(node ast.Node, inherited []lenConstraint) ([]exprBranch, bool) {
	cond, isCond := node.(*ast.ConditionalNode)
	if !isCond {
		if len(inherited) == 0 {
			return nil, false
		}
		key, label := formatLenConstraints(inherited)
		return []exprBranch{{
			keySuffix: key,
			condition: label,
			note:      "按完整输入上下文长度分档",
			leaf:      node,
		}}, true
	}

	pos, neg, ok := parseLenCondition(cond.Cond)
	if !ok {
		return nil, false
	}
	leftInherited := mergeLenConstraints(inherited, pos)
	leftBranches, ok := flattenLenBranches(cond.Exp1, leftInherited)
	if !ok {
		return nil, false
	}
	rightInherited := mergeLenConstraints(inherited, neg)
	rightBranches, ok := flattenLenBranches(cond.Exp2, rightInherited)
	if !ok {
		return nil, false
	}
	return append(leftBranches, rightBranches...), true
}

func parseLenCondition(node ast.Node) (pos []lenConstraint, neg []lenConstraint, ok bool) {
	binary, isBinary := node.(*ast.BinaryNode)
	if !isBinary {
		return nil, nil, false
	}
	if binary.Operator == "&&" || binary.Operator == "and" {
		p1, _, ok1 := parseLenCondition(binary.Left)
		p2, _, ok2 := parseLenCondition(binary.Right)
		if !ok1 || !ok2 {
			return nil, nil, false
		}
		// Negation of a conjunction is a disjunction; for chained else branches we
		// only need exact negation for single-clause conditions.
		return append(p1, p2...), nil, true
	}

	op := binary.Operator
	var val float64
	if ident, ok := binary.Left.(*ast.IdentifierNode); ok && ident.Value == "len" {
		num, valid := pricingNumber(binary.Right)
		if !valid {
			return nil, nil, false
		}
		val = num
	} else if ident, ok := binary.Right.(*ast.IdentifierNode); ok && ident.Value == "len" {
		num, valid := pricingNumber(binary.Left)
		if !valid {
			return nil, nil, false
		}
		val = num
		op = flipComparisonOp(op)
	} else {
		return nil, nil, false
	}

	negOp := negateComparisonOp(op)
	if negOp == "" {
		return nil, nil, false
	}
	return []lenConstraint{{op: op, value: val}}, []lenConstraint{{op: negOp, value: val}}, true
}

func flipComparisonOp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	default:
		return ""
	}
}

func negateComparisonOp(op string) string {
	switch op {
	case "<":
		return ">="
	case "<=":
		return ">"
	case ">":
		return "<="
	case ">=":
		return "<"
	default:
		return ""
	}
}

func mergeLenConstraints(existing, added []lenConstraint) []lenConstraint {
	if len(added) == 0 {
		out := make([]lenConstraint, len(existing))
		copy(out, existing)
		return out
	}
	combined := make([]lenConstraint, 0, len(existing)+len(added))
	combined = append(combined, existing...)
	combined = append(combined, added...)

	// Tighten to at most one lower bound and one upper bound when possible.
	var lower *lenConstraint
	var upper *lenConstraint
	for i := range combined {
		c := combined[i]
		switch c.op {
		case ">", ">=":
			if lower == nil || c.value > lower.value || (c.value == lower.value && c.op == ">") {
				copyC := c
				lower = &copyC
			}
		case "<", "<=":
			if upper == nil || c.value < upper.value || (c.value == upper.value && c.op == "<") {
				copyC := c
				upper = &copyC
			}
		}
	}
	result := make([]lenConstraint, 0, 2)
	if lower != nil {
		result = append(result, *lower)
	}
	if upper != nil {
		result = append(result, *upper)
	}
	return result
}

func formatLenConstraints(constraints []lenConstraint) (key string, label string) {
	if len(constraints) == 0 {
		return "len_else", "其他上下文长度"
	}
	keyParts := make([]string, 0, len(constraints))
	labelParts := make([]string, 0, len(constraints))
	for _, c := range constraints {
		keyParts = append(keyParts, "len"+c.op+strconv.FormatFloat(c.value, 'f', -1, 64))
		symbol := c.op
		switch c.op {
		case "<=":
			symbol = "≤"
		case ">=":
			symbol = "≥"
		}
		labelParts = append(labelParts, symbol+" "+formatTokenThreshold(c.value))
	}
	return strings.Join(keyParts, "&"), "输入上下文 " + strings.Join(labelParts, " 且 ")
}

func formatTokenThreshold(value float64) string {
	if value >= 1_000_000 && math.Mod(value, 1_000_000) == 0 {
		return fmt.Sprintf("%.0fM", value/1_000_000)
	}
	if value >= 1_000 && math.Mod(value, 1_000) == 0 {
		return fmt.Sprintf("%.0fK", value/1_000)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func flattenEnumBranches(node ast.Node, inherited []enumConstraint) ([]exprBranch, bool) {
	cond, isCond := node.(*ast.ConditionalNode)
	if !isCond {
		key, label := formatEnumConstraints(inherited)
		return []exprBranch{{
			keySuffix: key,
			condition: label,
			leaf:      node,
		}}, true
	}
	pos, neg, ok := parseEnumCondition(cond.Cond)
	if !ok {
		return nil, false
	}
	leftBranches, ok := flattenEnumBranches(cond.Exp1, append(slices.Clone(inherited), pos...))
	if !ok {
		return nil, false
	}
	rightBranches, ok := flattenEnumBranches(cond.Exp2, append(slices.Clone(inherited), neg...))
	if !ok {
		return nil, false
	}
	return append(leftBranches, rightBranches...), true
}

func parseEnumCondition(node ast.Node) (pos []enumConstraint, neg []enumConstraint, ok bool) {
	binary, isBinary := node.(*ast.BinaryNode)
	if !isBinary {
		return nil, nil, false
	}
	if binary.Operator == "&&" || binary.Operator == "and" {
		p1, _, ok1 := parseEnumCondition(binary.Left)
		p2, _, ok2 := parseEnumCondition(binary.Right)
		if !ok1 || !ok2 {
			return nil, nil, false
		}
		return append(p1, p2...), nil, true
	}
	if binary.Operator != "==" && binary.Operator != "!=" {
		return nil, nil, false
	}

	key, val, isBool, matched := extractUsageComparison(binary.Left, binary.Right)
	if !matched {
		key, val, isBool, matched = extractUsageComparison(binary.Right, binary.Left)
	}
	if !matched {
		return nil, nil, false
	}
	negated := binary.Operator == "!="
	posC := enumConstraint{key: key, value: val, negated: negated}
	var negC enumConstraint
	if isBool {
		flipped := "false"
		if val == "false" {
			flipped = "true"
		}
		negC = enumConstraint{key: key, value: flipped, negated: negated}
	} else {
		negC = enumConstraint{key: key, value: val, negated: !negated}
	}
	return []enumConstraint{posC}, []enumConstraint{negC}, true
}

func extractUsageComparison(callSide, litSide ast.Node) (key string, val string, isBool bool, ok bool) {
	call, isCall := callSide.(*ast.CallNode)
	if !isCall || call.Callee.String() != "u" || len(call.Arguments) != 1 {
		return "", "", false, false
	}
	keyNode, isStr := call.Arguments[0].(*ast.StringNode)
	if !isStr || strings.TrimSpace(keyNode.Value) == "" {
		return "", "", false, false
	}
	switch lit := litSide.(type) {
	case *ast.StringNode:
		return keyNode.Value, lit.Value, false, true
	case *ast.BoolNode:
		return keyNode.Value, strconv.FormatBool(lit.Value), true, true
	case *ast.IntegerNode:
		return keyNode.Value, strconv.FormatInt(int64(lit.Value), 10), false, true
	default:
		return "", "", false, false
	}
}

func formatEnumConstraints(constraints []enumConstraint) (key string, label string) {
	positives := make([]enumConstraint, 0, len(constraints))
	for _, c := range constraints {
		if !c.negated {
			positives = append(positives, c)
		}
	}
	if len(positives) == 0 {
		return "default", "其他参数"
	}
	slices.SortFunc(positives, func(a, b enumConstraint) int {
		if a.key != b.key {
			return strings.Compare(a.key, b.key)
		}
		return strings.Compare(a.value, b.value)
	})
	keyParts := make([]string, 0, len(positives))
	labelParts := make([]string, 0, len(positives))
	for _, c := range positives {
		keyParts = append(keyParts, strings.ToLower(strings.TrimSpace(c.key))+"="+strings.ToLower(strings.TrimSpace(c.value)))
		labelParts = append(labelParts, fmt.Sprintf("%s = %s", c.key, c.value))
	}
	return strings.Join(keyParts, ","), strings.Join(labelParts, "；")
}

func extractLeafPricingItems(
	branch exprBranch,
	scale float64,
	perImage bool,
	usageSchema map[string]jsplugin.UsageFieldSchema,
) ([]PricingDisplayItem, bool) {
	leaf := branch.leaf
	leafScale := scale
	leafPerImage := perImage

	// Allow leaf-level multiplication like `tier("image", fixed(0.04)) * image_count`
	// or `tier("base", ...) * 0.5`.
	if unwrapped, mult, img, ok := unwrapOuterMultipliers(leaf); ok {
		leaf = unwrapped
		leafScale *= mult
		leafPerImage = leafPerImage || img
	}

	tierName := ""
	if call, ok := leaf.(*ast.CallNode); ok && call.Callee.String() == "tier" && len(call.Arguments) == 2 {
		nameNode, ok := call.Arguments[0].(*ast.StringNode)
		if !ok {
			return nil, false
		}
		tierName = nameNode.Value
		leaf = call.Arguments[1]
	}

	labelPrefix := formatTierLabelPrefix(tierName, branch.keySuffix)

	// Case 1: Fixed per-request or per-image price: `fixed(amount)`.
	if fixedCall, ok := leaf.(*ast.CallNode); ok && fixedCall.Callee.String() == "fixed" && len(fixedCall.Arguments) == 1 {
		amount, valid := pricingNumber(fixedCall.Arguments[0])
		if !valid {
			return nil, false
		}
		total := amount * leafScale
		if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
			return nil, false
		}
		baseKey, baseLabel, unit := "task:request", "模型调用", "request"
		if leafPerImage {
			baseKey, baseLabel, unit = "task:image", "图片生成", "image"
		}
		key := appendKeySuffix(baseKey, branch.keySuffix)
		label := joinTierItemLabel(labelPrefix, baseLabel)
		return []PricingDisplayItem{
			pricingAmountItem(key, label, unit, branch.condition, branch.note, total),
		}, true
	}

	// Case 2: Task usage expression (`u("...")`).
	if containsUsageCall(leaf) {
		if leafPerImage {
			return nil, false
		}
		return extractUsageLeafItems(leaf, branch, labelPrefix, leafScale, usageSchema)
	}

	// Case 3: Token pricing expression (`p * 3 + c * 15 + ...`).
	if leafPerImage {
		return nil, false
	}
	rates := make(map[string]float64)
	if !collectPricingTokenRates(leaf, rates) {
		return nil, false
	}
	items := make([]PricingDisplayItem, 0, len(rates))
	for _, dim := range tokenDimensions {
		rate, exists := rates[dim.variable]
		if !exists {
			continue
		}
		amount := rate * leafScale
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, false
		}
		key := appendKeySuffix("token:"+dim.key, branch.keySuffix)
		label := joinTierItemLabel(labelPrefix, dim.label)
		items = append(items, pricingAmountItem(key, label, "million_tokens", branch.condition, branch.note, amount))
		delete(rates, dim.variable)
	}
	if len(rates) > 0 {
		// Reject unknown variables such as `len * 3`.
		return nil, false
	}
	return items, len(items) > 0
}

type usageTerm struct {
	key        string
	unitPrice  float64
	perMillion bool
	roundUp    bool
}

func extractUsageLeafItems(
	leaf ast.Node,
	branch exprBranch,
	labelPrefix string,
	scale float64,
	usageSchema map[string]jsplugin.UsageFieldSchema,
) ([]PricingDisplayItem, bool) {
	var baseCost float64
	hasBaseCost := false
	terms := make([]usageTerm, 0, 3)

	var collect func(ast.Node) bool
	collect = func(n ast.Node) bool {
		if binary, ok := n.(*ast.BinaryNode); ok && binary.Operator == "+" {
			return collect(binary.Left) && collect(binary.Right)
		}
		if num, ok := pricingNumber(n); ok {
			baseCost += num
			hasBaseCost = true
			return true
		}
		if term, ok := parseUsageTerm(n); ok {
			terms = append(terms, term)
			return true
		}
		return false
	}
	if !collect(leaf) || (len(terms) == 0 && !hasBaseCost) {
		return nil, false
	}

	items := make([]PricingDisplayItem, 0, len(terms)+1)
	if hasBaseCost {
		amount := baseCost * scale
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, false
		}
		items = append(items, pricingAmountItem(
			appendKeySuffix("task:base", branch.keySuffix),
			joinTierItemLabel(labelPrefix, "基础费用"),
			"request", branch.condition, branch.note, amount,
		))
	}

	// Merge duplicate usage terms only when they measure the same quantity.
	type usageKey struct {
		field   string
		roundUp bool
	}
	merged := make([]usageTerm, 0, len(terms))
	indexByKey := make(map[usageKey]int, len(terms))
	for _, term := range terms {
		key := usageKey{field: term.key, roundUp: term.roundUp}
		if idx, exists := indexByKey[key]; exists {
			if merged[idx].perMillion != term.perMillion {
				return nil, false
			}
			merged[idx].unitPrice += term.unitPrice
			continue
		}
		indexByKey[key] = len(merged)
		merged = append(merged, term)
	}

	for _, term := range merged {
		amount := term.unitPrice * scale
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, false
		}
		unit, baseLabel := describeUsageKey(term.key, term.perMillion, usageSchema)
		key := "task:usage:" + strings.ToLower(strings.TrimSpace(term.key))
		note := branch.note
		if term.roundUp {
			if unit != "second" {
				return nil, false
			}
			key += ":round_up"
			if note != "" {
				note += "。"
			}
			note += "不足一秒的部分按一秒计"
		}
		items = append(items, pricingAmountItem(
			appendKeySuffix(key, branch.keySuffix), joinTierItemLabel(labelPrefix, baseLabel), unit, branch.condition, note, amount,
		))
	}
	return items, len(items) > 0
}

func parseUsageTerm(node ast.Node) (usageTerm, bool) {
	// Support `u("tokens") * 9.8 / 1000000`
	if div, ok := node.(*ast.BinaryNode); ok && div.Operator == "/" {
		divisor, valid := pricingNumber(div.Right)
		if !valid || divisor != 1_000_000 {
			return usageTerm{}, false
		}
		inner, ok := parseUsageMul(div.Left)
		if !ok {
			return usageTerm{}, false
		}
		inner.perMillion = true
		return inner, true
	}
	return parseUsageMul(node)
}

func parseUsageMul(node ast.Node) (usageTerm, bool) {
	binary, ok := node.(*ast.BinaryNode)
	if !ok || binary.Operator != "*" {
		return usageTerm{}, false
	}
	if key, roundUp, ok := parseUsageOperand(binary.Left); ok {
		if price, valid := pricingNumber(binary.Right); valid {
			return usageTerm{key: key, unitPrice: price, roundUp: roundUp}, true
		}
	}
	if key, roundUp, ok := parseUsageOperand(binary.Right); ok {
		if price, valid := pricingNumber(binary.Left); valid {
			return usageTerm{key: key, unitPrice: price, roundUp: roundUp}, true
		}
	}
	return usageTerm{}, false
}

func parseUsageOperand(node ast.Node) (key string, roundUp bool, ok bool) {
	if builtin, isBuiltin := node.(*ast.BuiltinNode); isBuiltin {
		if builtin.Name != "ceil" || len(builtin.Arguments) != 1 {
			return "", false, false
		}
		node, roundUp = builtin.Arguments[0], true
	}
	call, ok := node.(*ast.CallNode)
	if !ok || call.Callee.String() != "u" || len(call.Arguments) != 1 {
		return "", false, false
	}
	str, ok := call.Arguments[0].(*ast.StringNode)
	if !ok || strings.TrimSpace(str.Value) == "" {
		return "", false, false
	}
	return str.Value, roundUp, true
}

func containsUsageCall(node ast.Node) bool {
	return ast.Find(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallNode)
		return ok && call.Callee.String() == "u"
	}) != nil
}

func describeUsageKey(key string, perMillion bool, schema map[string]jsplugin.UsageFieldSchema) (unit string, label string) {
	lower := strings.ToLower(strings.TrimSpace(key))
	if perMillion {
		unit = "million_tokens"
	} else if field, ok := schema[key]; ok {
		switch field.Unit {
		case "second":
			unit = "second"
		case "count":
			if strings.Contains(lower, "image") {
				unit = "image"
			} else {
				unit = "item"
			}
		case "credit":
			unit = "item"
		default:
			unit = "item"
		}
	} else {
		switch {
		case lower == "seconds" || lower == "duration" || strings.HasSuffix(lower, "_seconds"):
			unit = "second"
		case lower == "image_count" || lower == "images":
			unit = "image"
		default:
			unit = "item"
		}
	}

	switch lower {
	case "seconds", "duration":
		label = "视频时长"
	case "image_count", "images":
		label = "图片生成"
	case "tokens":
		label = "任务 Token"
	case "units", "credits":
		label = "资源点"
	default:
		label = key
	}
	return unit, label
}

func formatTierLabelPrefix(tierName string, keySuffix string) string {
	if keySuffix == "" {
		return ""
	}
	switch strings.TrimSpace(tierName) {
	case "":
		return ""
	case "peak":
		return "高峰"
	case "off_peak":
		return "空闲"
	case "standard":
		return "标准"
	case "long_context", "long":
		return "长上下文"
	case "short":
		return "短上下文"
	case "base":
		return ""
	default:
		return strings.TrimSpace(tierName)
	}
}

func joinTierItemLabel(prefix, label string) string {
	if prefix == "" {
		return label
	}
	return prefix + " · " + label
}

func appendKeySuffix(baseKey, suffix string) string {
	if suffix == "" {
		return baseKey
	}
	return baseKey + ":" + suffix
}

// currencyToUSDScale converts an amount in currency to gateway base ledger units.
func currencyToUSDScale(currency string) (float64, bool) {
	return billing_setting.CurrencyToBaseUnitScale(currency)
}

// platformEffectiveExpr constructs an equivalent billingexpr string for a
// model's platform pricing regardless of whether it uses tiered_expr or legacy
// ModelRatio/ModelPrice.
func platformEffectiveExpr(pricing Pricing) string {
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		return strings.TrimSpace(pricing.BillingExpr)
	}
	if pricing.QuotaType == 1 {
		return fmt.Sprintf(`tier("request", fixed(%s))`, strconv.FormatFloat(pricing.ModelPrice, 'f', -1, 64))
	}
	inputPrice := pricing.ModelRatio * 2
	terms := []string{
		fmt.Sprintf("p * %s", strconv.FormatFloat(inputPrice, 'f', -1, 64)),
		fmt.Sprintf("c * %s", strconv.FormatFloat(inputPrice*pricing.CompletionRatio, 'f', -1, 64)),
	}
	optional := []struct {
		variable string
		ratio    *float64
	}{
		{"cr", pricing.CacheRatio},
		{"cc", pricing.CreateCacheRatio},
		{"img", pricing.ImageRatio},
		{"ai", pricing.AudioRatio},
		{"ao", pricing.AudioCompletionRatio},
	}
	for _, opt := range optional {
		if opt.ratio == nil {
			continue
		}
		terms = append(terms, fmt.Sprintf("%s * %s", opt.variable, strconv.FormatFloat(inputPrice**opt.ratio, 'f', -1, 64)))
	}
	return fmt.Sprintf(`tier("base", %s)`, strings.Join(terms, " + "))
}

// compareExpressionsByProbes evaluates two billing expressions across
// deterministic positive vectors and computes the observed multiplier range
// relative to official pricing (1 = 100%, 0.95 = 95%).
func compareExpressionsByProbes(
	ourExpr string,
	ourScale float64,
	officialExpr string,
	officialScale float64,
) (*PricingOfficialDiscount, float64) {
	if strings.TrimSpace(ourExpr) == "" || strings.TrimSpace(officialExpr) == "" {
		return nil, 0
	}
	if _, err := billingexpr.CompileFromCache(ourExpr); err != nil {
		return nil, 0
	}
	if _, err := billingexpr.CompileFromCache(officialExpr); err != nil {
		return nil, 0
	}

	ourUsesUsage := len(billingexpr.UsedUsageKeys(ourExpr)) > 0 || billingexpr.UsedVars(ourExpr)["u"]
	offUsesUsage := len(billingexpr.UsedUsageKeys(officialExpr)) > 0 || billingexpr.UsedVars(officialExpr)["u"]
	if ourUsesUsage != offUsesUsage {
		return nil, 0
	}

	minRate := math.Inf(1)
	maxRate := 0.0
	samples := 0

	record := func(ourVal, offVal float64) {
		if math.IsNaN(ourVal) || math.IsInf(ourVal, 0) || math.IsNaN(offVal) || math.IsInf(offVal, 0) {
			return
		}
		ourUSD := ourVal * ourScale
		offUSD := offVal * officialScale
		if offUSD <= 0 || ourUSD <= 0 {
			return
		}
		rate := ourUSD / offUSD
		if rate < minRate {
			minRate = rate
		}
		if rate > maxRate {
			maxRate = rate
		}
		samples++
	}

	if ourUsesUsage {
		vectors := buildUsageComparisonProbeVectors(ourExpr, officialExpr)
		for _, usage := range vectors {
			req := billingexpr.RequestInput{Usage: usage}
			ourVal, _, err1 := billingexpr.RunExprWithRequest(ourExpr, billingexpr.TokenParams{}, req)
			offVal, _, err2 := billingexpr.RunExprWithRequest(officialExpr, billingexpr.TokenParams{}, req)
			if err1 == nil && err2 == nil {
				record(ourVal, offVal)
			}
		}
	} else {
		ourVars := billingexpr.UsedVars(ourExpr)
		offVars := billingexpr.UsedVars(officialExpr)
		rawVectors := []tokenComparisonRawProbe{
			{totalP: 1000, totalC: 0},
			{totalP: 0, totalC: 1000},
			{totalP: 1000, totalC: 1000},
			{totalP: 1000, totalC: 500, cr: 400},
			{totalP: 1000, totalC: 500, cr: 300, cc: 200},
			{totalP: 1000, totalC: 500, cr: 200, cc: 100, cc12h: 100},
			{totalP: 1000, totalC: 500, cr: 200, cc: 100, cc1h: 100, claudeSemantic: true},
			{totalP: 1200, totalC: 600, img: 300, ai: 100, imgO: 200, ao: 100},
			{totalP: 250000, totalC: 50000, cr: 100000},
			{totalP: 600000, totalC: 50000, cr: 100000},
		}
		for _, raw := range rawVectors {
			ourParams := normalizeComparisonTokenProbe(raw, ourVars)
			offParams := normalizeComparisonTokenProbe(raw, offVars)
			ourVal, _, err1 := billingexpr.RunExprWithRequest(ourExpr, ourParams, billingexpr.RequestInput{})
			offVal, _, err2 := billingexpr.RunExprWithRequest(officialExpr, offParams, billingexpr.RequestInput{})
			if err1 == nil && err2 == nil {
				record(ourVal, offVal)
			}
		}
	}

	if samples == 0 || math.IsInf(minRate, 1) {
		return nil, 0
	}
	return &PricingOfficialDiscount{
		Editable: maxRate-minRate < 0.00001,
		BaseMin:  formatOfficialDiscount(minRate),
		BaseMax:  formatOfficialDiscount(maxRate),
	}, minRate
}

type tokenComparisonRawProbe struct {
	totalP         float64
	totalC         float64
	cr             float64
	cc             float64
	cc1h           float64
	cc12h          float64
	img            float64
	imgO           float64
	ai             float64
	ao             float64
	claudeSemantic bool
}

func normalizeComparisonTokenProbe(raw tokenComparisonRawProbe, usedVars map[string]bool) billingexpr.TokenParams {
	const (
		claude1hMultiplier  = 6.0 / 3.75
		openai12hMultiplier = 2.0
	)
	p := raw.totalP
	c := raw.totalC
	cr := raw.cr
	cc := raw.cc
	cc1h := raw.cc1h
	cc12h := raw.cc12h
	img := raw.img
	imgO := raw.imgO
	ai := raw.ai
	ao := raw.ao
	inputLen := p

	if raw.claudeSemantic {
		textP := max(0, p-cr-cc-cc1h)
		p = textP
		inputLen = textP + cr + cc + cc1h
		if !usedVars["cr"] {
			p += cr
		}
		if !usedVars["cc1h"] {
			cc += cc1h * claude1hMultiplier
			cc1h = 0
		}
		if !usedVars["cc"] {
			p += cc
			cc = 0
		}
	} else {
		if usedVars["cr"] {
			p -= cr
		}
		ccTokens := cc
		if usedVars["cc12h"] {
			p -= cc12h
		} else {
			ccTokens += cc12h
			cc += cc12h * openai12hMultiplier
			cc12h = 0
		}
		if usedVars["cc"] {
			p -= ccTokens
		} else {
			p += cc - ccTokens
			cc = 0
		}
		if usedVars["cc1h"] {
			p -= cc1h
		}
		if usedVars["img"] {
			p -= img
		}
		if usedVars["ai"] {
			p -= ai
		}
	}
	if usedVars["img_o"] {
		c -= imgO
	}
	if usedVars["ao"] {
		c -= ao
	}
	if !usedVars["cr"] {
		cr = 0
	}
	if !usedVars["img"] {
		img = 0
	}
	if !usedVars["ai"] {
		ai = 0
	}
	if !usedVars["img_o"] {
		imgO = 0
	}
	if !usedVars["ao"] {
		ao = 0
	}
	return billingexpr.TokenParams{
		P:     max(0, p),
		C:     max(0, c),
		Len:   inputLen,
		CR:    cr,
		CC:    cc,
		CC1h:  cc1h,
		CC12h: cc12h,
		Img:   img,
		ImgO:  imgO,
		AI:    ai,
		AO:    ao,
	}
}

type exprUsageProbeHintCollector struct {
	enumValues map[string][]string
	boolKeys   map[string]bool
}

func (c *exprUsageProbeHintCollector) Visit(node *ast.Node) {
	binary, ok := (*node).(*ast.BinaryNode)
	if !ok || (binary.Operator != "==" && binary.Operator != "!=") {
		return
	}
	inspect := func(callSide, litSide ast.Node) {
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
			if !slices.Contains(c.enumValues[keyNode.Value], lit.Value) {
				c.enumValues[keyNode.Value] = append(c.enumValues[keyNode.Value], lit.Value)
			}
		case *ast.BoolNode:
			c.boolKeys[keyNode.Value] = true
		}
	}
	inspect(binary.Left, binary.Right)
	inspect(binary.Right, binary.Left)
}

func buildUsageComparisonProbeVectors(ourExpr, officialExpr string) []map[string]any {
	usageKeys := make(map[string]bool)
	for k := range billingexpr.UsedUsageKeys(ourExpr) {
		usageKeys[k] = true
	}
	for k := range billingexpr.UsedUsageKeys(officialExpr) {
		usageKeys[k] = true
	}
	if len(usageKeys) == 0 {
		return []map[string]any{{}}
	}
	collector := &exprUsageProbeHintCollector{
		enumValues: make(map[string][]string),
		boolKeys:   make(map[string]bool),
	}
	for _, rawExpr := range []string{ourExpr, officialExpr} {
		_, body := billingexpr.ParseExprVersion(rawExpr)
		if tree, err := parser.Parse(body); err == nil {
			ast.Walk(&tree.Node, collector)
		}
	}

	keys := make([]string, 0, len(usageKeys))
	for k := range usageKeys {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	type dim struct {
		key    string
		values []any
	}
	dims := make([]dim, 0, len(keys))
	for _, k := range keys {
		if enums := collector.enumValues[k]; len(enums) > 0 {
			vals := make([]any, 0, len(enums)+1)
			for _, v := range enums {
				vals = append(vals, v)
			}
			vals = append(vals, "")
			dims = append(dims, dim{key: k, values: vals})
			continue
		}
		if collector.boolKeys[k] {
			dims = append(dims, dim{key: k, values: []any{false, true}})
			continue
		}
		dims = append(dims, dim{key: k, values: []any{float64(1), float64(5), float64(100000)}})
	}

	const maxProbes = 64
	out := make([]map[string]any, 0, maxProbes)
	var walk func(idx int, cur map[string]any)
	walk = func(idx int, cur map[string]any) {
		if len(out) >= maxProbes {
			return
		}
		if idx == len(dims) {
			cp := make(map[string]any, len(cur))
			for k, v := range cur {
				cp[k] = v
			}
			out = append(out, cp)
			return
		}
		for _, val := range dims[idx].values {
			cur[dims[idx].key] = val
			walk(idx+1, cur)
		}
		delete(cur, dims[idx].key)
	}
	walk(0, make(map[string]any, len(dims)))
	return out
}

// PreviewBillingExpression validates a draft billing expression, extracts its
// structured display items (in USD), and optionally compares it against the
// model's platform pricing, official pricing, or an explicit expression.
func PreviewBillingExpression(req BillingExprPreviewRequest) BillingExprPreviewResult {
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "USD"
	}
	res := BillingExprPreviewResult{
		Currency:        currency,
		USDExchangeRate: operation_setting.USDExchangeRate,
	}
	if currency != "USD" && currency != "CNY" {
		res.Error = fmt.Sprintf("currency must be USD or CNY, got %q", req.Currency)
		return res
	}
	exprStr := strings.TrimSpace(req.BillingExpr)
	if exprStr == "" {
		res.Error = "billing expression is required"
		return res
	}
	if err := billing_setting.SmokeTestAnyBillingExpr(req.ModelName, exprStr); err != nil {
		res.Error = err.Error()
		return res
	}
	usdScale, ok := currencyToUSDScale(currency)
	if !ok {
		res.Error = "USD exchange rate is not configured"
		return res
	}

	var modelPricing *Pricing
	var usageSchema map[string]jsplugin.UsageFieldSchema
	if name := strings.TrimSpace(req.ModelName); name != "" {
		for _, p := range GetPricing() {
			if p.ModelName == name {
				copyP := p
				modelPricing = &copyP
				usageSchema = p.BillingUsageSchema
				break
			}
		}
	}

	items := extractExprPricingItems(exprStr, usdScale, usageSchema)
	if len(items) == 0 {
		res.IsDynamicFallback = true
		items = []PricingDisplayItem{{
			Key: "dynamic", Item: "动态计费", Unit: "dynamic",
			Condition: "按请求内容、参数与实际用量", Note: "以实际账单为准",
		}}
	}
	res.Valid = true
	res.Items = items

	switch strings.ToLower(strings.TrimSpace(req.CompareTarget)) {
	case "platform":
		// Draft is official pricing; compare platform (our) vs draft (official).
		if modelPricing != nil {
			platformDisplay := buildPlatformDisplayItems(*modelPricing, 1)
			attachOfficialItemsFromExpr(platformDisplay, exprStr, usdScale, usageSchema)
			res.ComparisonItems = platformDisplay
			res.Comparison = summarizeDisplayComparison(platformDisplay, platformEffectiveExpr(*modelPricing), platformExprBaseUnitScale(*modelPricing), exprStr, usdScale)
		}
	case "official":
		// Draft is upstream cost; compare draft (our cost) vs stored official pricing.
		if official, exists := billing_setting.GetOfficialPricing(strings.TrimSpace(req.ModelName)); exists {
			if offScale, ok := currencyToUSDScale(official.Currency); ok {
				compared := slices.Clone(items)
				attachOfficialItemsFromExpr(compared, official.BillingExpr, offScale, usageSchema)
				res.ComparisonItems = compared
				res.Comparison = summarizeDisplayComparison(compared, exprStr, usdScale, official.BillingExpr, offScale)
			}
		}
	case "expr":
		// Compare draft (our) vs explicit compare_expr (baseline).
		if strings.TrimSpace(req.CompareExpr) != "" {
			cmpCurrency := strings.ToUpper(strings.TrimSpace(req.CompareCurrency))
			if cmpCurrency == "" {
				cmpCurrency = "USD"
			}
			if cmpScale, ok := currencyToUSDScale(cmpCurrency); ok {
				compared := slices.Clone(items)
				attachOfficialItemsFromExpr(compared, req.CompareExpr, cmpScale, usageSchema)
				res.ComparisonItems = compared
				res.Comparison = summarizeDisplayComparison(compared, exprStr, usdScale, req.CompareExpr, cmpScale)
			}
		}
	}

	return res
}

func summarizeDisplayComparison(
	items []PricingDisplayItem,
	ourExpr string,
	ourScale float64,
	officialExpr string,
	officialScale float64,
) *BillingExprDiscountSummary {
	minRate := math.Inf(1)
	maxRate := 0.0
	complete := len(items) > 0
	for _, item := range items {
		if item.OurAmountUSD == nil || *item.OurAmountUSD <= 0 || item.OfficialAmountUSD == nil || *item.OfficialAmountUSD <= 0 {
			complete = false
			continue
		}
		rate := *item.OurAmountUSD / *item.OfficialAmountUSD
		if rate < minRate {
			minRate = rate
		}
		if rate > maxRate {
			maxRate = rate
		}
	}
	if !math.IsInf(minRate, 1) {
		return &BillingExprDiscountSummary{
			Matched:     true,
			Complete:    complete,
			Uniform:     complete && maxRate-minRate < 0.000001,
			MinDiscount: formatOfficialDiscount(minRate),
			MaxDiscount: formatOfficialDiscount(maxRate),
			Method:      "items",
		}
	}

	if ref, _ := compareExpressionsByProbes(ourExpr, ourScale, officialExpr, officialScale); ref != nil {
		return &BillingExprDiscountSummary{
			Matched:     true,
			Complete:    ref.Editable,
			Uniform:     ref.Editable,
			MinDiscount: ref.BaseMin,
			MaxDiscount: ref.BaseMax,
			Method:      "probe",
		}
	}
	return &BillingExprDiscountSummary{Matched: false}
}
