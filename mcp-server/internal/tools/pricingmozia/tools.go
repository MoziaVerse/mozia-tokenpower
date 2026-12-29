package pricingmozia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

const (
	GroupScopeAll            = "all_groups"
	priceBookCacheDomain     = "mozia_pricebook"
	priceBookCacheKeyList    = "mozia_pricebook:list"
	minNormalDiscount        = 0.05
	maxNormalDiscount        = 2.0
	humanApprovalBatchThresh = 30
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		priceBookListTool(),
		priceBookBindingsGetTool(),
		effectivePricePreviewTool(),
		priceBookUpsertTool(),
		priceBookItemsBatchUpsertTool(),
		priceBookItemDeleteTool(),
		userPricingSetTool(),
		modelPricingBatchUpdateTool(),
	}
}

type priceBookItemDTO struct {
	ID               int64   `json:"id,omitempty"`
	PriceBookID      int64   `json:"price_book_id"`
	GroupName        string  `json:"group_name"`
	ModelName        string  `json:"model_name"`
	Mode             string  `json:"mode"`
	OfficialDiscount float64 `json:"official_discount"`
	Currency         string  `json:"currency"`
	CustomExpr       string  `json:"custom_expr,omitempty"`
	Note             string  `json:"note,omitempty"`
}

type priceBookDTO struct {
	ID                      int64              `json:"id"`
	Code                    string             `json:"code"`
	Name                    string             `json:"name"`
	Kind                    string             `json:"kind"`
	IsDefault               bool               `json:"is_default"`
	DefaultOfficialDiscount float64            `json:"default_official_discount"`
	Description             string             `json:"description,omitempty"`
	Enabled                 bool               `json:"enabled"`
	BoundUsers              int                `json:"bound_users"`
	Items                   []priceBookItemDTO `json:"items"`
}

func loadPriceBooks(ctx context.Context, deps tools.Deps, useCache bool) ([]priceBookDTO, error) {
	callerRef := newapi.CallerRefFromContext(ctx)
	if useCache && deps.Cache != nil {
		var cached []priceBookDTO
		if deps.Cache.Get(callerRef, priceBookCacheKeyList, &cached) {
			if deps.Metrics != nil {
				deps.Metrics.CacheEvents.WithLabelValues("hit").Inc()
			}
			return cached, nil
		}
		if deps.Metrics != nil {
			deps.Metrics.CacheEvents.WithLabelValues("miss").Inc()
		}
	}
	var books []priceBookDTO
	if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaPriceBooksList}, &books); err != nil {
		return nil, err
	}
	if useCache && deps.Cache != nil {
		deps.Cache.Set(callerRef, priceBookCacheKeyList, books)
	}
	return books, nil
}

func normalizeGroupScope(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("group_scope is required: pass \"all_groups\" to apply to every group, or pass an exact group name such as \"default\"")
	}
	if trimmed == GroupScopeAll || trimmed == "*" {
		return "", nil
	}
	return trimmed, nil
}

func displayGroupScope(groupName string) string {
	if groupName == "" {
		return GroupScopeAll
	}
	return groupName
}

type priceBookListIn struct {
	PriceBookID  int64  `json:"price_book_id,omitempty" jsonschema:"Optional filter by numeric price book ID."`
	Code         string `json:"code,omitempty" jsonschema:"Optional filter by price book code (e.g. platform_default, ka1)."`
	Model        string `json:"model,omitempty" jsonschema:"Optional model name filter; when set, matching items are included."`
	Group        string `json:"group,omitempty" jsonschema:"Optional group name filter for items."`
	IncludeItems bool   `json:"include_items,omitempty" jsonschema:"Include full item lists (default false to keep responses compact unless model filter is set)."`
}

type priceBookSummary struct {
	ID                      int64              `json:"id"`
	Code                    string             `json:"code"`
	Name                    string             `json:"name"`
	IsDefault               bool               `json:"is_default"`
	DefaultOfficialDiscount float64            `json:"default_official_discount"`
	Description             string             `json:"description,omitempty"`
	Enabled                 bool               `json:"enabled"`
	BoundUsers              int                `json:"bound_users"`
	ItemCount               int                `json:"item_count"`
	Items                   []priceBookItemDTO `json:"items,omitempty"`
}

type priceBookListOut struct {
	PriceBooks []priceBookSummary `json:"price_books"`
}

func priceBookListTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_pricebook_list",
		Toolset:     "pricing_mozia",
		Level:       config.LevelRead,
		Title:       "List Mozia price books",
		Description: "List Mozia price books and optionally filter rules by price_book_id, code, model, or group. Defaults to summary mode (include_items=false) to save context tokens.",
		Routes:      []newapi.Route{newapi.RouteMoziaPriceBooksList},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in priceBookListIn) (priceBookListOut, error) {
		books, err := loadPriceBooks(ctx, deps, true)
		if err != nil {
			return priceBookListOut{}, err
		}
		codeFilter := strings.TrimSpace(in.Code)
		modelFilter := strings.TrimSpace(in.Model)
		groupFilter := strings.TrimSpace(in.Group)
		showItems := in.IncludeItems || modelFilter != "" || groupFilter != ""

		out := make([]priceBookSummary, 0, len(books))
		for _, b := range books {
			if in.PriceBookID > 0 && b.ID != in.PriceBookID {
				continue
			}
			if codeFilter != "" && !strings.EqualFold(b.Code, codeFilter) {
				continue
			}
			s := priceBookSummary{
				ID:                      b.ID,
				Code:                    b.Code,
				Name:                    b.Name,
				IsDefault:               b.IsDefault,
				DefaultOfficialDiscount: b.DefaultOfficialDiscount,
				Description:             b.Description,
				Enabled:                 b.Enabled,
				BoundUsers:              b.BoundUsers,
				ItemCount:               len(b.Items),
			}
			if showItems {
				for _, item := range b.Items {
					if modelFilter != "" && item.ModelName != modelFilter && item.ModelName != "*" {
						continue
					}
					if groupFilter != "" && item.GroupName != groupFilter && !(groupFilter == GroupScopeAll && item.GroupName == "") {
						continue
					}
					s.Items = append(s.Items, item)
				}
			}
			out = append(out, s)
		}
		return priceBookListOut{PriceBooks: out}, nil
	})
}

type bindingsGetIn struct {
	UserID int `json:"user_id,omitempty" jsonschema:"Optional filter by user ID."`
}

type bindingViewDTO struct {
	ID            int64  `json:"id"`
	UserID        int    `json:"user_id"`
	Username      string `json:"username"`
	PriceBookID   int64  `json:"price_book_id"`
	PriceBookCode string `json:"price_book_code"`
	PriceBookName string `json:"price_book_name"`
	Note          string `json:"note,omitempty"`
}

