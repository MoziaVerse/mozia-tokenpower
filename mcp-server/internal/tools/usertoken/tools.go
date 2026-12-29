package usertoken

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/shape"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
)

func Definitions() []tools.Definition {
	return []tools.Definition{
		userSearchTool(),
		userManageSafeTool(),
	}
}

type rawUserDTO struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        int    `json:"role"`
	Status      int    `json:"status"`
	Group       string `json:"group"`
	Quota       int64  `json:"quota"`
	UsedQuota   int64  `json:"used_quota"`
	RequestCnt  int    `json:"request_count"`
	Remark      string `json:"remark"`
}

type safeUserOut struct {
	ID           int     `json:"id"`
	Username     string  `json:"username"`
	DisplayName  string  `json:"display_name"`
	Role         int     `json:"role"`
	Status       int     `json:"status"`
	Group        string  `json:"group"`
	Quota        int64   `json:"quota"`
	BalanceUSD   float64 `json:"balance_usd"`
	UsedQuotaUSD float64 `json:"used_quota_usd"`
	RequestCount int     `json:"request_count"`
	Remark       string  `json:"remark,omitempty"`
}

func toSafeUser(u rawUserDTO, quotaPerUnit float64) safeUserOut {
	return safeUserOut{
		ID:           u.ID,
		Username:     u.Username,
		DisplayName:  u.DisplayName,
		Role:         u.Role,
		Status:       u.Status,
		Group:        u.Group,
		Quota:        u.Quota,
		BalanceUSD:   shape.QuotaToUSD(u.Quota, quotaPerUnit),
		UsedQuotaUSD: shape.QuotaToUSD(u.UsedQuota, quotaPerUnit),
		RequestCount: u.RequestCnt,
		Remark:       u.Remark,
	}
}

type userSearchIn struct {
	ID       int    `json:"id,omitempty" jsonschema:"Exact user ID lookup (when set, keyword is ignored)."`
	Keyword  string `json:"keyword,omitempty" jsonschema:"Username/display-name/email keyword search."`
	Group    string `json:"group,omitempty" jsonschema:"Optional group filter."`
	Page     int    `json:"page,omitempty" jsonschema:"1-based page number (default 1)."`
	PageSize int    `json:"page_size,omitempty" jsonschema:"Items per page (default 20, max 100)."`
}

type userSearchOut struct {
	Page     int           `json:"page"`
	PageSize int           `json:"page_size"`
	Total    int           `json:"total"`
	HasMore  bool          `json:"has_more"`
	Items    []safeUserOut `json:"items"`
}

func userSearchTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "user_search",
		Toolset:     "user_token",
		Level:       config.LevelRead,
		Title:       "Search or inspect users with USD balances",
		Description: "Look up a user by ID or search users by keyword/group. Returns readable USD balance and usage without exposing secrets.",
		Routes:      []newapi.Route{newapi.RouteUserGet, newapi.RouteUserSearch},
		Idempotent:  true,
	}, func(ctx context.Context, deps tools.Deps, in userSearchIn) (userSearchOut, error) {
		if in.ID > 0 {
			var u rawUserDTO
			if _, err := deps.Client.Do(ctx, newapi.Request{
				Route:  newapi.RouteUserGet,
				Params: map[string]string{"id": strconv.Itoa(in.ID)},
			}, &u); err != nil {
				return userSearchOut{}, err
			}
			return userSearchOut{Page: 1, PageSize: 1, Total: 1, Items: []safeUserOut{toSafeUser(u, deps.Config.QuotaPerUnit)}}, nil
		}
		page, pageSize := shape.ClampPage(in.Page, in.PageSize)
		q := url.Values{}
		q.Set("p", strconv.Itoa(page))
		q.Set("page_size", strconv.Itoa(pageSize))
		if strings.TrimSpace(in.Keyword) != "" {
			q.Set("keyword", strings.TrimSpace(in.Keyword))
		}
		if strings.TrimSpace(in.Group) != "" {
			q.Set("group", strings.TrimSpace(in.Group))
		}
		var raw struct {
			Total int          `json:"total"`
			Items []rawUserDTO `json:"items"`
		}
		if _, err := deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteUserSearch, Query: q}, &raw); err != nil {
			return userSearchOut{}, err
		}
		items := make([]safeUserOut, 0, len(raw.Items))
		for _, u := range raw.Items {
			items = append(items, toSafeUser(u, deps.Config.QuotaPerUnit))
		}
		return userSearchOut{
			Page:     page,
			PageSize: pageSize,
			Total:    raw.Total,
			HasMore:  page*pageSize < raw.Total,
			Items:    items,
		}, nil
	})
}

