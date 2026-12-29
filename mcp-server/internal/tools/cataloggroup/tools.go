package cataloggroup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

var (
	groupOptionKeys = []string{
		"GroupRatio",
		"group_ratio_setting.group_ratio",
		"TopupGroupRatio",
		"UserUsableGroups",
	}
	jsonObjectOptionKeys = []string{
		"GroupRatio",
		"group_ratio_setting.group_ratio",
		"TopupGroupRatio",
		"UserUsableGroups",
		"ModelRatio",
		"ModelPrice",
		"CompletionRatio",
		"CacheRatio",
		"CreateCacheRatio",
		"AudioRatio",
		"AudioCompletionRatio",
		"ImageRatio",
		"billing_setting.billing_mode",
		"billing_setting.billing_expr",
		"GroupGroupRatio",
		"AutoGroups",
	}
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		vendorUpsertTool(),
		modelMetaBatchUpsertTool(),
		groupConfigUpsertTool(),
		optionPatchTool(),
	}
}

type vendorDTO struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Status      int    `json:"status"`
	Version     string `json:"version,omitempty"`
}

type vendorUpsertIn struct {
	ID           int    `json:"id,omitempty" jsonschema:"Existing vendor ID (optional; if omitted, matches by exact name before creating)."`
	Name         string `json:"name" jsonschema:"Unique vendor display name (e.g. Google, DeepSeek, Moonshot)."`
	Description  string `json:"description,omitempty" jsonschema:"Optional vendor description."`
	Icon         string `json:"icon,omitempty" jsonschema:"Optional icon identifier."`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func vendorUpsertTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "vendor_upsert",
		Toolset:     "catalog_group",
		Level:       config.LevelWrite,
		Title:       "Create or update model vendor metadata (two-step)",
		Description: "Idempotently create or update a model vendor in /api/vendors/ (automatically matches by name to avoid duplicates and carries version on update).",
		Routes:      []newapi.Route{newapi.RouteVendorSearch, newapi.RouteVendorCreate, newapi.RouteVendorUpdate},
	}, func(ctx context.Context, deps tools.Deps, in vendorUpsertIn) (guard.Result, error) {
		if strings.TrimSpace(in.Name) == "" {
			return guard.Result{}, errors.New("name is required")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "vendor_upsert", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &vendorUpsertMutation{
			deps: deps,
			in:   in,
		})
	})
}

type vendorUpsertMutation struct {
	deps     tools.Deps
	in       vendorUpsertIn
	existing *vendorDTO
}

func (m *vendorUpsertMutation) Load(ctx context.Context) (*vendorDTO, error) {
	q := url.Values{}
	q.Set("keyword", strings.TrimSpace(m.in.Name))
	q.Set("p", "1")
	q.Set("page_size", "50")
	var page struct {
		Items []vendorDTO `json:"items"`
	}
	if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteVendorSearch, Query: q}, &page); err != nil {
		return nil, err
	}
	for i := range page.Items {
		v := page.Items[i]
		if (m.in.ID > 0 && v.ID == m.in.ID) || strings.EqualFold(v.Name, strings.TrimSpace(m.in.Name)) {
			return &v, nil
		}
	}
	return nil, nil
}

func (m *vendorUpsertMutation) Plan(cur *vendorDTO) (guard.PlanResult[*vendorDTO], error) {
	m.existing = cur
	name := strings.TrimSpace(m.in.Name)
	var changes []guard.Change
	if cur == nil {
		changes = append(changes, guard.Change{
			Field: "vendor.create",
			After: map[string]any{"name": name, "description": m.in.Description, "icon": m.in.Icon},
		})
		return guard.PlanResult[*vendorDTO]{Next: cur, Summary: fmt.Sprintf("Create vendor %q", name), Changes: changes}, nil
	}
	if cur.Name != name {
		changes = append(changes, guard.Change{Field: "name", Before: cur.Name, After: name})
	}
	if m.in.Description != "" && cur.Description != m.in.Description {
		changes = append(changes, guard.Change{Field: "description", Before: cur.Description, After: m.in.Description})
	}
	if m.in.Icon != "" && cur.Icon != m.in.Icon {
		changes = append(changes, guard.Change{Field: "icon", Before: cur.Icon, After: m.in.Icon})
	}
	return guard.PlanResult[*vendorDTO]{Next: cur, Summary: fmt.Sprintf("Update vendor #%d (%s)", cur.ID, name), Changes: changes}, nil
}