type overrideDTO struct {
	ID               int64   `json:"id,omitempty"`
	UserID           int     `json:"user_id"`
	GroupName        string  `json:"group_name"`
	ModelName        string  `json:"model_name"`
	Source           string  `json:"source"`
	OfficialDiscount float64 `json:"official_discount"`
	ExpiresAt        int64   `json:"expires_at"`
	Note             string  `json:"note,omitempty"`
}

type bindingsGetOut struct {
	Bindings  []bindingViewDTO `json:"bindings"`
	Overrides []overrideDTO    `json:"overrides"`
}

func priceBookBindingsGetTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_pricebook_bindings_get",
		Toolset:     "pricing_mozia",
		Level:       config.LevelRead,
		Title:       "Get user price-book bindings & overrides",
		Description: "Return user-to-price-book bindings and active per-user price overrides in a single call, optionally filtered by user_id.",
		Routes:      []newapi.Route{newapi.RouteMoziaBindingsList, newapi.RouteMoziaOverridesList},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in bindingsGetIn) (bindingsGetOut, error) {
		var bindings []bindingViewDTO
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaBindingsList}, &bindings); err != nil {
			return bindingsGetOut{}, err
		}
		if in.UserID > 0 {
			filtered := make([]bindingViewDTO, 0, 1)
			for _, b := range bindings {
				if b.UserID == in.UserID {
					filtered = append(filtered, b)
				}
			}
			bindings = filtered
		}

		q := url.Values{}
		if in.UserID > 0 {
			q.Set("user_id", strconv.Itoa(in.UserID))
		}
		var overrides []overrideDTO
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaOverridesList, Query: q}, &overrides); err != nil {
			return bindingsGetOut{}, err
		}
		return bindingsGetOut{Bindings: bindings, Overrides: overrides}, nil
	})
}

type effectivePriceIn struct {
	UserID int    `json:"user_id,omitempty" jsonschema:"Target user ID (0 means platform_default price book)."`
	Group  string `json:"group,omitempty" jsonschema:"Group name (default \"default\")."`
	Model  string `json:"model" jsonschema:"Exact model name to evaluate."`
}

type effectivePriceOut struct {
	UserID               int      `json:"user_id"`
	Group                string   `json:"group"`
	Model                string   `json:"model"`
	PriceBookID          int64    `json:"price_book_id"`
	PriceBookCode        string   `json:"price_book_code"`
	PriceBookMatchRule   string   `json:"price_book_match_rule"`
	PriceBookMode        string   `json:"price_book_mode"`
	PriceBookDiscount    float64  `json:"price_book_discount"`
	BestOverrideDiscount *float64 `json:"best_override_discount,omitempty"`
	BestOverrideSource   string   `json:"best_override_source,omitempty"`
	EffectiveDiscount    float64  `json:"effective_discount"`
	EffectiveSource      string   `json:"effective_source"`
	OfficialUSDRate      string   `json:"official_usd_rate,omitempty"`
	HasOfficialBaseline  bool     `json:"has_official_baseline"`
	Notes                []string `json:"notes,omitempty"`
}

func effectivePricePreviewTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_effective_price_preview",
		Toolset:     "pricing_mozia",
		Level:       config.LevelRead,
		Title:       "Resolve effective customer discount & price source",
		Description: "Compute a user's effective Mozia discount for (user_id, group, model) in one call by combining price books, user bindings, active overrides (MIN rule), and official baseline pricing.",
		Routes: []newapi.Route{
			newapi.RouteMoziaPriceBooksList,
			newapi.RouteMoziaBindingsList,
			newapi.RouteMoziaOverridesList,
			newapi.RouteMoziaModelPricingOpts,
		},
		Idempotent: true,
	}, func(ctx context.Context, deps tools.Deps, in effectivePriceIn) (effectivePriceOut, error) {
		modelName := strings.TrimSpace(in.Model)
		if modelName == "" {
			return effectivePriceOut{}, errors.New("model is required")
		}
		group := strings.TrimSpace(in.Group)
		if group == "" {
			group = "default"
		}

		books, err := loadPriceBooks(ctx, deps, true)
		if err != nil {
			return effectivePriceOut{}, err
		}
		var targetBook *priceBookDTO
		for i := range books {
			if books[i].IsDefault {
				targetBook = &books[i]
				break
			}
		}

		var overrides []overrideDTO
		if in.UserID > 0 {
			var bindings []bindingViewDTO
			if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaBindingsList}, &bindings); err == nil {
				for _, b := range bindings {
					if b.UserID == in.UserID {
						for i := range books {
							if books[i].ID == b.PriceBookID && books[i].Enabled {
								targetBook = &books[i]
								break
							}
						}
						break
					}
				}
			}
			q := url.Values{}
			q.Set("user_id", strconv.Itoa(in.UserID))
			_, _ = deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaOverridesList, Query: q}, &overrides)
		}

		if targetBook == nil {
			return effectivePriceOut{}, errors.New("no enabled or default Mozia price book found")
		}

		// Precedence: (group, model) > (group, *) > ("", model) > ("", *) > book default
		matchRank := 99
		matchRule := "book_default"
		mode := "official_discount"
		pbDiscount := targetBook.DefaultOfficialDiscount
		for _, item := range targetBook.Items {
			rank := 99
			desc := ""
			switch {
			case item.GroupName == group && item.ModelName == modelName:
				rank, desc = 1, fmt.Sprintf("exact(group=%s, model=%s)", group, modelName)
			case item.GroupName == group && item.ModelName == "*":
				rank, desc = 2, fmt.Sprintf("group_wildcard(group=%s, model=*)", group)
			case item.GroupName == "" && item.ModelName == modelName:
				rank, desc = 3, fmt.Sprintf("all_groups(model=%s)", modelName)
			case item.GroupName == "" && item.ModelName == "*":
				rank, desc = 4, "all_groups(model=*)"
			}
			if rank < matchRank {
				matchRank = rank
				matchRule = desc
				mode = item.Mode
				pbDiscount = item.OfficialDiscount
			}
		}

		now := time.Now().Unix()
		var bestOverride *float64
		var bestSource string
		for _, ov := range overrides {
			if ov.ExpiresAt > 0 && ov.ExpiresAt <= now {
				continue
			}
			if ov.GroupName != "" && ov.GroupName != group {
				continue
			}
			if ov.ModelName != modelName && ov.ModelName != "*" {
				continue
			}
			if bestOverride == nil || ov.OfficialDiscount < *bestOverride {
				v := ov.OfficialDiscount
				bestOverride = &v
				bestSource = ov.Source
			}
		}

		effDiscount := pbDiscount
		effSource := fmt.Sprintf("price_book:%s(%s)", targetBook.Code, matchRule)
		if mode == "official_discount" && bestOverride != nil && *bestOverride < effDiscount {
			effDiscount = *bestOverride
			effSource = fmt.Sprintf("user_override:%s (MIN beats price_book %.4f)", bestSource, pbDiscount)
		}

		out := effectivePriceOut{
			UserID:               in.UserID,
			Group:                group,
			Model:                modelName,
			PriceBookID:          targetBook.ID,
			PriceBookCode:        targetBook.Code,
			PriceBookMatchRule:   matchRule,
			PriceBookMode:        mode,
			PriceBookDiscount:    pbDiscount,
			BestOverrideDiscount: bestOverride,
			BestOverrideSource:   bestSource,
			EffectiveDiscount:    effDiscount,
			EffectiveSource:      effSource,
		}

		var opts []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaModelPricingOpts}, &opts); err == nil {
			for _, o := range opts {
				if strings.Contains(o.Key, "usd_rate") {
					out.OfficialUSDRate = o.Value
				} else if strings.Contains(o.Key, "official_pricing") {
					var entries map[string]any
					if json.Unmarshal([]byte(o.Value), &entries) == nil {
						_, out.HasOfficialBaseline = entries[modelName]
					}
				}
			}
		}
		if mode == "custom_expr" {
			out.Notes = append(out.Notes, "matched rule uses custom_expr mode; official_discount does not apply")
		}
		return out, nil
	})
}