type userManageSafeIn struct {
	Action       string   `json:"action" jsonschema:"Safe user action: create, update_profile, or adjust_quota."`
	UserID       int      `json:"user_id,omitempty" jsonschema:"Target user ID (required for update_profile and adjust_quota)."`
	Username     string   `json:"username,omitempty" jsonschema:"Username (required for create)."`
	Password     string   `json:"password,omitempty" jsonschema:"Initial password for create (Write-Only, redacted in diff)."`
	DisplayName  *string  `json:"display_name,omitempty" jsonschema:"Optional display name."`
	Group        *string  `json:"group,omitempty" jsonschema:"Optional user group."`
	Remark       *string  `json:"remark,omitempty" jsonschema:"Optional admin remark."`
	DeltaUSD     *float64 `json:"delta_usd,omitempty" jsonschema:"USD balance adjustment for adjust_quota (positive adds quota, negative deducts)."`
	ConfirmToken string   `json:"confirm_token,omitempty" jsonschema:"Two-step confirmation token from preview."`
}

func userManageSafeTool() tools.Definition {
	return tools.Define(tools.Spec{
		Name:        "user_manage_safe",
		Toolset:     "user_token",
		Level:       config.LevelWrite,
		Title:       "Create regular user, edit profile, or adjust USD quota (two-step)",
		Description: "Safely manage users with Read-Merge-Write and USD-to-quota conversion. Never changes roles, deletes users, or disables accounts.",
		Routes:      []newapi.Route{newapi.RouteUserGet, newapi.RouteUserCreate, newapi.RouteUserUpdate},
	}, func(ctx context.Context, deps tools.Deps, in userManageSafeIn) (guard.Result, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		switch action {
		case "create":
			if strings.TrimSpace(in.Username) == "" || len(in.Password) < 8 {
				return guard.Result{}, errors.New("create requires username and password (min 8 chars)")
			}
		case "update_profile":
			if in.UserID <= 0 {
				return guard.Result{}, errors.New("user_id is required for update_profile")
			}
		case "adjust_quota":
			if in.UserID <= 0 || in.DeltaUSD == nil || *in.DeltaUSD == 0 {
				return guard.Result{}, errors.New("user_id and non-zero delta_usd are required for adjust_quota")
			}
			if math.Abs(*in.DeltaUSD) > deps.Config.MaxQuotaDeltaUSD {
				return guard.Result{}, fmt.Errorf("delta_usd exceeds configured limit of $%.2f", deps.Config.MaxQuotaDeltaUSD)
			}
		default:
			return guard.Result{}, errors.New("action must be create, update_profile, or adjust_quota")
		}

		hashArgs := in
		hashArgs.ConfirmToken = ""
		if hashArgs.Password != "" {
			hashArgs.Password = shape.KeyFingerprint(hashArgs.Password)
		}
		return guard.Run(ctx, deps.Guard, "user_manage_safe", newapi.CallerRefFromContext(ctx), hashArgs, in.ConfirmToken, &userManageMutation{
			deps:   deps,
			in:     in,
			action: action,
		})
	})
}

type userManageMutation struct {
	deps      tools.Deps
	in        userManageSafeIn
	action    string
	nextQuota int64
}