func (m *vendorUpsertMutation) Apply(ctx context.Context, cur, _ *vendorDTO) (any, error) {
	name := strings.TrimSpace(m.in.Name)
	if cur == nil {
		var saved vendorDTO
		_, err := m.deps.Client.Do(ctx, newapi.Request{
			Route: newapi.RouteVendorCreate,
			Body:  map[string]any{"name": name, "description": m.in.Description, "icon": m.in.Icon},
		}, &saved)
		return saved, err
	}
	desc := cur.Description
	if m.in.Description != "" {
		desc = m.in.Description
	}
	icon := cur.Icon
	if m.in.Icon != "" {
		icon = m.in.Icon
	}
	var saved vendorDTO
	_, err := m.deps.Client.Do(ctx, newapi.Request{
		Route: newapi.RouteVendorUpdate,
		Body:  map[string]any{"id": cur.ID, "name": name, "description": desc, "icon": icon, "version": cur.Version},
	}, &saved)
	return saved, err
}

type modelMetaEntryIn struct {
	ModelName    string `json:"model_name" jsonschema:"Model name or pattern."`
	VendorID     int    `json:"vendor_id,omitempty" jsonschema:"Numeric vendor ID from /api/vendors/."`
	Description  string `json:"description,omitempty" jsonschema:"Model catalog description."`
	Icon         string `json:"icon,omitempty" jsonschema:"Model icon name."`
	Tags         string `json:"tags,omitempty" jsonschema:"Comma-separated tags."`
	Endpoints    string `json:"endpoints,omitempty" jsonschema:"Supported endpoint types string."`
	Status       *int   `json:"status,omitempty" jsonschema:"Catalog status (1 visible, 0 hidden)."`
	NameRule     *int   `json:"name_rule,omitempty" jsonschema:"0 exact, 1 prefix, 2 contains, 3 suffix."`
	SyncOfficial *int   `json:"sync_official,omitempty" jsonschema:"1 sync official, 0 do not overwrite."`
}