type priceBookUpsertIn struct {
	Action                  string  `json:"action" jsonschema:"Operation: create, update, or clone."`
	PriceBookID             int64   `json:"price_book_id,omitempty" jsonschema:"Target price book ID (required for update; source ID for clone)."`
	Code                    string  `json:"code" jsonschema:"Price book code (lowercase letters, digits, _, -)."`
	Name                    string  `json:"name" jsonschema:"Display name of the price book."`
	DefaultOfficialDiscount float64 `json:"default_official_discount" jsonschema:"Default discount factor relative to 1.0 official pricing (e.g. 0.85 = 85%)."`
	Description             string  `json:"description,omitempty" jsonschema:"Optional description."`
	Enabled                 *bool   `json:"enabled,omitempty" jsonschema:"Whether enabled (default true)."`
	ConfirmToken            string  `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func priceBookUpsertTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_pricebook_upsert",
		Toolset:     "pricing_mozia",
		Level:       config.LevelWrite,
		Title:       "Create, update, or clone a Mozia price book (two-step)",
		Description: "Create, update, or clone a Mozia price book with two-step Diff preview and optimistic locking.",
		Routes:      []newapi.Route{newapi.RouteMoziaPriceBooksList, newapi.RouteMoziaPriceBookCreate, newapi.RouteMoziaPriceBookUpdate, newapi.RouteMoziaPriceBookClone},
	}, func(ctx context.Context, deps tools.Deps, in priceBookUpsertIn) (guard.Result, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action != "create" && action != "update" && action != "clone" {
			return guard.Result{}, errors.New("action must be create, update, or clone")
		}
		if (action == "update" || action == "clone") && in.PriceBookID <= 0 {
			return guard.Result{}, errors.New("price_book_id is required for update or clone")
		}
		if strings.TrimSpace(in.Code) == "" || strings.TrimSpace(in.Name) == "" {
			return guard.Result{}, errors.New("code and name are required")
		}
		if in.DefaultOfficialDiscount <= 0 || in.DefaultOfficialDiscount > 10 {
			return guard.Result{}, errors.New("default_official_discount must be in (0, 10]")
		}
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}

		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_pricebook_upsert", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &priceBookUpsertMutation{
			deps:    deps,
			in:      in,
			action:  action,
			enabled: enabled,
		})
	})
}

type priceBookUpsertMutation struct {
	deps    tools.Deps
	in      priceBookUpsertIn
	action  string
	enabled bool
}

func (m *priceBookUpsertMutation) Load(ctx context.Context) ([]priceBookDTO, error) {
	return loadPriceBooks(ctx, m.deps, false)
}

func (m *priceBookUpsertMutation) Plan(books []priceBookDTO) (guard.PlanResult[[]priceBookDTO], error) {
	var changes []guard.Change
	var warnings []string
	requiresHuman := false

	if m.in.DefaultOfficialDiscount < minNormalDiscount || m.in.DefaultOfficialDiscount > maxNormalDiscount {
		requiresHuman = true
		warnings = append(warnings, fmt.Sprintf("default_official_discount %.4f is outside normal bounds [%.2f, %.2f]", m.in.DefaultOfficialDiscount, minNormalDiscount, maxNormalDiscount))
	}

	switch m.action {
	case "create":
		for _, b := range books {
			if strings.EqualFold(b.Code, m.in.Code) {
				return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("price book code %q already exists (id=%d)", m.in.Code, b.ID)
			}
		}
		changes = append(changes, guard.Change{
			Field: "price_book.create",
			After: map[string]any{"code": m.in.Code, "name": m.in.Name, "default_official_discount": m.in.DefaultOfficialDiscount, "enabled": m.enabled},
		})
	case "clone":
		var src *priceBookDTO
		for i := range books {
			if books[i].ID == m.in.PriceBookID {
				src = &books[i]
				break
			}
		}
		if src == nil {
			return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("source price book id=%d not found", m.in.PriceBookID)
		}
		changes = append(changes, guard.Change{
			Field:  "price_book.clone",
			Before: map[string]any{"source_id": src.ID, "source_code": src.Code, "item_count": len(src.Items)},
			After:  map[string]any{"code": m.in.Code, "name": m.in.Name, "default_official_discount": m.in.DefaultOfficialDiscount, "enabled": m.enabled},
		})
	case "update":
		var cur *priceBookDTO
		for i := range books {
			if books[i].ID == m.in.PriceBookID {
				cur = &books[i]
				break
			}
		}
		if cur == nil {
			return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("price book id=%d not found", m.in.PriceBookID)
		}
		if cur.Code != m.in.Code {
			changes = append(changes, guard.Change{Field: "code", Before: cur.Code, After: m.in.Code})
		}
		if cur.Name != m.in.Name {
			changes = append(changes, guard.Change{Field: "name", Before: cur.Name, After: m.in.Name})
		}
		if cur.DefaultOfficialDiscount != m.in.DefaultOfficialDiscount {
			changes = append(changes, guard.Change{Field: "default_official_discount", Before: cur.DefaultOfficialDiscount, After: m.in.DefaultOfficialDiscount})
		}
		if cur.Description != m.in.Description {
			changes = append(changes, guard.Change{Field: "description", Before: cur.Description, After: m.in.Description})
		}
		if cur.Enabled != m.enabled {
			changes = append(changes, guard.Change{Field: "enabled", Before: cur.Enabled, After: m.enabled})
		}
	}

	return guard.PlanResult[[]priceBookDTO]{
		Next:                  books,
		Summary:               fmt.Sprintf("Price book %s (%s): %d field change(s)", m.action, m.in.Code, len(changes)),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *priceBookUpsertMutation) Apply(ctx context.Context, _, _ []priceBookDTO) (any, error) {
	body := map[string]any{
		"code":                      m.in.Code,
		"name":                      m.in.Name,
		"default_official_discount": m.in.DefaultOfficialDiscount,
		"description":               m.in.Description,
		"enabled":                   m.enabled,
	}
	var req newapi.Request
	switch m.action {
	case "create":
		req = newapi.Request{Route: newapi.RouteMoziaPriceBookCreate, Body: body}
	case "clone":
		req = newapi.Request{Route: newapi.RouteMoziaPriceBookClone, Params: map[string]string{"id": strconv.FormatInt(m.in.PriceBookID, 10)}, Body: body}
	case "update":
		req = newapi.Request{Route: newapi.RouteMoziaPriceBookUpdate, Params: map[string]string{"id": strconv.FormatInt(m.in.PriceBookID, 10)}, Body: body}
	}
	var saved priceBookDTO
	if _, err := m.deps.Client.Do(ctx, req, &saved); err != nil {
		return nil, err
	}
	if m.deps.Cache != nil {
		m.deps.Cache.InvalidateDomain(priceBookCacheDomain)
	}
	return saved, nil
}

type batchItemRule struct {
	PriceBookID      int64    `json:"price_book_id,omitempty" jsonschema:"Single target price book ID."`
	PriceBookIDs     []int64  `json:"price_book_ids,omitempty" jsonschema:"Multiple target price book IDs (alternative to price_book_id)."`
	GroupScope       string   `json:"group_scope" jsonschema:"Required explicit scope: pass \"all_groups\" for wildcard all groups, or an exact group name like \"default\"."`
	ModelName        string   `json:"model_name,omitempty" jsonschema:"Single model name or \"*\" for group wildcard."`
	ModelNames       []string `json:"model_names,omitempty" jsonschema:"Multiple model names sharing the same discount rule."`
	Mode             string   `json:"mode,omitempty" jsonschema:"Rule mode: official_discount (default) or custom_expr."`
	OfficialDiscount float64  `json:"official_discount,omitempty" jsonschema:"Discount factor relative to 1.0 official pricing (e.g. 0.45 = 45%). Required when mode=official_discount."`
	Currency         string   `json:"currency,omitempty" jsonschema:"Optional currency code (e.g. USD or CNY)."`
	CustomExpr       string   `json:"custom_expr,omitempty" jsonschema:"Custom billing expression when mode=custom_expr."`
	Note             string   `json:"note,omitempty" jsonschema:"Optional rule note."`
}

type priceBookItemsBatchIn struct {
	Items        []batchItemRule `json:"items" jsonschema:"List of rules to upsert (each rule may expand across multiple price_book_ids and model_names)."`
	ConfirmToken string          `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

type expandedPriceBookOp struct {
	PriceBookID      int64
	GroupName        string
	ModelName        string
	Mode             string
	OfficialDiscount float64
	Currency         string
	CustomExpr       string
	Note             string
}

func expandBatchItemRules(rules []batchItemRule, maxItems int) ([]expandedPriceBookOp, error) {
	if len(rules) == 0 {
		return nil, errors.New("items must not be empty")
	}
	var ops []expandedPriceBookOp
	seen := map[string]bool{}
	for idx, r := range rules {
		groupName, err := normalizeGroupScope(r.GroupScope)
		if err != nil {
			return nil, fmt.Errorf("items[%d]: %w", idx, err)
		}
		pbIDs := slices.Clone(r.PriceBookIDs)
		if r.PriceBookID > 0 {
			pbIDs = append(pbIDs, r.PriceBookID)
		}
		if len(pbIDs) == 0 {
			return nil, fmt.Errorf("items[%d]: price_book_id or price_book_ids is required", idx)
		}
		models := slices.Clone(r.ModelNames)
		if strings.TrimSpace(r.ModelName) != "" {
			models = append(models, r.ModelName)
		}
		if len(models) == 0 {
			return nil, fmt.Errorf("items[%d]: model_name or model_names is required", idx)
		}
		mode := strings.TrimSpace(r.Mode)
		if mode == "" {
			mode = "official_discount"
		}
		if mode != "official_discount" && mode != "custom_expr" {
			return nil, fmt.Errorf("items[%d]: mode must be official_discount or custom_expr", idx)
		}
		if mode == "official_discount" && (r.OfficialDiscount <= 0 || r.OfficialDiscount > 10) {
			return nil, fmt.Errorf("items[%d]: official_discount must be in (0, 10]", idx)
		}
		if mode == "custom_expr" && strings.TrimSpace(r.CustomExpr) == "" {
			return nil, fmt.Errorf("items[%d]: custom_expr is required when mode=custom_expr", idx)
		}

		for _, pbID := range pbIDs {
			if pbID <= 0 {
				return nil, fmt.Errorf("items[%d]: invalid price_book_id %d", idx, pbID)
			}
			for _, m := range models {
				modelName := strings.TrimSpace(m)
				if modelName == "" {
					continue
				}
				key := fmt.Sprintf("%d|%s|%s", pbID, groupName, modelName)
				if seen[key] {
					return nil, fmt.Errorf("duplicate target in batch: pb=%d group=%s model=%s", pbID, displayGroupScope(groupName), modelName)
				}
				seen[key] = true
				ops = append(ops, expandedPriceBookOp{
					PriceBookID:      pbID,
					GroupName:        groupName,
					ModelName:        modelName,
					Mode:             mode,
					OfficialDiscount: r.OfficialDiscount,
					Currency:         strings.TrimSpace(r.Currency),
					CustomExpr:       r.CustomExpr,
					Note:             r.Note,
				})
				if len(ops) > maxItems {
					return nil, fmt.Errorf("expanded batch exceeds max %d items; split into smaller batches", maxItems)
				}
			}
		}
	}
	if len(ops) == 0 {
		return nil, errors.New("no valid item rules after expansion")
	}
	return ops, nil
}

func priceBookItemsBatchUpsertTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_pricebook_items_batch_upsert",
		Toolset:     "pricing_mozia",
		Level:       config.LevelWrite,
		Title:       "Batch upsert Mozia price-book items (two-step)",
		Description: "Batch upsert Mozia price-book discount rules across one or more price books and models in a single preview+confirm workflow. Explicitly distinguishes group_scope=\"all_groups\" from exact group names (e.g. \"default\") and warns about overlapping group rules or extreme discounts.",
		Routes:      []newapi.Route{newapi.RouteMoziaPriceBooksList, newapi.RouteMoziaPriceBookItemUpsert},
		Timeout:     120 * time.Second,
	}, func(ctx context.Context, deps tools.Deps, in priceBookItemsBatchIn) (guard.Result, error) {
		ops, err := expandBatchItemRules(in.Items, deps.Config.MaxBatchItems)
		if err != nil {
			return guard.Result{}, err
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_pricebook_items_batch_upsert", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &batchPriceBookItemsMutation{
			deps: deps,
			ops:  ops,
		})
	})
}