func (m *userManageMutation) Load(ctx context.Context) (*rawUserDTO, error) {
	if m.action == "create" {
		return nil, nil
	}
	var u rawUserDTO
	if _, err := m.deps.Client.Do(ctx, newapi.Request{
		Route:  newapi.RouteUserGet,
		Params: map[string]string{"id": strconv.Itoa(m.in.UserID)},
	}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (m *userManageMutation) Plan(cur *rawUserDTO) (guard.PlanResult[*rawUserDTO], error) {
	var changes []guard.Change
	var warnings []string
	requiresHuman := false

	switch m.action {
	case "create":
		dn := m.in.Username
		if m.in.DisplayName != nil && strings.TrimSpace(*m.in.DisplayName) != "" {
			dn = strings.TrimSpace(*m.in.DisplayName)
		}
		changes = append(changes, guard.Change{
			Field: "user.create",
			After: map[string]any{"username": strings.TrimSpace(m.in.Username), "display_name": dn, "role": 1, "password": "[REDACTED]"},
		})
	case "update_profile":
		if m.in.DisplayName != nil && *m.in.DisplayName != cur.DisplayName {
			changes = append(changes, guard.Change{Field: "display_name", Before: cur.DisplayName, After: *m.in.DisplayName})
		}
		if m.in.Group != nil && *m.in.Group != cur.Group {
			changes = append(changes, guard.Change{Field: "group", Before: cur.Group, After: *m.in.Group})
		}
		if m.in.Remark != nil && *m.in.Remark != cur.Remark {
			changes = append(changes, guard.Change{Field: "remark", Before: cur.Remark, After: *m.in.Remark})
		}
	case "adjust_quota":
		deltaQuota, err := shape.USDToQuota(*m.in.DeltaUSD, m.deps.Config.QuotaPerUnit)
		if err != nil {
			return guard.PlanResult[*rawUserDTO]{}, err
		}
		nextQuota := cur.Quota + deltaQuota
		if nextQuota < 0 {
			return guard.PlanResult[*rawUserDTO]{}, fmt.Errorf("deducting $%.4f would result in negative balance (current $%.4f)", -*m.in.DeltaUSD, shape.QuotaToUSD(cur.Quota, m.deps.Config.QuotaPerUnit))
		}
		m.nextQuota = nextQuota
		if math.Abs(*m.in.DeltaUSD) > 100 {
			requiresHuman = true
			warnings = append(warnings, fmt.Sprintf("large balance adjustment ($%.2f) flagged for human approval", *m.in.DeltaUSD))
		}
		changes = append(changes, guard.Change{
			Field:  "quota_usd",
			Before: shape.QuotaToUSD(cur.Quota, m.deps.Config.QuotaPerUnit),
			After:  shape.QuotaToUSD(nextQuota, m.deps.Config.QuotaPerUnit),
			Note:   fmt.Sprintf("delta_usd=%.4f (internal quota %d -> %d)", *m.in.DeltaUSD, cur.Quota, nextQuota),
		})
	}
	return guard.PlanResult[*rawUserDTO]{
		Next:                  cur,
		Summary:               fmt.Sprintf("User %s (%d change(s))", m.action, len(changes)),
		Changes:               changes,
		Warnings:              warnings,
		RequiresHumanApproval: requiresHuman,
	}, nil
}

func (m *userManageMutation) Apply(ctx context.Context, cur, _ *rawUserDTO) (any, error) {
	if m.action == "create" {
		dn := strings.TrimSpace(m.in.Username)
		if m.in.DisplayName != nil && strings.TrimSpace(*m.in.DisplayName) != "" {
			dn = strings.TrimSpace(*m.in.DisplayName)
		}
		body := map[string]any{
			"username":     strings.TrimSpace(m.in.Username),
			"password":     m.in.Password,
			"display_name": dn,
			"role":         1, // Regular user only; never elevate roles via MCP.
		}
		if m.in.Group != nil && strings.TrimSpace(*m.in.Group) != "" {
			body["group"] = strings.TrimSpace(*m.in.Group)
		}
		if m.in.Remark != nil {
			body["remark"] = *m.in.Remark
		}
		_, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteUserCreate, Body: body}, nil)
		return map[string]any{"created_username": strings.TrimSpace(m.in.Username)}, err
	}

	displayName := cur.DisplayName
	group := cur.Group
	remark := cur.Remark
	quota := cur.Quota
	if m.action == "update_profile" {
		if m.in.DisplayName != nil {
			displayName = *m.in.DisplayName
		}
		if m.in.Group != nil {
			group = *m.in.Group
		}
		if m.in.Remark != nil {
			remark = *m.in.Remark
		}
	} else if m.action == "adjust_quota" {
		quota = m.nextQuota
		if m.in.Remark != nil {
			remark = *m.in.Remark
		}
	}

	// Preserve username and role on PUT /api/user/ so untouched fields are never wiped.
	body := map[string]any{
		"id":           cur.ID,
		"username":     cur.Username,
		"display_name": displayName,
		"role":         cur.Role,
		"group":        group,
		"quota":        quota,
		"remark":       remark,
	}
	_, err := m.deps.Client.Do(ctx, newapi.Request{Route: newapi.RouteUserUpdate, Body: body}, nil)
	return map[string]any{
		"user_id":     cur.ID,
		"username":    cur.Username,
		"balance_usd": shape.QuotaToUSD(quota, m.deps.Config.QuotaPerUnit),
		"group":       group,
	}, err
}