type modelMetaBatchIn struct {
	Models       []modelMetaEntryIn `json:"models" jsonschema:"List of model catalog metadata entries to create or update."`
	ConfirmToken string             `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

type modelMetaDTO struct {
	ID           int    `json:"id"`
	ModelName    string `json:"model_name"`
	VendorID     int    `json:"vendor_id"`
	Description  string `json:"description"`
	Icon         string `json:"icon"`
	Tags         string `json:"tags"`
	Endpoints    string `json:"endpoints"`
	Status       int    `json:"status"`
	NameRule     int    `json:"name_rule"`
	SyncOfficial int    `json:"sync_official"`
}

func modelMetaBatchUpsertTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "model_meta_batch_upsert",
		Toolset:     "catalog_group",
		Level:       config.LevelWrite,
		Title:       "Batch create/update model catalog metadata (two-step)",
		Description: "Batch create or update Model Square metadata entries via /api/models/ with duplicate detection and Diff preview.",
		Routes:      []newapi.Route{newapi.RouteModelSearch, newapi.RouteModelCreate, newapi.RouteModelUpdate},
	}, func(ctx context.Context, deps tools.Deps, in modelMetaBatchIn) (guard.Result, error) {
		if len(in.Models) == 0 {
			return guard.Result{}, errors.New("models must not be empty")
		}
		if len(in.Models) > 50 {
			return guard.Result{}, errors.New("at most 50 models per batch")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "model_meta_batch_upsert", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &modelMetaBatchMutation{
			deps: deps,
			in:   in,
		})
	})
}

type modelMetaOp struct {
	existing *modelMetaDTO
	payload  modelMetaDTO
}

type modelMetaBatchMutation struct {
	deps tools.Deps
	in   modelMetaBatchIn
	ops  []modelMetaOp
}

func (m *modelMetaBatchMutation) Load(ctx context.Context) (map[string]modelMetaDTO, error) {
	found := map[string]modelMetaDTO{}
	for _, item := range m.in.Models {
		name := strings.TrimSpace(item.ModelName)
		if name == "" {
			return nil, errors.New("model_name is required in every entry")
		}
		q := url.Values{}
		q.Set("keyword", name)
		q.Set("p", "1")
		q.Set("page_size", "50")
		var page struct {
			Items []modelMetaDTO `json:"items"`
		}
		if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteModelSearch, Query: q}, &page); err != nil {
			return nil, err
		}
		for _, r := range page.Items {
			if r.ModelName == name {
				found[name] = r
				break
			}
		}
	}
	return found, nil
}

func (m *modelMetaBatchMutation) Plan(existingMap map[string]modelMetaDTO) (guard.PlanResult[map[string]modelMetaDTO], error) {
	var changes []guard.Change
	m.ops = nil
	for _, entry := range m.in.Models {
		name := strings.TrimSpace(entry.ModelName)
		cur, exists := existingMap[name]
		if !exists {
			status := 1
			if entry.Status != nil {
				status = *entry.Status
			}
			syncOff := 0
			if entry.SyncOfficial != nil {
				syncOff = *entry.SyncOfficial
			}
			rule := 0
			if entry.NameRule != nil {
				rule = *entry.NameRule
			}
			payload := modelMetaDTO{
				ModelName:    name,
				VendorID:     entry.VendorID,
				Description:  entry.Description,
				Icon:         entry.Icon,
				Tags:         entry.Tags,
				Endpoints:    entry.Endpoints,
				Status:       status,
				NameRule:     rule,
				SyncOfficial: syncOff,
			}
			m.ops = append(m.ops, modelMetaOp{payload: payload})
			changes = append(changes, guard.Change{Field: "model.create:" + name, After: payload})
			continue
		}
		next := cur
		if entry.VendorID > 0 {
			next.VendorID = entry.VendorID
		}
		if entry.Description != "" {
			next.Description = entry.Description
		}
		if entry.Icon != "" {
			next.Icon = entry.Icon
		}
		if entry.Tags != "" {
			next.Tags = entry.Tags
		}
		if entry.Endpoints != "" {
			next.Endpoints = entry.Endpoints
		}
		if entry.Status != nil {
			next.Status = *entry.Status
		}
		if entry.NameRule != nil {
			next.NameRule = *entry.NameRule
		}
		if entry.SyncOfficial != nil {
			next.SyncOfficial = *entry.SyncOfficial
		}
		if next == cur {
			continue
		}
		cCopy := cur
		m.ops = append(m.ops, modelMetaOp{existing: &cCopy, payload: next})
		changes = append(changes, guard.Change{Field: "model.update:" + name, Before: cur, After: next})
	}
	return guard.PlanResult[map[string]modelMetaDTO]{
		Next:    existingMap,
		Summary: fmt.Sprintf("Upsert %d model metadata entry(ies)", len(m.ops)),
		Changes: changes,
	}, nil
}

func (m *modelMetaBatchMutation) Apply(ctx context.Context, _, _ map[string]modelMetaDTO) (any, error) {
	created, updated := 0, 0
	var errs []string
	for i, op := range m.ops {
		route := newapi.RouteModelCreate
		if op.existing != nil {
			route = newapi.RouteModelUpdate
		}
		if _, err := m.deps.Client.Do(ctx, newapi.Request{Route: route, Body: op.payload}, nil); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", op.payload.ModelName, err))
		} else if op.existing == nil {
			created++
		} else {
			updated++
		}
		newapi.ReportProgress(ctx, float64(i+1), float64(len(m.ops)), fmt.Sprintf("model meta %d/%d", i+1, len(m.ops)))
	}
	return map[string]any{"created": created, "updated": updated, "errors": errs}, nil
}

type optionRowDTO struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func loadOptionsMap(ctx context.Context, deps tools.Deps) (map[string]string, error) {
	var rows []optionRowDTO
	if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteOptionList}, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

type groupConfigUpsertIn struct {
	Action       string   `json:"action,omitempty" jsonschema:"Operation: upsert (default) or delete."`
	Group        string   `json:"group" jsonschema:"Exact group name (cannot be empty)."`
	Ratio        *float64 `json:"ratio,omitempty" jsonschema:"Group billing multiplier written to both GroupRatio and group_ratio_setting.group_ratio."`
	TopupRatio   *float64 `json:"topup_ratio,omitempty" jsonschema:"Optional top-up multiplier for TopupGroupRatio (defaults to ratio if omitted on new group)."`
	Description  *string  `json:"description,omitempty" jsonschema:"User-visible group description written to UserUsableGroups."`
	ConfirmToken string   `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func groupConfigUpsertTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "group_config_upsert",
		Toolset:     "catalog_group",
		Level:       config.LevelWrite,
		Title:       "Synchronized 4-option group configuration update (two-step)",
		Description: "Safely upsert or delete a TokenPower group across all 4 synchronized system options (GroupRatio, group_ratio_setting.group_ratio, TopupGroupRatio, UserUsableGroups) using Read-Merge-Write. Prevents partial group updates and empty-key writes.",
		Routes:      []newapi.Route{newapi.RouteOptionList, newapi.RouteOptionUpdate},
	}, func(ctx context.Context, deps tools.Deps, in groupConfigUpsertIn) (guard.Result, error) {
		group := strings.TrimSpace(in.Group)
		if group == "" {
			return guard.Result{}, errors.New("group name is required and cannot be empty")
		}
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action == "" {
			action = "upsert"
		}
		if action != "upsert" && action != "delete" {
			return guard.Result{}, errors.New("action must be upsert or delete")
		}
		if action == "upsert" && in.Ratio == nil && in.TopupRatio == nil && in.Description == nil {
			return guard.Result{}, errors.New("provide at least one of ratio, topup_ratio, or description")
		}
		if in.Ratio != nil && (*in.Ratio <= 0 || *in.Ratio > 100) {
			return guard.Result{}, errors.New("ratio must be in (0, 100]")
		}
		if in.TopupRatio != nil && (*in.TopupRatio <= 0 || *in.TopupRatio > 100) {
			return guard.Result{}, errors.New("topup_ratio must be in (0, 100]")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "group_config_upsert", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &groupConfigMutation{
			deps:   deps,
			in:     in,
			group:  group,
			action: action,
		})
	})
}