type batchPriceBookItemsMutation struct {
	deps      tools.Deps
	ops       []expandedPriceBookOp
	toExecute []expandedPriceBookOp
}

func (m *batchPriceBookItemsMutation) Load(ctx context.Context) ([]priceBookDTO, error) {
	return loadPriceBooks(ctx, m.deps, false)
}

func (m *batchPriceBookItemsMutation) Plan(books []priceBookDTO) (guard.PlanResult[[]priceBookDTO], error) {
	bookByID := make(map[int64]priceBookDTO, len(books))
	for _, b := range books {
		bookByID[b.ID] = b
	}

	var changes []guard.Change
	var warnings []string
	var pending []expandedPriceBookOp
	requiresHuman := false

	for _, op := range m.ops {
		book, ok := bookByID[op.PriceBookID]
		if !ok {
			return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("price book id=%d not found", op.PriceBookID)
		}

		var existing *priceBookItemDTO
		var otherGroups []string
		for i := range book.Items {
			it := &book.Items[i]
			if it.ModelName == op.ModelName && it.GroupName == op.GroupName {
				existing = it
			} else if it.ModelName == op.ModelName && it.GroupName != op.GroupName {
				otherGroups = append(otherGroups, fmt.Sprintf("%s(%.4f)", displayGroupScope(it.GroupName), it.OfficialDiscount))
			}
		}

		if len(otherGroups) > 0 {
			warnings = append(warnings, fmt.Sprintf("pb=%d(%s) model=%s already has rule(s) in other group scope(s): %s; verify whether you meant %q",
				book.ID, book.Code, op.ModelName, strings.Join(otherGroups, ", "), displayGroupScope(op.GroupName)))
		}

		if op.Mode == "official_discount" {
			if op.OfficialDiscount < minNormalDiscount || op.OfficialDiscount > maxNormalDiscount {
				requiresHuman = true
				warnings = append(warnings, fmt.Sprintf("pb=%d model=%s discount %.4f is outside normal bounds [%.2f, %.2f]", book.ID, op.ModelName, op.OfficialDiscount, minNormalDiscount, maxNormalDiscount))
			}
			if existing != nil && existing.OfficialDiscount > 0 {
				swing := math.Abs(op.OfficialDiscount-existing.OfficialDiscount) / existing.OfficialDiscount
				if swing > 0.5 {
					requiresHuman = true
					warnings = append(warnings, fmt.Sprintf("pb=%d model=%s discount changes by %.0f%% (%.4f -> %.4f)", book.ID, op.ModelName, swing*100, existing.OfficialDiscount, op.OfficialDiscount))
				}
			}
		}

		if existing != nil &&
			existing.Mode == op.Mode &&
			existing.OfficialDiscount == op.OfficialDiscount &&
			existing.CustomExpr == op.CustomExpr &&
			(op.Currency == "" || existing.Currency == op.Currency) &&
			(op.Note == "" || existing.Note == op.Note) {
			continue
		}

		pending = append(pending, op)
		var before any
		if existing != nil {
			before = map[string]any{"mode": existing.Mode, "official_discount": existing.OfficialDiscount, "custom_expr": existing.CustomExpr}
		}
		changes = append(changes, guard.Change{
			Field:  fmt.Sprintf("pb:%d(%s) [%s] %s", book.ID, book.Code, displayGroupScope(op.GroupName), op.ModelName),
			Before: before,
			After:  map[string]any{"mode": op.Mode, "official_discount": op.OfficialDiscount, "custom_expr": op.CustomExpr},
		})
	}

	if len(pending) > humanApprovalBatchThresh {
		requiresHuman = true
		warnings = append(warnings, fmt.Sprintf("large batch affects %d price-book items (>%d threshold)", len(pending), humanApprovalBatchThresh))
	}
	m.toExecute = pending

	return guard.PlanResult[[]priceBookDTO]{
		Next:                  books,
		Summary:               fmt.Sprintf("Batch upsert %d price-book item(s) (%d unchanged skipped)", len(pending), len(m.ops)-len(pending)),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *batchPriceBookItemsMutation) Apply(ctx context.Context, _, _ []priceBookDTO) (any, error) {
	type failEntry struct {
		PriceBookID int64  `json:"price_book_id"`
		GroupScope  string `json:"group_scope"`
		ModelName   string `json:"model_name"`
		Error       string `json:"error"`
	}
	var succeeded int
	var failed []failEntry
	total := float64(len(m.toExecute))

	for i, op := range m.toExecute {
		body := map[string]any{
			"group_name":        op.GroupName,
			"model_name":        op.ModelName,
			"mode":              op.Mode,
			"official_discount": op.OfficialDiscount,
			"currency":          op.Currency,
			"custom_expr":       op.CustomExpr,
			"note":              op.Note,
		}
		req := newapi.Request{
			Route:  newapi.RouteMoziaPriceBookItemUpsert,
			Params: map[string]string{"id": strconv.FormatInt(op.PriceBookID, 10)},
			Body:   body,
		}
		if _, err := m.deps.Client.Do(ctx, req, nil); err != nil {
			failed = append(failed, failEntry{
				PriceBookID: op.PriceBookID,
				GroupScope:  displayGroupScope(op.GroupName),
				ModelName:   op.ModelName,
				Error:       err.Error(),
			})
		} else {
			succeeded++
		}
		newapi.ReportProgress(ctx, float64(i+1), total, fmt.Sprintf("upserted %d/%d items", i+1, len(m.toExecute)))
	}
	if m.deps.Cache != nil {
		m.deps.Cache.InvalidateDomain(priceBookCacheDomain)
	}
	return map[string]any{
		"succeeded": succeeded,
		"failed":    failed,
		"total":     len(m.toExecute),
	}, nil
}

type deleteItemTarget struct {
	PriceBookID int64  `json:"price_book_id" jsonschema:"Target price book ID."`
	GroupScope  string `json:"group_scope" jsonschema:"Exact group name or \"all_groups\"."`
	ModelName   string `json:"model_name" jsonschema:"Exact model name or \"*\"."`
}

type priceBookItemDeleteIn struct {
	Targets      []deleteItemTarget `json:"targets" jsonschema:"List of price-book items to delete."`
	ConfirmToken string             `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func priceBookItemDeleteTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_pricebook_item_delete",
		Toolset:     "pricing_mozia",
		Level:       config.LevelWrite,
		Title:       "Delete Mozia price-book items (two-step)",
		Description: "Delete one or more specific (price_book_id, group_scope, model_name) rules from Mozia price books after Diff preview.",
		Routes:      []newapi.Route{newapi.RouteMoziaPriceBooksList, newapi.RouteMoziaPriceBookItemDelete},
		Destructive: true,
	}, func(ctx context.Context, deps tools.Deps, in priceBookItemDeleteIn) (guard.Result, error) {
		if len(in.Targets) == 0 {
			return guard.Result{}, errors.New("targets must not be empty")
		}
		if len(in.Targets) > deps.Config.MaxBatchItems {
			return guard.Result{}, fmt.Errorf("too many targets (max %d)", deps.Config.MaxBatchItems)
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_pricebook_item_delete", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &deletePriceBookItemsMutation{
			deps:    deps,
			targets: in.Targets,
		})
	})
}

type deletePriceBookItemsMutation struct {
	deps     tools.Deps
	targets  []deleteItemTarget
	resolved []struct {
		pbID      int64
		groupName string
		modelName string
	}
}

func (m *deletePriceBookItemsMutation) Load(ctx context.Context) ([]priceBookDTO, error) {
	return loadPriceBooks(ctx, m.deps, false)
}

func (m *deletePriceBookItemsMutation) Plan(books []priceBookDTO) (guard.PlanResult[[]priceBookDTO], error) {
	byID := map[int64]priceBookDTO{}
	for _, b := range books {
		byID[b.ID] = b
	}
	var changes []guard.Change
	for i, t := range m.targets {
		if t.PriceBookID <= 0 || strings.TrimSpace(t.ModelName) == "" {
			return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("targets[%d]: price_book_id and model_name are required", i)
		}
		groupName, err := normalizeGroupScope(t.GroupScope)
		if err != nil {
			return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("targets[%d]: %w", i, err)
		}
		book, ok := byID[t.PriceBookID]
		if !ok {
			return guard.PlanResult[[]priceBookDTO]{}, fmt.Errorf("price book id=%d not found", t.PriceBookID)
		}
		for _, it := range book.Items {
			if it.GroupName == groupName && it.ModelName == strings.TrimSpace(t.ModelName) {
				m.resolved = append(m.resolved, struct {
					pbID      int64
					groupName string
					modelName string
				}{pbID: t.PriceBookID, groupName: groupName, modelName: it.ModelName})
				changes = append(changes, guard.Change{
					Field:  fmt.Sprintf("pb:%d(%s) [%s] %s", book.ID, book.Code, displayGroupScope(groupName), it.ModelName),
					Before: map[string]any{"mode": it.Mode, "official_discount": it.OfficialDiscount},
					After:  nil,
				})
				break
			}
		}
	}
	return guard.PlanResult[[]priceBookDTO]{
		Next:                  books,
		Summary:               fmt.Sprintf("Delete %d existing price-book item(s)", len(changes)),
		Changes:               changes,
		RequiresHumanApproval: len(changes) > 10,
	}, nil
}

func (m *deletePriceBookItemsMutation) Apply(ctx context.Context, _, _ []priceBookDTO) (any, error) {
	deleted := 0
	var errs []string
	for _, item := range m.resolved {
		q := url.Values{}
		q.Set("group_name", item.groupName)
		q.Set("model_name", item.modelName)
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaPriceBookItemDelete,
			Params: map[string]string{"id": strconv.FormatInt(item.pbID, 10)},
			Query:  q,
		}, nil)
		if err != nil {
			errs = append(errs, fmt.Sprintf("pb=%d model=%s: %v", item.pbID, item.modelName, err))
		} else {
			deleted++
		}
	}
	if m.deps.Cache != nil {
		m.deps.Cache.InvalidateDomain(priceBookCacheDomain)
	}
	return map[string]any{"deleted": deleted, "errors": errs}, nil
}

type userPricingSetIn struct {
	Action           string  `json:"action" jsonschema:"Action: bind_pricebook, unbind_pricebook, upsert_override, or delete_override."`
	UserID           int     `json:"user_id" jsonschema:"Target user ID."`
	PriceBookID      int64   `json:"price_book_id,omitempty" jsonschema:"Price book ID (required for bind_pricebook)."`
	GroupScope       string  `json:"group_scope,omitempty" jsonschema:"Group scope for override: \"all_groups\" or exact group name."`
	ModelName        string  `json:"model_name,omitempty" jsonschema:"Model name or \"*\" (required for override actions)."`
	Source           string  `json:"source,omitempty" jsonschema:"Override source tag (e.g. manual, promo_q4)."`
	OfficialDiscount float64 `json:"official_discount,omitempty" jsonschema:"Override discount factor in (0, 10] (required for upsert_override)."`
	ExpiresAt        int64   `json:"expires_at,omitempty" jsonschema:"Optional Unix timestamp when override expires (0 = no expiry)."`
	Note             string  `json:"note,omitempty" jsonschema:"Optional audit/business note."`
	ConfirmToken     string  `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func userPricingSetTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "mozia_user_pricing_set",
		Toolset:     "pricing_mozia",
		Level:       config.LevelWrite,
		Title:       "Manage user price-book binding or override (two-step)",
		Description: "Bind/unbind a user to a Mozia price book, or upsert/delete a per-user price override, with Diff preview and optimistic locking.",
		Routes: []newapi.Route{
			newapi.RouteMoziaBindingsList,
			newapi.RouteMoziaBindingUpsert,
			newapi.RouteMoziaBindingDelete,
			newapi.RouteMoziaOverridesList,
			newapi.RouteMoziaOverrideUpsert,
			newapi.RouteMoziaOverrideDelete,
		},
	}, func(ctx context.Context, deps tools.Deps, in userPricingSetIn) (guard.Result, error) {
		if in.UserID <= 0 {
			return guard.Result{}, errors.New("user_id must be positive")
		}
		action := strings.ToLower(strings.TrimSpace(in.Action))
		switch action {
		case "bind_pricebook":
			if in.PriceBookID <= 0 {
				return guard.Result{}, errors.New("price_book_id is required for bind_pricebook")
			}
		case "unbind_pricebook":
		case "upsert_override":
			if strings.TrimSpace(in.ModelName) == "" {
				return guard.Result{}, errors.New("model_name is required for upsert_override")
			}
			if in.OfficialDiscount <= 0 || in.OfficialDiscount > 10 {
				return guard.Result{}, errors.New("official_discount must be in (0, 10]")
			}
			if _, err := normalizeGroupScope(in.GroupScope); err != nil {
				return guard.Result{}, err
			}
		case "delete_override":
			if strings.TrimSpace(in.ModelName) == "" {
				return guard.Result{}, errors.New("model_name is required for delete_override")
			}
			if _, err := normalizeGroupScope(in.GroupScope); err != nil {
				return guard.Result{}, err
			}
		default:
			return guard.Result{}, errors.New("action must be bind_pricebook, unbind_pricebook, upsert_override, or delete_override")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "mozia_user_pricing_set", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &userPricingMutation{
			deps:   deps,
			in:     in,
			action: action,
		})
	})
}

type userPricingState struct {
	Binding   *bindingViewDTO `json:"binding,omitempty"`
	Overrides []overrideDTO   `json:"overrides"`
}

type userPricingMutation struct {
	deps   tools.Deps
	in     userPricingSetIn
	action string
}

func (m *userPricingMutation) Load(ctx context.Context) (userPricingState, error) {
	var state userPricingState
	var bindings []bindingViewDTO
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaBindingsList}, &bindings); err != nil {
		return state, err
	}
	for i := range bindings {
		if bindings[i].UserID == m.in.UserID {
			b := bindings[i]
			state.Binding = &b
			break
		}
	}
	q := url.Values{}
	q.Set("user_id", strconv.Itoa(m.in.UserID))
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteMoziaOverridesList, Query: q}, &state.Overrides); err != nil {
		return state, err
	}
	return state, nil
}

func (m *userPricingMutation) Plan(cur userPricingState) (guard.PlanResult[userPricingState], error) {
	var changes []guard.Change
	var warnings []string
	requiresHuman := false

	switch m.action {
	case "bind_pricebook":
		var before any
		if cur.Binding != nil {
			if cur.Binding.PriceBookID == m.in.PriceBookID && cur.Binding.Note == m.in.Note {
				return guard.PlanResult[userPricingState]{Next: cur}, nil
			}
			before = map[string]any{"price_book_id": cur.Binding.PriceBookID, "code": cur.Binding.PriceBookCode, "note": cur.Binding.Note}
		}
		changes = append(changes, guard.Change{
			Field:  fmt.Sprintf("user:%d.price_book_binding", m.in.UserID),
			Before: before,
			After:  map[string]any{"price_book_id": m.in.PriceBookID, "note": m.in.Note},
		})
	case "unbind_pricebook":
		if cur.Binding == nil {
			return guard.PlanResult[userPricingState]{Next: cur, Summary: "User has no custom price-book binding."}, nil
		}
		changes = append(changes, guard.Change{
			Field:  fmt.Sprintf("user:%d.price_book_binding", m.in.UserID),
			Before: map[string]any{"price_book_id": cur.Binding.PriceBookID, "code": cur.Binding.PriceBookCode},
			After:  "platform_default",
		})
	case "upsert_override":
		groupName, _ := normalizeGroupScope(m.in.GroupScope)
		if m.in.OfficialDiscount < minNormalDiscount || m.in.OfficialDiscount > maxNormalDiscount {
			requiresHuman = true
			warnings = append(warnings, fmt.Sprintf("override discount %.4f is outside normal bounds [%.2f, %.2f]", m.in.OfficialDiscount, minNormalDiscount, maxNormalDiscount))
		}
		if m.in.ExpiresAt == 0 {
			warnings = append(warnings, "expires_at=0 creates a permanent override; verify whether a promotional expiry is intended")
		}
		changes = append(changes, guard.Change{
			Field: fmt.Sprintf("user:%d.override[%s/%s]", m.in.UserID, displayGroupScope(groupName), m.in.ModelName),
			After: map[string]any{"official_discount": m.in.OfficialDiscount, "source": m.in.Source, "expires_at": m.in.ExpiresAt, "note": m.in.Note},
		})
	case "delete_override":
		groupName, _ := normalizeGroupScope(m.in.GroupScope)
		changes = append(changes, guard.Change{
			Field:  fmt.Sprintf("user:%d.override[%s/%s]", m.in.UserID, displayGroupScope(groupName), m.in.ModelName),
			Before: map[string]any{"source": m.in.Source},
			After:  nil,
		})
	}
	return guard.PlanResult[userPricingState]{
		Next:                  cur,
		Summary:               fmt.Sprintf("User %d pricing %s", m.in.UserID, m.action),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *userPricingMutation) Apply(ctx context.Context, _, _ userPricingState) (any, error) {
	switch m.action {
	case "bind_pricebook":
		var out any
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route: newapi.RouteMoziaBindingUpsert,
			Body:  map[string]any{"user_id": m.in.UserID, "price_book_id": m.in.PriceBookID, "note": m.in.Note},
		}, &out)
		return out, err
	case "unbind_pricebook":
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaBindingDelete,
			Params: map[string]string{"user_id": strconv.Itoa(m.in.UserID)},
		}, nil)
		return map[string]any{"unbound_user_id": m.in.UserID}, err
	case "upsert_override":
		groupName, _ := normalizeGroupScope(m.in.GroupScope)
		var out any
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route: newapi.RouteMoziaOverrideUpsert,
			Body: map[string]any{
				"user_id":           m.in.UserID,
				"group_name":        groupName,
				"model_name":        strings.TrimSpace(m.in.ModelName),
				"source":            strings.TrimSpace(m.in.Source),
				"official_discount": m.in.OfficialDiscount,
				"expires_at":        m.in.ExpiresAt,
				"note":              m.in.Note,
			},
		}, &out)
		return out, err
	case "delete_override":
		groupName, _ := normalizeGroupScope(m.in.GroupScope)
		q := url.Values{}
		q.Set("group_name", groupName)
		q.Set("model_name", strings.TrimSpace(m.in.ModelName))
		if strings.TrimSpace(m.in.Source) != "" {
			q.Set("source", strings.TrimSpace(m.in.Source))
		}
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route:  newapi.RouteMoziaOverrideDelete,
			Params: map[string]string{"user_id": strconv.Itoa(m.in.UserID)},
			Query:  q,
		}, nil)
		return map[string]any{"deleted_override_user_id": m.in.UserID, "model_name": m.in.ModelName}, err
	}
	return nil, errors.New("unsupported action")
}