type groupConfigMutation struct {
	deps    tools.Deps
	in      groupConfigUpsertIn
	group   string
	action  string
	updates map[string]string
}

func (m *groupConfigMutation) Load(ctx context.Context) (map[string]string, error) {
	all, err := loadOptionsMap(ctx, m.deps)
	if err != nil {
		return nil, err
	}
	sub := make(map[string]string, len(groupOptionKeys))
	for _, k := range groupOptionKeys {
		sub[k] = all[k]
	}
	return sub, nil
}

func parseJSONMap(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func (m *groupConfigMutation) Plan(cur map[string]string) (guard.PlanResult[map[string]string], error) {
	nextMap := make(map[string]string, len(groupOptionKeys))
	m.updates = map[string]string{}
	var changes []guard.Change
	var warnings []string
	requiresHuman := m.action == "delete"

	for _, key := range groupOptionKeys {
		obj, err := parseJSONMap(cur[key])
		if err != nil {
			return guard.PlanResult[map[string]string]{}, fmt.Errorf("current option %s is not a valid JSON object: %w", key, err)
		}
		beforeVal, existed := obj[m.group]
		changed := false

		if m.action == "delete" {
			if existed {
				delete(obj, m.group)
				changed = true
				changes = append(changes, guard.Change{Field: key + "." + m.group, Before: beforeVal, After: nil})
			}
		} else {
			switch key {
			case "GroupRatio", "group_ratio_setting.group_ratio":
				if m.in.Ratio != nil {
					if oldF, ok := beforeVal.(float64); ok && oldF > 0 && math.Abs(*m.in.Ratio-oldF)/oldF > 0.5 {
						requiresHuman = true
						warnings = append(warnings, fmt.Sprintf("%s.%s changes by >50%% (%.4f -> %.4f)", key, m.group, oldF, *m.in.Ratio))
					}
					if !existed || beforeVal != *m.in.Ratio {
						obj[m.group] = *m.in.Ratio
						changed = true
						changes = append(changes, guard.Change{Field: key + "." + m.group, Before: beforeVal, After: *m.in.Ratio})
					}
				}
			case "TopupGroupRatio":
				var target *float64
				if m.in.TopupRatio != nil {
					target = m.in.TopupRatio
				} else if !existed && m.in.Ratio != nil {
					target = m.in.Ratio
				}
				if target != nil && (!existed || beforeVal != *target) {
					obj[m.group] = *target
					changed = true
					changes = append(changes, guard.Change{Field: key + "." + m.group, Before: beforeVal, After: *target})
				}
			case "UserUsableGroups":
				if m.in.Description != nil && (!existed || beforeVal != *m.in.Description) {
					obj[m.group] = *m.in.Description
					changed = true
					changes = append(changes, guard.Change{Field: key + "." + m.group, Before: beforeVal, After: *m.in.Description})
				}
			}
		}

		if changed {
			encoded, err := json.Marshal(obj)
			if err != nil {
				return guard.PlanResult[map[string]string]{}, err
			}
			nextMap[key] = string(encoded)
			m.updates[key] = string(encoded)
		} else {
			nextMap[key] = cur[key]
		}
	}

	if m.action == "delete" {
		warnings = append(warnings, fmt.Sprintf("deleting group %q from all 4 group options; verify no active channels or users depend on it", m.group))
	}
	return guard.PlanResult[map[string]string]{
		Next:                  nextMap,
		Summary:               fmt.Sprintf("Group %q %s across %d option table(s)", m.group, m.action, len(m.updates)),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *groupConfigMutation) Apply(ctx context.Context, _, _ map[string]string) (any, error) {
	var applied []string
	for _, key := range groupOptionKeys {
		val, ok := m.updates[key]
		if !ok {
			continue
		}
		if _, err := m.deps.Client.Do(ctx, newapi.Request{
			Route: newapi.RouteOptionUpdate,
			Body:  map[string]any{"key": key, "value": val},
		}, nil); err != nil {
			return map[string]any{"applied": applied, "failed_key": key}, err
		}
		applied = append(applied, key)
	}
	return map[string]any{"group": m.group, "updated_options": applied}, nil
}

type optionPatchIn struct {
	Key          string         `json:"key" jsonschema:"Exact system option key (cannot be empty; sensitive secret/key/token options are forbidden)."`
	ScalarValue  *string        `json:"scalar_value,omitempty" jsonschema:"New value for scalar (non-JSON-object) system options."`
	JSONSet      map[string]any `json:"json_set,omitempty" jsonschema:"Key-value entries to merge into a JSON-object option (read-merge-write, never wipes untouched keys)."`
	JSONUnset    []string       `json:"json_unset,omitempty" jsonschema:"Keys to remove from a JSON-object option."`
	ConfirmToken string         `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func isForbiddenOptionKey(key string) bool {
	lower := strings.ToLower(key)
	for _, suffix := range []string{"token", "secret", "key", "password", "compliance"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func optionPatchTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "option_patch",
		Toolset:     "catalog_group",
		Level:       config.LevelWrite,
		Title:       "Safely patch a system option (two-step, merge-only for JSON)",
		Description: "Update a non-sensitive TokenPower system option via PUT /api/option/. Rejects empty keys, blocks secret keys, and requires json_set/json_unset incremental merging for JSON-object options so tables are never wiped.",
		Routes:      []newapi.Route{newapi.RouteOptionList, newapi.RouteOptionUpdate},
	}, func(ctx context.Context, deps tools.Deps, in optionPatchIn) (guard.Result, error) {
		key := strings.TrimSpace(in.Key)
		if key == "" {
			return guard.Result{}, errors.New("key is required and cannot be empty")
		}
		if isForbiddenOptionKey(key) {
			return guard.Result{}, fmt.Errorf("option %q is restricted and cannot be modified via MCP", key)
		}
		isJSONOpt := slices.Contains(jsonObjectOptionKeys, key)
		hasJSONOps := len(in.JSONSet) > 0 || len(in.JSONUnset) > 0
		if isJSONOpt && in.ScalarValue != nil {
			return guard.Result{}, fmt.Errorf("option %q is a JSON object; use json_set / json_unset instead of scalar_value to prevent full-table overwrites", key)
		}
		if !hasJSONOps && in.ScalarValue == nil {
			return guard.Result{}, errors.New("provide either scalar_value or json_set/json_unset")
		}
		argsForHash := in
		argsForHash.ConfirmToken = ""
		return guard.Run(ctx, deps.Guard, "option_patch", newapi.CallerRefFromContext(ctx), argsForHash, in.ConfirmToken, &optionPatchMutation{
			deps:       deps,
			key:        key,
			in:         in,
			hasJSONOps: hasJSONOps,
		})
	})
}

type optionPatchMutation struct {
	deps       tools.Deps
	key        string
	in         optionPatchIn
	hasJSONOps bool
	nextValue  string
}

func (m *optionPatchMutation) Load(ctx context.Context) (string, error) {
	all, err := loadOptionsMap(ctx, m.deps)
	if err != nil {
		return "", err
	}
	return all[m.key], nil
}

func (m *optionPatchMutation) Plan(cur string) (guard.PlanResult[string], error) {
	var changes []guard.Change
	var warnings []string
	requiresHuman := false

	if m.hasJSONOps {
		obj, err := parseJSONMap(cur)
		if err != nil {
			return guard.PlanResult[string]{}, fmt.Errorf("existing option %q is not a JSON object: %w", m.key, err)
		}
		for k, v := range m.in.JSONSet {
			if strings.TrimSpace(k) == "" {
				return guard.PlanResult[string]{}, errors.New("json_set contains an empty key")
			}
			old, existed := obj[k]
			if !existed || fmt.Sprintf("%v", old) != fmt.Sprintf("%v", v) {
				obj[k] = v
				changes = append(changes, guard.Change{Field: m.key + "." + k, Before: old, After: v})
			}
		}
		for _, k := range m.in.JSONUnset {
			if old, existed := obj[k]; existed {
				delete(obj, k)
				changes = append(changes, guard.Change{Field: m.key + "." + k, Before: old, After: nil})
			}
		}
		encoded, err := json.Marshal(obj)
		if err != nil {
			return guard.PlanResult[string]{}, err
		}
		m.nextValue = string(encoded)
		if len(changes) > 10 {
			requiresHuman = true
		}
	} else {
		m.nextValue = *m.in.ScalarValue
		if cur != m.nextValue {
			changes = append(changes, guard.Change{Field: m.key, Before: cur, After: m.nextValue})
		}
	}

	if m.key == "GroupRatio" || m.key == "group_ratio_setting.group_ratio" || m.key == "UserUsableGroups" {
		warnings = append(warnings, "tip: prefer group_config_upsert when adding/updating a group so all 4 group options stay synchronized")
	}
	return guard.PlanResult[string]{
		Next:                  m.nextValue,
		Summary:               fmt.Sprintf("Patch system option %q (%d change(s))", m.key, len(changes)),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *optionPatchMutation) Apply(ctx context.Context, _, next string) (any, error) {
	if _, err := m.deps.Client.Do(ctx, newapi.Request{
		Route: newapi.RouteOptionUpdate,
		Body:  map[string]any{"key": m.key, "value": next},
	}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"key": m.key, "updated": true}, nil
}