type modelPricingChangeInput struct {
	ModelName string         `json:"model_name" jsonschema:"Exact model name."`
	Pricing   map[string]any `json:"pricing,omitempty" jsonschema:"Option-keyed pricing map (e.g. ModelRatio, CompletionRatio, CacheRatio, ModelPrice, billing_setting.billing_mode, billing_setting.billing_expr). Merged onto existing config unless replace=true."`
	Replace   bool           `json:"replace,omitempty" jsonschema:"When true, replace the model's entire configured pricing map instead of merging."`
	Reset     bool           `json:"reset,omitempty" jsonschema:"When true, reset the model back to built-in default pricing."`
}

type modelPricingBatchIn struct {
	Changes      []modelPricingChangeInput `json:"changes" jsonschema:"List of model pricing changes to validate and apply atomically with auto-fetched expected_version."`
	ConfirmToken string                    `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func modelPricingBatchUpdateTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "model_pricing_batch_update",
		Toolset:     "pricing_mozia",
		Level:       config.LevelWrite,
		Title:       "Batch update base model pricing (auto-version + preview)",
		Description: "Update base model pricing via PATCH /api/option/model_pricing. Automatically fetches current expected_version per model to eliminate 409 conflicts and validates each model via /preview before confirmation.",
		Routes: []newapi.Route{
			newapi.RouteModelPricingGet,
			newapi.RouteModelPricingPreview,
			newapi.RouteModelPricingPatch,
		},
	}, func(ctx context.Context, deps tools.Deps, in modelPricingBatchIn) (guard.Result, error) {
		if len(in.Changes) == 0 {
			return guard.Result{}, errors.New("changes must not be empty")
		}
		if len(in.Changes) > 60 {
			return guard.Result{}, errors.New("at most 60 models per model_pricing_batch_update call")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "model_pricing_batch_update", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &modelPricingBatchMutation{
			deps: deps,
			in:   in,
		})
	})
}

type modelPricingSnapshotDTO struct {
	EmptyVersion string `json:"empty_version"`
	Entries      []struct {
		ModelName  string         `json:"model_name"`
		Version    string         `json:"version"`
		Configured map[string]any `json:"configured"`
	} `json:"entries"`
}

type modelPricingBatchMutation struct {
	deps      tools.Deps
	in        modelPricingBatchIn
	patchBody []map[string]any
	previews  []string
}

func (m *modelPricingBatchMutation) Load(ctx context.Context) (modelPricingSnapshotDTO, error) {
	q := url.Values{}
	for _, c := range m.in.Changes {
		name := strings.TrimSpace(c.ModelName)
		if name == "" {
			return modelPricingSnapshotDTO{}, errors.New("model_name is required in every change")
		}
		q.Add("model", name)
	}
	var snap modelPricingSnapshotDTO
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteModelPricingGet, Query: q}, &snap); err != nil {
		return modelPricingSnapshotDTO{}, err
	}
	// Validate each non-reset draft through TokenPower's own preview endpoint so invalid
	// billing expressions or bad ratio types fail during preview rather than apply.
	byModel := map[string]map[string]any{}
	for _, e := range snap.Entries {
		byModel[e.ModelName] = e.Configured
	}
	for _, c := range m.in.Changes {
		if c.Reset {
			continue
		}
		draft := mergePricingMap(byModel[strings.TrimSpace(c.ModelName)], c.Pricing, c.Replace)
		var prev any
		if _, err := m.deps.Client.Do(ctx, newapi.Request{
			Route: newapi.RouteModelPricingPreview,
			Body:  map[string]any{"model_name": strings.TrimSpace(c.ModelName), "pricing": draft},
		}, &prev); err != nil {
			return modelPricingSnapshotDTO{}, fmt.Errorf("pricing preview rejected model %q: %w", c.ModelName, err)
		}
	}
	return snap, nil
}

func mergePricingMap(current, delta map[string]any, replace bool) map[string]any {
	out := map[string]any{}
	if !replace {
		for k, v := range current {
			out[k] = v
		}
	}
	for k, v := range delta {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func (m *modelPricingBatchMutation) Plan(snap modelPricingSnapshotDTO) (guard.PlanResult[modelPricingSnapshotDTO], error) {
	entryByModel := make(map[string]struct {
		version    string
		configured map[string]any
	}, len(snap.Entries))
	for _, e := range snap.Entries {
		entryByModel[e.ModelName] = struct {
			version    string
			configured map[string]any
		}{version: e.Version, configured: e.Configured}
	}

	var changes []guard.Change
	var warnings []string
	requiresHuman := len(m.in.Changes) > 15
	m.patchBody = nil

	for _, c := range m.in.Changes {
		name := strings.TrimSpace(c.ModelName)
		cur, exists := entryByModel[name]
		expectedVersion := cur.version
		if !exists || expectedVersion == "" {
			expectedVersion = snap.EmptyVersion
		}
		if c.Reset {
			requiresHuman = true
			changes = append(changes, guard.Change{Field: name, Before: cur.configured, After: "RESET_TO_DEFAULT"})
			m.patchBody = append(m.patchBody, map[string]any{
				"model_name":       name,
				"expected_version": expectedVersion,
				"reset":            true,
			})
			continue
		}
		next := mergePricingMap(cur.configured, c.Pricing, c.Replace)
		curJSON, _ := json.Marshal(cur.configured)
		nextJSON, _ := json.Marshal(next)
		if string(curJSON) == string(nextJSON) {
			continue
		}
		changes = append(changes, guard.Change{Field: name, Before: cur.configured, After: next})
		m.patchBody = append(m.patchBody, map[string]any{
			"model_name":       name,
			"expected_version": expectedVersion,
			"pricing":          next,
		})
	}
	if len(m.in.Changes) > 15 {
		warnings = append(warnings, fmt.Sprintf("updating %d base model pricing entries at once", len(m.in.Changes)))
	}
	return guard.PlanResult[modelPricingSnapshotDTO]{
		Next:                  snap,
		Summary:               fmt.Sprintf("Update base pricing for %d model(s) with server-verified expected_version", len(changes)),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *modelPricingBatchMutation) Apply(ctx context.Context, _, _ modelPricingSnapshotDTO) (any, error) {
	var out any
	if _, err := m.deps.Client.Do(ctx, newapi.Request{
		Route: newapi.RouteModelPricingPatch,
		Body:  map[string]any{"changes": m.patchBody},
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}
