package model

import (
	"errors"
	"fmt"

	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/setting/billing_setting"

	"gorm.io/gorm"
)

const (
	MoziaPlatformDefaultPriceBookCode      = "platform_default"
	MoziaPlatformDefaultPriceBookName      = "Platform default direct-customer price book"
	MoziaPriceBookKindPlatformDirect       = "platform_direct"
	MoziaPriceBookItemModeOfficialDiscount = "official_discount"
	MoziaPriceBookItemModeCustomExpr       = "custom_expr"
	MoziaPriceBookWildcardModel            = "*"
	MoziaMaxOfficialDiscountFactor         = 10.0
	moziaExpiredOverrideRetentionSeconds   = 7 * 24 * 3600
)

var (
	ErrMoziaPriceBookNotFound      = errors.New("price book not found")
	ErrMoziaPriceBookCodeConflict  = errors.New("price book code already exists")
	ErrMoziaDefaultPriceBookLocked = errors.New("platform default price book cannot be deleted or disabled")
	ErrMoziaPriceOverrideNotFound  = errors.New("user price override not found")
	ErrMoziaPriceBindingNotFound   = errors.New("user price book binding not found")
	moziaPriceBookCodePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,126}$`)
)

// MoziaPriceBook defines a reusable schedule of model prices anchored to 100%
// vendor official pricing (1.0x). Every price book carries a mandatory default
// official discount factor so newly onboarded models are safely priced immediately.
type MoziaPriceBook struct {
	Id                      int64   `json:"id" gorm:"primaryKey;autoIncrement"`
	Code                    string  `json:"code" gorm:"type:varchar(128);not null;uniqueIndex:uq_mozia_price_book_code"`
	Name                    string  `json:"name" gorm:"type:varchar(191);not null"`
	Kind                    string  `json:"kind" gorm:"type:varchar(32);not null;index"`
	ResellerId              int     `json:"reseller_id" gorm:"not null;index"`
	IsDefault               bool    `json:"is_default" gorm:"not null;index"`
	DefaultOfficialDiscount float64 `json:"default_official_discount" gorm:"not null"`
	Description             string  `json:"description" gorm:"type:text;not null"`
	Enabled                 bool    `json:"enabled" gorm:"not null"`
	CreatedAt               int64   `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt               int64   `json:"updated_at" gorm:"autoUpdateTime"`
}

// MoziaPriceBookItem overrides one model (or all models in a group via "*")
// inside a MoziaPriceBook using either an official discount factor (e.g. 0.85 =
// 85% of official) or a custom billingexpr contract expression.
// An empty GroupName matches all groups; a non-empty GroupName scopes the rule
// to that exact group.
type MoziaPriceBookItem struct {
	Id               int64   `json:"id" gorm:"primaryKey;autoIncrement"`
	PriceBookId      int64   `json:"price_book_id" gorm:"type:bigint;not null;uniqueIndex:uq_mozia_price_book_item_group,priority:1"`
	GroupName        string  `json:"group_name" gorm:"type:varchar(64);not null;default:'';index;uniqueIndex:uq_mozia_price_book_item_group,priority:2"`
	ModelName        string  `json:"model_name" gorm:"type:varchar(191);not null;uniqueIndex:uq_mozia_price_book_item_group,priority:3"`
	Mode             string  `json:"mode" gorm:"type:varchar(32);not null"`
	OfficialDiscount float64 `json:"official_discount" gorm:"not null"`
	Currency         string  `json:"currency" gorm:"type:varchar(8);not null"`
	CustomExpr       string  `json:"custom_expr" gorm:"type:text;not null"`
	Note             string  `json:"note" gorm:"type:text;not null"`
	CreatedAt        int64   `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        int64   `json:"updated_at" gorm:"autoUpdateTime"`
}

// MoziaUserPriceBookBinding assigns a direct customer (such as a KA enterprise
// account) to a dedicated MoziaPriceBook. Unbound direct customers use the
// platform_default price book.
type MoziaUserPriceBookBinding struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId      int    `json:"user_id" gorm:"not null;uniqueIndex:uq_mozia_user_price_book_user"`
	PriceBookId int64  `json:"price_book_id" gorm:"type:bigint;not null;index"`
	Note        string `json:"note" gorm:"type:varchar(512);not null"`
	CreatedAt   int64  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt   int64  `json:"updated_at" gorm:"autoUpdateTime"`
}

// MoziaUserPriceOverride represents a per-user, optional per-group, per-model
// (or "*" wildcard) promotional or scenario-pack price entitlement anchored to
// 1.0x official pricing. When a user has both a PriceBook and active overrides,
// billing takes MIN (best price) rather than multiplying discounts together.
type MoziaUserPriceOverride struct {
	Id               int64   `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId           int     `json:"user_id" gorm:"not null;index;uniqueIndex:uq_mozia_user_price_override_group,priority:1"`
	GroupName        string  `json:"group_name" gorm:"type:varchar(64);not null;default:'';index;uniqueIndex:uq_mozia_user_price_override_group,priority:2"`
	ModelName        string  `json:"model_name" gorm:"type:varchar(191);not null;index;uniqueIndex:uq_mozia_user_price_override_group,priority:3"`
	Source           string  `json:"source" gorm:"type:varchar(128);not null;uniqueIndex:uq_mozia_user_price_override_group,priority:4"`
	OfficialDiscount float64 `json:"official_discount" gorm:"not null"`
	ExpiresAt        int64   `json:"expires_at" gorm:"type:bigint;not null;index"`
	Note             string  `json:"note" gorm:"type:varchar(512);not null"`
	CreatedAt        int64   `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        int64   `json:"updated_at" gorm:"autoUpdateTime"`
}

func (o MoziaUserPriceOverride) Expired(now int64) bool {
	return o.ExpiresAt > 0 && o.ExpiresAt <= now
}

type MoziaPriceBookWithItems struct {
	MoziaPriceBook
	Items      []MoziaPriceBookItem `json:"items"`
	BoundUsers int                  `json:"bound_users"`
}

type MoziaUserPriceBookBindingView struct {
	MoziaUserPriceBookBinding
	Username      string `json:"username"`
	PriceBookCode string `json:"price_book_code"`
	PriceBookName string `json:"price_book_name"`
}

type MoziaUserPriceOverrideView struct {
	MoziaUserPriceOverride
	Username string `json:"username"`
}

type MoziaPriceBookItemKey struct {
	GroupName string
	ModelName string
}

type MoziaPriceBookCacheEntry struct {
	Book       MoziaPriceBook
	ItemsByKey map[MoziaPriceBookItemKey]MoziaPriceBookItem
}

type MoziaPriceBookSnapshot struct {
	DefaultBook   *MoziaPriceBookCacheEntry
	BooksByID     map[int64]*MoziaPriceBookCacheEntry
	UserBindings  map[int]int64
	UserOverrides map[int]map[string][]MoziaUserPriceOverride
}

type MoziaResolvedCustomerPricing struct {
	Applied            bool
	PriceBookId        int64
	PriceBookCode      string
	IsDefaultPriceBook bool
	Mode               string
	OfficialFactor     float64
	CustomExpr         string
	CustomCurrency     string
	HasOverride        bool
	OverrideDiscount   float64
	OverrideSource     string
}

type MoziaCustomerPricingOverrideSummary struct {
	GroupName        string  `json:"group_name,omitempty"`
	ModelName        string  `json:"model_name"`
	OfficialDiscount float64 `json:"official_discount"`
	ExpiresAt        int64   `json:"expires_at,omitempty"`
}

type MoziaCustomerPricingSummary struct {
	DefaultOfficialDiscount float64                               `json:"default_official_discount,omitempty"`
	ActiveOverrides         []MoziaCustomerPricingOverrideSummary `json:"active_overrides,omitempty"`
}

var priceBookReloadMu sync.Mutex
var moziaPriceBookCache atomic.Pointer[MoziaPriceBookSnapshot]

func emptyMoziaPriceBookSnapshot() *MoziaPriceBookSnapshot {
	return &MoziaPriceBookSnapshot{
		BooksByID:     make(map[int64]*MoziaPriceBookCacheEntry),
		UserBindings:  make(map[int]int64),
		UserOverrides: make(map[int]map[string][]MoziaUserPriceOverride),
	}
}

func GetMoziaPriceBookSnapshot() *MoziaPriceBookSnapshot {
	if snap := moziaPriceBookCache.Load(); snap != nil {
		return snap
	}
	return emptyMoziaPriceBookSnapshot()
}

// SetMoziaPriceBookSnapshotForTest replaces the in-memory PriceBook snapshot in
// unit tests and returns the previous snapshot for t.Cleanup restoration.
func SetMoziaPriceBookSnapshotForTest(next *MoziaPriceBookSnapshot) *MoziaPriceBookSnapshot {
	prev := moziaPriceBookCache.Load()
	moziaPriceBookCache.Store(next)
	return prev
}

// lookupPriceBookItem resolves the single winning item inside a price book
// using strict 4-level precedence (caller falls back to book default on miss):
//  1. (groupName, exact model)
//  2. (groupName, "*")
//  3. ("", exact model)
//  4. book DefaultOfficialDiscount (miss)
func lookupPriceBookItem(items map[MoziaPriceBookItemKey]MoziaPriceBookItem, groupName, originModelName, billingModelName string) (MoziaPriceBookItem, bool) {
	if len(items) == 0 {
		return MoziaPriceBookItem{}, false
	}
	if groupName != "" {
		if originModelName != "" {
			if item, ok := items[MoziaPriceBookItemKey{GroupName: groupName, ModelName: originModelName}]; ok {
				return item, true
			}
		}
		if billingModelName != "" && billingModelName != originModelName {
			if item, ok := items[MoziaPriceBookItemKey{GroupName: groupName, ModelName: billingModelName}]; ok {
				return item, true
			}
		}
		if item, ok := items[MoziaPriceBookItemKey{GroupName: groupName, ModelName: MoziaPriceBookWildcardModel}]; ok {
			return item, true
		}
	}
	if originModelName != "" && originModelName != MoziaPriceBookWildcardModel {
		if item, ok := items[MoziaPriceBookItemKey{GroupName: "", ModelName: originModelName}]; ok {
			return item, true
		}
	}
	if billingModelName != "" && billingModelName != originModelName && billingModelName != MoziaPriceBookWildcardModel {
		if item, ok := items[MoziaPriceBookItemKey{GroupName: "", ModelName: billingModelName}]; ok {
			return item, true
		}
	}
	return MoziaPriceBookItem{}, false
}

// ResolveMoziaCustomerPricing resolves a user's effective group-agnostic model
// pricing from the in-memory PriceBook snapshot and active UserPriceOverrides.
func ResolveMoziaCustomerPricing(userId int, billingModelName string, originModelName string, isResellerCustomerOpt ...bool) MoziaResolvedCustomerPricing {
	return ResolveMoziaCustomerPricingForGroup(userId, "", billingModelName, originModelName, isResellerCustomerOpt...)
}

// ResolveMoziaCustomerPricingForGroup resolves a user's effective model pricing
// for a specific request group from the in-memory PriceBook snapshot and active
// UserPriceOverrides.
//
// Invariants:
//   - Never depends on channel_id: upstream retries within a group never alter
//     customer retail price.
//   - Within the active price book, precedence is:
//     (group, model) > (group, "*") > ("", model) > book default.
//   - PriceBook and matching UserPriceOverrides combine via MIN (best price),
//     never multiplication.
//   - Active reseller customers without an explicit direct PriceBook binding stay at
//     1.0x official base pricing so reseller retail/wholesale settlement applies cleanly.
func ResolveMoziaCustomerPricingForGroup(userId int, groupName string, billingModelName string, originModelName string, isResellerCustomerOpt ...bool) MoziaResolvedCustomerPricing {
	groupName = strings.TrimSpace(groupName)
	billingModelName = strings.TrimSpace(billingModelName)
	originModelName = strings.TrimSpace(originModelName)
	if billingModelName == "" {
		billingModelName = originModelName
	}
	if originModelName == "" {
		originModelName = billingModelName
	}

	snap := GetMoziaPriceBookSnapshot()
	now := time.Now().Unix()

	hasOverride := false
	overrideDiscount := 0.0
	overrideSource := ""
	if userId > 0 {
		if byModel := snap.UserOverrides[userId]; len(byModel) > 0 {
			candidates := make([]string, 0, 3)
			if originModelName != "" {
				candidates = append(candidates, originModelName)
			}
			if billingModelName != "" && billingModelName != originModelName {
				candidates = append(candidates, billingModelName)
			}
			if !slices.Contains(candidates, MoziaPriceBookWildcardModel) {
				candidates = append(candidates, MoziaPriceBookWildcardModel)
			}
			for _, candidate := range candidates {
				for _, ov := range byModel[candidate] {
					if ov.Expired(now) || ov.OfficialDiscount <= 0 {
						continue
					}
					if ov.GroupName != "" && ov.GroupName != groupName {
						continue
					}
					if !hasOverride || ov.OfficialDiscount < overrideDiscount {
						hasOverride = true
						overrideDiscount = ov.OfficialDiscount
						overrideSource = ov.Source
					}
				}
			}
		}
	}

	var bookEntry *MoziaPriceBookCacheEntry
	if userId > 0 {
		if bookID, bound := snap.UserBindings[userId]; bound {
			if candidate := snap.BooksByID[bookID]; candidate != nil && candidate.Book.Enabled {
				bookEntry = candidate
			}
		}
	}
	if bookEntry == nil && snap.DefaultBook != nil && snap.DefaultBook.Book.Enabled {
		isResellerCustomer := false
		if len(isResellerCustomerOpt) > 0 {
			isResellerCustomer = isResellerCustomerOpt[0]
		}
		if !isResellerCustomer {
			bookEntry = snap.DefaultBook
		}
	}

	if bookEntry == nil {
		if hasOverride {
			return MoziaResolvedCustomerPricing{
				Applied:          true,
				Mode:             MoziaPriceBookItemModeOfficialDiscount,
				OfficialFactor:   overrideDiscount,
				HasOverride:      true,
				OverrideDiscount: overrideDiscount,
				OverrideSource:   overrideSource,
			}
		}
		return MoziaResolvedCustomerPricing{
			Applied:        false,
			Mode:           MoziaPriceBookItemModeOfficialDiscount,
			OfficialFactor: 1.0,
		}
	}

	if item, found := lookupPriceBookItem(bookEntry.ItemsByKey, groupName, originModelName, billingModelName); found {
		if item.Mode == MoziaPriceBookItemModeCustomExpr && strings.TrimSpace(item.CustomExpr) != "" {
			return MoziaResolvedCustomerPricing{
				Applied:            true,
				PriceBookId:        bookEntry.Book.Id,
				PriceBookCode:      bookEntry.Book.Code,
				IsDefaultPriceBook: bookEntry.Book.IsDefault,
				Mode:               MoziaPriceBookItemModeCustomExpr,
				OfficialFactor:     1.0,
				CustomExpr:         strings.TrimSpace(item.CustomExpr),
				CustomCurrency:     item.Currency,
				HasOverride:        hasOverride,
				OverrideDiscount:   overrideDiscount,
				OverrideSource:     overrideSource,
			}
		}
		factor := item.OfficialDiscount
		if hasOverride && overrideDiscount < factor {
			factor = overrideDiscount
		}
		return MoziaResolvedCustomerPricing{
			Applied:            hasOverride || !bookEntry.Book.IsDefault || math.Abs(factor-1.0) > 1e-12,
			PriceBookId:        bookEntry.Book.Id,
			PriceBookCode:      bookEntry.Book.Code,
			IsDefaultPriceBook: bookEntry.Book.IsDefault,
			Mode:               MoziaPriceBookItemModeOfficialDiscount,
			OfficialFactor:     factor,
			HasOverride:        hasOverride,
			OverrideDiscount:   overrideDiscount,
			OverrideSource:     overrideSource,
		}
	}

	factor := bookEntry.Book.DefaultOfficialDiscount
	if hasOverride && overrideDiscount < factor {
		factor = overrideDiscount
	}
	return MoziaResolvedCustomerPricing{
		Applied:            hasOverride || !bookEntry.Book.IsDefault || math.Abs(factor-1.0) > 1e-12,
		PriceBookId:        bookEntry.Book.Id,
		PriceBookCode:      bookEntry.Book.Code,
		IsDefaultPriceBook: bookEntry.Book.IsDefault,
		Mode:               MoziaPriceBookItemModeOfficialDiscount,
		OfficialFactor:     factor,
		HasOverride:        hasOverride,
		OverrideDiscount:   overrideDiscount,
		OverrideSource:     overrideSource,
	}
}

// ResolveMoziaGroupDisplayDiscounts returns the viewer's group-level wildcard
// discount factor for each usable group whose effective factor differs from 1.0x.
func ResolveMoziaGroupDisplayDiscounts(userId int, usableGroups map[string]string) map[string]float64 {
	if len(usableGroups) == 0 {
		return nil
	}
	discounts := make(map[string]float64)
	for groupName := range usableGroups {
		resolved := ResolveMoziaCustomerPricingForGroup(userId, groupName, MoziaPriceBookWildcardModel, MoziaPriceBookWildcardModel)
		if resolved.Mode == MoziaPriceBookItemModeCustomExpr {
			continue
		}
		if resolved.OfficialFactor > 0 && math.Abs(resolved.OfficialFactor-1.0) > 1e-9 {
			discounts[groupName] = resolved.OfficialFactor
		}
	}
	if len(discounts) == 0 {
		return nil
	}
	return discounts
}

// GetMoziaCustomerPricingSummary returns customer-safe summary metadata about
// the viewer's active discounts without exposing internal price book names.
// Returns nil when the viewer has no default discount (< 1.0x or != 1.0x) and
// no active effective overrides.
func GetMoziaCustomerPricingSummary(userId int, usableGroupsOpt ...map[string]string) *MoziaCustomerPricingSummary {
	snap := GetMoziaPriceBookSnapshot()
	now := time.Now().Unix()

	var usableGroups map[string]string
	if len(usableGroupsOpt) > 0 {
		usableGroups = usableGroupsOpt[0]
	}

	var bookEntry *MoziaPriceBookCacheEntry
	if userId > 0 {
		if bookID, bound := snap.UserBindings[userId]; bound {
			if candidate := snap.BooksByID[bookID]; candidate != nil && candidate.Book.Enabled {
				bookEntry = candidate
			}
		}
	}
	if bookEntry == nil && snap.DefaultBook != nil && snap.DefaultBook.Book.Enabled {
		bookEntry = snap.DefaultBook
	}

	summary := &MoziaCustomerPricingSummary{}
	if bookEntry != nil {
		summary.DefaultOfficialDiscount = bookEntry.Book.DefaultOfficialDiscount
	}

	if userId > 0 {
		if byModel := snap.UserOverrides[userId]; len(byModel) > 0 {
			bestByKey := make(map[MoziaPriceBookItemKey]*MoziaUserPriceOverride)
			for modelName, list := range byModel {
				for i := range list {
					ov := &list[i]
					if ov.Expired(now) || ov.OfficialDiscount <= 0 {
						continue
					}
					if usableGroups != nil && ov.GroupName != "" {
						if _, ok := usableGroups[ov.GroupName]; !ok {
							continue
						}
					}
					if modelName != MoziaPriceBookWildcardModel {
						shadowed := false
						if ov.GroupName != "" {
							resolved := ResolveMoziaCustomerPricingForGroup(userId, ov.GroupName, modelName, modelName)
							shadowed = resolved.Mode == MoziaPriceBookItemModeOfficialDiscount && resolved.OfficialFactor < ov.OfficialDiscount-1e-9
						} else {
							checked := 0
							shadowed = true
							for groupName := range usableGroups {
								if groupName == "" || groupName == "auto" {
									continue
								}
								checked++
								resolved := ResolveMoziaCustomerPricingForGroup(userId, groupName, modelName, modelName)
								if resolved.Mode != MoziaPriceBookItemModeOfficialDiscount || resolved.OfficialFactor >= ov.OfficialDiscount-1e-9 {
									shadowed = false
									break
								}
							}
							if checked == 0 {
								resolved := ResolveMoziaCustomerPricingForGroup(userId, "", modelName, modelName)
								shadowed = resolved.Mode == MoziaPriceBookItemModeOfficialDiscount && resolved.OfficialFactor < ov.OfficialDiscount-1e-9
							}
						}
						if shadowed {
							continue
						}
					}
					key := MoziaPriceBookItemKey{GroupName: ov.GroupName, ModelName: modelName}
					best := bestByKey[key]
					if best == nil || ov.OfficialDiscount < best.OfficialDiscount ||
						(math.Abs(ov.OfficialDiscount-best.OfficialDiscount) <= 1e-12 &&
							(ov.ExpiresAt == 0 || (best.ExpiresAt > 0 && ov.ExpiresAt > best.ExpiresAt))) {
						bestByKey[key] = ov
					}
				}
			}
			overrides := make([]MoziaCustomerPricingOverrideSummary, 0, len(bestByKey))
			for key, best := range bestByKey {
				overrides = append(overrides, MoziaCustomerPricingOverrideSummary{
					GroupName:        key.GroupName,
					ModelName:        key.ModelName,
					OfficialDiscount: best.OfficialDiscount,
					ExpiresAt:        best.ExpiresAt,
				})
			}
			slices.SortFunc(overrides, func(a, b MoziaCustomerPricingOverrideSummary) int {
				if cmp := strings.Compare(a.GroupName, b.GroupName); cmp != 0 {
					return cmp
				}
				if a.ModelName == MoziaPriceBookWildcardModel && b.ModelName != MoziaPriceBookWildcardModel {
					return -1
				}
				if b.ModelName == MoziaPriceBookWildcardModel && a.ModelName != MoziaPriceBookWildcardModel {
					return 1
				}
				return strings.Compare(a.ModelName, b.ModelName)
			})
			summary.ActiveOverrides = overrides
		}
	}

	hasDiscountDefault := summary.DefaultOfficialDiscount > 0 && summary.DefaultOfficialDiscount < 1.0-1e-9
	if !hasDiscountDefault {
		summary.DefaultOfficialDiscount = 0
	}
	if !hasDiscountDefault && len(summary.ActiveOverrides) == 0 {
		return nil
	}
	return summary
}

// ValidateOfficialDiscountFactor validates a positive official price multiplier.
func ValidateOfficialDiscountFactor(value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > MoziaMaxOfficialDiscountFactor {
		return fmt.Errorf("official_discount must be a finite number in (0, %g]", MoziaMaxOfficialDiscountFactor)
	}
	return nil
}

func NormalizeMoziaPriceBook(book MoziaPriceBook) MoziaPriceBook {
	book.Code = strings.ToLower(strings.TrimSpace(book.Code))
	book.Name = strings.TrimSpace(book.Name)
	book.Kind = strings.ToLower(strings.TrimSpace(book.Kind))
	if book.Kind == "" {
		book.Kind = MoziaPriceBookKindPlatformDirect
	}
	book.Description = strings.TrimSpace(book.Description)
	if book.IsDefault || book.Code == MoziaPlatformDefaultPriceBookCode {
		book.Code = MoziaPlatformDefaultPriceBookCode
		book.Kind = MoziaPriceBookKindPlatformDirect
		book.ResellerId = 0
		book.IsDefault = true
		book.Enabled = true
	}
	return book
}

func ValidateMoziaPriceBook(book MoziaPriceBook) error {
	book = NormalizeMoziaPriceBook(book)
	if !moziaPriceBookCodePattern.MatchString(book.Code) {
		return fmt.Errorf("code must match %s", moziaPriceBookCodePattern.String())
	}
	if book.Name == "" || len(book.Name) > 191 {
		return fmt.Errorf("name is required and must be at most 191 characters")
	}
	if book.Kind != MoziaPriceBookKindPlatformDirect {
		return fmt.Errorf("unsupported price book kind %q", book.Kind)
	}
	if err := ValidateOfficialDiscountFactor(book.DefaultOfficialDiscount); err != nil {
		return fmt.Errorf("default_official_discount: %w", err)
	}
	if len(book.Description) > 10000 {
		return fmt.Errorf("description is too long")
	}
	return nil
}

func NormalizeMoziaPriceBookItem(item MoziaPriceBookItem) MoziaPriceBookItem {
	item.GroupName = strings.TrimSpace(item.GroupName)
	item.ModelName = strings.TrimSpace(item.ModelName)
	item.Mode = strings.ToLower(strings.TrimSpace(item.Mode))
	if item.Mode == "" {
		item.Mode = MoziaPriceBookItemModeOfficialDiscount
	}
	item.Currency = strings.ToUpper(strings.TrimSpace(item.Currency))
	item.CustomExpr = strings.TrimSpace(item.CustomExpr)
	item.Note = strings.TrimSpace(item.Note)
	if item.Mode == MoziaPriceBookItemModeOfficialDiscount {
		item.Currency = ""
		item.CustomExpr = ""
	} else if item.Mode == MoziaPriceBookItemModeCustomExpr {
		if item.Currency == "" {
			item.Currency = "CNY"
		}
		item.OfficialDiscount = 1.0
	}
	return item
}

func ValidateMoziaPriceBookItem(item MoziaPriceBookItem) error {
	item = NormalizeMoziaPriceBookItem(item)
	if len(item.GroupName) > 64 {
		return fmt.Errorf("group_name must be at most 64 characters")
	}
	if item.GroupName == MoziaPriceBookWildcardModel {
		return fmt.Errorf("group_name cannot be '*'; leave empty to match all groups")
	}
	if item.ModelName == "" || len(item.ModelName) > 191 {
		return fmt.Errorf("model_name is required and must be at most 191 characters")
	}
	if item.ModelName == MoziaPriceBookWildcardModel {
		if item.GroupName == "" {
			return fmt.Errorf("wildcard model '*' requires a specific group_name; use default_official_discount for the book fallback")
		}
		if item.Mode != MoziaPriceBookItemModeOfficialDiscount {
			return fmt.Errorf("wildcard model '*' only supports official_discount mode")
		}
	}
	if len(item.Note) > 10000 {
		return fmt.Errorf("note is too long")
	}
	switch item.Mode {
	case MoziaPriceBookItemModeOfficialDiscount:
		return ValidateOfficialDiscountFactor(item.OfficialDiscount)
	case MoziaPriceBookItemModeCustomExpr:
		if item.Currency != "CNY" && item.Currency != "USD" {
			return fmt.Errorf("currency must be CNY or USD")
		}
		if item.CustomExpr == "" || len(item.CustomExpr) > 20000 {
			return fmt.Errorf("custom_expr is required and must be at most 20000 characters")
		}
		if err := billing_setting.SmokeTestAnyBillingExpr(item.ModelName, item.CustomExpr); err != nil {
			return fmt.Errorf("custom_expr invalid: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("mode must be %q or %q", MoziaPriceBookItemModeOfficialDiscount, MoziaPriceBookItemModeCustomExpr)
	}
}

func NormalizeMoziaUserPriceOverride(override MoziaUserPriceOverride) MoziaUserPriceOverride {
	override.GroupName = strings.TrimSpace(override.GroupName)
	override.ModelName = strings.TrimSpace(override.ModelName)
	override.Source = strings.ToLower(strings.TrimSpace(override.Source))
	override.Note = strings.TrimSpace(override.Note)
	if override.ExpiresAt < 0 {
		override.ExpiresAt = 0
	}
	return override
}

func ValidateMoziaUserPriceOverride(override MoziaUserPriceOverride) error {
	override = NormalizeMoziaUserPriceOverride(override)
	if override.UserId <= 0 {
		return fmt.Errorf("user_id must be greater than 0")
	}
	if len(override.GroupName) > 64 {
		return fmt.Errorf("group_name must be at most 64 characters")
	}
	if override.GroupName == MoziaPriceBookWildcardModel {
		return fmt.Errorf("group_name cannot be '*'; leave empty to match all groups")
	}
	if override.ModelName == "" || len(override.ModelName) > 191 {
		return fmt.Errorf("model_name must not be empty")
	}
	if len(override.Source) > 128 || strings.ContainsAny(override.Source, "# \t\n\r") {
		return fmt.Errorf("source must be at most 128 characters without '#' or whitespace")
	}
	if len(override.Note) > 512 {
		return fmt.Errorf("note is too long")
	}
	return ValidateOfficialDiscountFactor(override.OfficialDiscount)
}

func LoadMoziaPriceBookCache() error {
	if DB == nil {
		return nil
	}
	priceBookReloadMu.Lock()
	defer priceBookReloadMu.Unlock()
	var books []MoziaPriceBook
	if err := DB.Order("is_default DESC").Order("id ASC").Find(&books).Error; err != nil {
		return err
	}
	var items []MoziaPriceBookItem
	if err := DB.Order("id ASC").Find(&items).Error; err != nil {
		return err
	}
	var bindings []MoziaUserPriceBookBinding
	if err := DB.Order("id ASC").Find(&bindings).Error; err != nil {
		return err
	}
	now := time.Now().Unix()
	var overrides []MoziaUserPriceOverride
	if err := DB.Where("expires_at = 0 OR expires_at > ?", now).Order("id ASC").Find(&overrides).Error; err != nil {
		return err
	}

	next := emptyMoziaPriceBookSnapshot()
	for i := range books {
		entry := &MoziaPriceBookCacheEntry{
			Book:       books[i],
			ItemsByKey: make(map[MoziaPriceBookItemKey]MoziaPriceBookItem),
		}
		next.BooksByID[books[i].Id] = entry
		if books[i].IsDefault || books[i].Code == MoziaPlatformDefaultPriceBookCode {
			next.DefaultBook = entry
		}
	}
	for _, item := range items {
		if entry := next.BooksByID[item.PriceBookId]; entry != nil {
			key := MoziaPriceBookItemKey{
				GroupName: strings.TrimSpace(item.GroupName),
				ModelName: strings.TrimSpace(item.ModelName),
			}
			item.GroupName = key.GroupName
			item.ModelName = key.ModelName
			entry.ItemsByKey[key] = item
		}
	}
	for _, binding := range bindings {
		if entry := next.BooksByID[binding.PriceBookId]; entry != nil && entry.Book.Enabled {
			next.UserBindings[binding.UserId] = binding.PriceBookId
		}
	}
	for _, ov := range overrides {
		if ov.Expired(now) {
			continue
		}
		byModel := next.UserOverrides[ov.UserId]
		if byModel == nil {
			byModel = make(map[string][]MoziaUserPriceOverride)
			next.UserOverrides[ov.UserId] = byModel
		}
		byModel[ov.ModelName] = append(byModel[ov.ModelName], ov)
	}
	moziaPriceBookCache.Store(next)
	return nil
}

func EnsurePlatformDefaultPriceBook(db *gorm.DB) (*MoziaPriceBook, error) {
	if db == nil {
		return nil, fmt.Errorf("database is not initialized")
	}
	var existing MoziaPriceBook
	err := db.Where("code = ?", MoziaPlatformDefaultPriceBookCode).First(&existing).Error
	if err == nil {
		if !existing.IsDefault || !existing.Enabled {
			existing.IsDefault = true
			existing.Enabled = true
			if saveErr := db.Save(&existing).Error; saveErr != nil {
				return nil, saveErr
			}
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	created := MoziaPriceBook{
		Code:                    MoziaPlatformDefaultPriceBookCode,
		Name:                    MoziaPlatformDefaultPriceBookName,
		Kind:                    MoziaPriceBookKindPlatformDirect,
		ResellerId:              0,
		IsDefault:               true,
		DefaultOfficialDiscount: 1.0,
		Description:             "Default retail price book for direct customers without a dedicated price book (based on official list prices).",
		Enabled:                 true,
	}
	if createErr := db.Create(&created).Error; createErr != nil {
		if retryErr := db.Where("code = ?", MoziaPlatformDefaultPriceBookCode).First(&existing).Error; retryErr == nil {
			return &existing, nil
		}
		return nil, createErr
	}
	return &created, nil
}

// ---------------------------------------------------------------------------
// CRUD operations for PriceBooks, Items, User Bindings, and User Overrides
// ---------------------------------------------------------------------------

func ListMoziaPriceBooks() ([]MoziaPriceBookWithItems, error) {
	var books []MoziaPriceBook
	if err := DB.Order("is_default DESC").Order("id ASC").Find(&books).Error; err != nil {
		return nil, err
	}
	var items []MoziaPriceBookItem
	if err := DB.Order("group_name ASC").Order("model_name ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		PriceBookId int64
		Total       int
	}
	if err := DB.Model(&MoziaUserPriceBookBinding{}).
		Select("price_book_id, COUNT(*) AS total").
		Group("price_book_id").
		Scan(&counts).Error; err != nil {
		return nil, err
	}

	itemsByBook := make(map[int64][]MoziaPriceBookItem, len(books))
	for _, item := range items {
		itemsByBook[item.PriceBookId] = append(itemsByBook[item.PriceBookId], item)
	}
	countByBook := make(map[int64]int, len(counts))
	for _, row := range counts {
		countByBook[row.PriceBookId] = row.Total
	}

	result := make([]MoziaPriceBookWithItems, 0, len(books))
	for _, book := range books {
		bookItems := itemsByBook[book.Id]
		if bookItems == nil {
			bookItems = []MoziaPriceBookItem{}
		}
		result = append(result, MoziaPriceBookWithItems{
			MoziaPriceBook: book,
			Items:          bookItems,
			BoundUsers:     countByBook[book.Id],
		})
	}
	return result, nil
}

func CloneMoziaPriceBook(sourceId int64, book MoziaPriceBook) (*MoziaPriceBookWithItems, error) {
	if sourceId <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	book = NormalizeMoziaPriceBook(book)
	if book.Code == MoziaPlatformDefaultPriceBookCode {
		return nil, ErrMoziaPriceBookCodeConflict
	}
	book.IsDefault = false
	if err := ValidateMoziaPriceBook(book); err != nil {
		return nil, err
	}
	var clonedItems []MoziaPriceBookItem
	err := DB.Transaction(func(tx *gorm.DB) error {
		var source MoziaPriceBook
		if err := tx.First(&source, sourceId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		var count int64
		if err := tx.Model(&MoziaPriceBook{}).Where("code = ?", book.Code).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrMoziaPriceBookCodeConflict
		}
		if err := tx.Create(&book).Error; err != nil {
			return err
		}
		var sourceItems []MoziaPriceBookItem
		if err := tx.Where("price_book_id = ?", source.Id).Order("group_name ASC").Order("model_name ASC").Find(&sourceItems).Error; err != nil {
			return err
		}
		clonedItems = make([]MoziaPriceBookItem, 0, len(sourceItems))
		for _, src := range sourceItems {
			copied := MoziaPriceBookItem{
				PriceBookId:      book.Id,
				GroupName:        src.GroupName,
				ModelName:        src.ModelName,
				Mode:             src.Mode,
				OfficialDiscount: src.OfficialDiscount,
				Currency:         src.Currency,
				CustomExpr:       src.CustomExpr,
				Note:             src.Note,
			}
			if err := tx.Create(&copied).Error; err != nil {
				return err
			}
			clonedItems = append(clonedItems, copied)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &MoziaPriceBookWithItems{
		MoziaPriceBook: book,
		Items:          clonedItems,
		BoundUsers:     0,
	}, nil
}

func CreateMoziaPriceBook(book MoziaPriceBook) (*MoziaPriceBook, error) {
	book = NormalizeMoziaPriceBook(book)
	if book.Code == MoziaPlatformDefaultPriceBookCode {
		return nil, ErrMoziaPriceBookCodeConflict
	}
	book.IsDefault = false
	if err := ValidateMoziaPriceBook(book); err != nil {
		return nil, err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&MoziaPriceBook{}).Where("code = ?", book.Code).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrMoziaPriceBookCodeConflict
		}
		if err := tx.Create(&book).Error; err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &book, nil
}

func UpdateMoziaPriceBook(id int64, patch MoziaPriceBook) (*MoziaPriceBook, error) {
	if id <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	var updated MoziaPriceBook
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing MoziaPriceBook
		if err := lockForUpdate(tx).First(&existing, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		if existing.IsDefault || existing.Code == MoziaPlatformDefaultPriceBookCode {
			if !patch.Enabled {
				return ErrMoziaDefaultPriceBookLocked
			}
			patch.Code = MoziaPlatformDefaultPriceBookCode
			patch.IsDefault = true
			patch.Enabled = true
		} else {
			patch.IsDefault = false
			if strings.TrimSpace(patch.Code) == "" {
				patch.Code = existing.Code
			}
		}
		patch = NormalizeMoziaPriceBook(patch)
		if !existing.IsDefault && patch.Code == MoziaPlatformDefaultPriceBookCode {
			return ErrMoziaPriceBookCodeConflict
		}
		if err := ValidateMoziaPriceBook(patch); err != nil {
			return err
		}
		if patch.Code != existing.Code {
			var count int64
			if err := tx.Model(&MoziaPriceBook{}).Where("code = ? AND id <> ?", patch.Code, existing.Id).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrMoziaPriceBookCodeConflict
			}
		}
		existing.Code = patch.Code
		existing.Name = patch.Name
		existing.DefaultOfficialDiscount = patch.DefaultOfficialDiscount
		existing.Description = patch.Description
		existing.Enabled = patch.Enabled
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		updated = existing

		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &updated, nil
}

func DeleteMoziaPriceBook(id int64) error {
	if id <= 0 {
		return ErrMoziaPriceBookNotFound
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing MoziaPriceBook
		if err := lockForUpdate(tx).First(&existing, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		if existing.IsDefault || existing.Code == MoziaPlatformDefaultPriceBookCode {
			return ErrMoziaDefaultPriceBookLocked
		}
		if err := tx.Where("price_book_id = ?", existing.Id).Delete(&MoziaUserPriceBookBinding{}).Error; err != nil {
			return err
		}
		if err := tx.Where("price_book_id = ?", existing.Id).Delete(&MoziaPriceBookItem{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&existing).Error; err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return nil
}

func UpsertMoziaPriceBookItem(priceBookId int64, item MoziaPriceBookItem) (*MoziaPriceBookItem, error) {
	if priceBookId <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	item.PriceBookId = priceBookId
	item = NormalizeMoziaPriceBookItem(item)
	if err := ValidateMoziaPriceBookItem(item); err != nil {
		return nil, err
	}
	var saved MoziaPriceBookItem
	err := DB.Transaction(func(tx *gorm.DB) error {
		var book MoziaPriceBook
		if err := lockForUpdate(tx).First(&book, priceBookId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		var existing MoziaPriceBookItem
		findErr := lockForUpdate(tx).
			Where("price_book_id = ? AND group_name = ? AND model_name = ?", priceBookId, item.GroupName, item.ModelName).
			First(&existing).Error
		if findErr == nil {
			existing.Mode = item.Mode
			existing.OfficialDiscount = item.OfficialDiscount
			existing.Currency = item.Currency
			existing.CustomExpr = item.CustomExpr
			existing.Note = item.Note
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := tx.Create(&item).Error; err != nil {
				return err
			}
			saved = item
		} else {
			return findErr
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	InvalidatePricingCache()
	return &saved, nil
}

func DeleteMoziaPriceBookItem(priceBookId int64, groupName string, modelName string) (bool, error) {
	groupName = strings.TrimSpace(groupName)
	modelName = strings.TrimSpace(modelName)
	if priceBookId <= 0 || modelName == "" {
		return false, nil
	}
	deleted := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Where("price_book_id = ? AND group_name = ? AND model_name = ?", priceBookId, groupName, modelName).Delete(&MoziaPriceBookItem{})
		if result.Error != nil {
			return result.Error
		}
		deleted = result.RowsAffected > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	if deleted {
		_ = LoadMoziaPriceBookCache()
		InvalidatePricingCache()
	}
	return deleted, nil
}

type MoziaBindingOption struct {
	Id        int64  `json:"id"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	IsDefault bool   `json:"is_default"`
}

func ListMoziaBindingOptions() ([]MoziaBindingOption, error) {
	var options []MoziaBindingOption
	err := DB.Model(&MoziaPriceBook{}).Select("id", "code", "name", "is_default").
		Where("enabled = ? AND kind = ? AND reseller_id = ?", true, MoziaPriceBookKindPlatformDirect, 0).
		Order("is_default DESC").Order("id ASC").Find(&options).Error
	return options, err
}

func ListMoziaUserPriceBookBindings() ([]MoziaUserPriceBookBindingView, error) {
	var bindings []MoziaUserPriceBookBinding
	if err := DB.Order("user_id ASC").Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return []MoziaUserPriceBookBindingView{}, nil
	}
	userIds := make([]int, 0, len(bindings))
	bookIds := make([]int64, 0, len(bindings))
	seenBooks := make(map[int64]struct{}, len(bindings))
	for _, b := range bindings {
		userIds = append(userIds, b.UserId)
		if _, ok := seenBooks[b.PriceBookId]; !ok {
			seenBooks[b.PriceBookId] = struct{}{}
			bookIds = append(bookIds, b.PriceBookId)
		}
	}
	usernames, err := GetUsernamesByIds(userIds)
	if err != nil {
		return nil, err
	}
	var books []MoziaPriceBook
	if err := DB.Where("id IN ?", bookIds).Find(&books).Error; err != nil {
		return nil, err
	}
	bookMap := make(map[int64]MoziaPriceBook, len(books))
	for _, book := range books {
		bookMap[book.Id] = book
	}
	views := make([]MoziaUserPriceBookBindingView, 0, len(bindings))
	for _, b := range bindings {
		book := bookMap[b.PriceBookId]
		views = append(views, MoziaUserPriceBookBindingView{
			MoziaUserPriceBookBinding: b,
			Username:                  usernames[b.UserId],
			PriceBookCode:             book.Code,
			PriceBookName:             book.Name,
		})
	}
	return views, nil
}

func UpsertMoziaUserPriceBookBinding(userId int, priceBookId int64, note string) (*MoziaUserPriceBookBinding, error) {
	if userId <= 0 {
		return nil, fmt.Errorf("user_id must be greater than 0")
	}
	if priceBookId <= 0 {
		return nil, ErrMoziaPriceBookNotFound
	}
	note = strings.TrimSpace(note)
	if len(note) > 512 {
		return nil, fmt.Errorf("note is too long")
	}
	var saved MoziaUserPriceBookBinding
	err := DB.Transaction(func(tx *gorm.DB) error {
		var book MoziaPriceBook
		if err := tx.First(&book, priceBookId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMoziaPriceBookNotFound
			}
			return err
		}
		var existing MoziaUserPriceBookBinding
		findErr := lockForUpdate(tx).Where("user_id = ?", userId).First(&existing).Error
		if findErr == nil {
			existing.PriceBookId = priceBookId
			existing.Note = note
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			created := MoziaUserPriceBookBinding{
				UserId:      userId,
				PriceBookId: priceBookId,
				Note:        note,
			}
			if err := tx.Create(&created).Error; err != nil {
				return err
			}
			saved = created
		} else {
			return findErr
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	return &saved, nil
}

func DeleteMoziaUserPriceBookBinding(userId int) error {
	if userId <= 0 {
		return ErrMoziaPriceBindingNotFound
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Where("user_id = ?", userId).Delete(&MoziaUserPriceBookBinding{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrMoziaPriceBindingNotFound
		}

		return nil
	})
	if err != nil {
		return err
	}
	_ = LoadMoziaPriceBookCache()
	return nil
}

func ListActiveMoziaUserPriceOverrides(userIdFilter int) ([]MoziaUserPriceOverrideView, error) {
	now := time.Now().Unix()
	query := DB.Where("expires_at = 0 OR expires_at > ?", now)
	if userIdFilter > 0 {
		query = query.Where("user_id = ?", userIdFilter)
	}
	var rows []MoziaUserPriceOverride
	if err := query.Order("user_id ASC").Order("group_name ASC").Order("model_name ASC").Order("source ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []MoziaUserPriceOverrideView{}, nil
	}
	userIds := make([]int, 0, len(rows))
	seen := make(map[int]struct{}, len(rows))
	for _, r := range rows {
		if _, ok := seen[r.UserId]; !ok {
			seen[r.UserId] = struct{}{}
			userIds = append(userIds, r.UserId)
		}
	}
	usernames, err := GetUsernamesByIds(userIds)
	if err != nil {
		return nil, err
	}
	views := make([]MoziaUserPriceOverrideView, 0, len(rows))
	for _, r := range rows {
		views = append(views, MoziaUserPriceOverrideView{
			MoziaUserPriceOverride: r,
			Username:               usernames[r.UserId],
		})
	}
	return views, nil
}

func UpsertMoziaUserPriceOverride(override MoziaUserPriceOverride) (*MoziaUserPriceOverride, error) {
	override = NormalizeMoziaUserPriceOverride(override)
	if err := ValidateMoziaUserPriceOverride(override); err != nil {
		return nil, err
	}
	cutoff := time.Now().Unix() - moziaExpiredOverrideRetentionSeconds
	var saved MoziaUserPriceOverride
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at > 0 AND expires_at <= ?", cutoff).Delete(&MoziaUserPriceOverride{}).Error; err != nil {
			return err
		}
		var existing MoziaUserPriceOverride
		findErr := lockForUpdate(tx).
			Where("user_id = ? AND group_name = ? AND model_name = ? AND source = ?", override.UserId, override.GroupName, override.ModelName, override.Source).
			First(&existing).Error
		if findErr == nil {
			existing.OfficialDiscount = override.OfficialDiscount
			existing.ExpiresAt = override.ExpiresAt
			existing.Note = override.Note
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			saved = existing
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := tx.Create(&override).Error; err != nil {
				return err
			}
			saved = override
		} else {
			return findErr
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = LoadMoziaPriceBookCache()
	return &saved, nil
}

func DeleteMoziaUserPriceOverride(userId int, groupName string, modelName string, source string) error {
	groupName = strings.TrimSpace(groupName)
	modelName = strings.TrimSpace(modelName)
	source = strings.ToLower(strings.TrimSpace(source))
	if userId <= 0 || modelName == "" {
		return ErrMoziaPriceOverrideNotFound
	}
	cutoff := time.Now().Unix() - moziaExpiredOverrideRetentionSeconds
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Where("user_id = ? AND group_name = ? AND model_name = ? AND source = ?", userId, groupName, modelName, source).
			Delete(&MoziaUserPriceOverride{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrMoziaPriceOverrideNotFound
		}
		_ = tx.Where("expires_at > 0 AND expires_at <= ?", cutoff).Delete(&MoziaUserPriceOverride{}).Error

		return nil
	})
	if err != nil {
		return err
	}
	_ = LoadMoziaPriceBookCache()
	return nil
}

func GetUsernamesByIds(ids []int) (map[int]string, error) {
	usernames := make(map[int]string)
	if len(ids) == 0 {
		return usernames, nil
	}

	var users []struct {
		Id       int
		Username string
	}
	if err := DB.Model(&User{}).
		Select("id, username").
		Where("id IN ?", ids).
		Find(&users).Error; err != nil {
		return nil, err
	}
	for _, user := range users {
		usernames[user.Id] = user.Username
	}
	return usernames, nil
}

// Tokenpower has no domestic reseller or legacy price foundation tables. Drop
// superseded pre-group unique indexes when upgrading an existing database, seed
// the neutral default without modifying existing group ratios or model prices,
// and warm the in-memory price book cache.
func MigrateMoziaPricingFoundation() error {
	if DB == nil {
		return nil
	}
	if DB.Migrator().HasIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item") {
		if err := DB.Migrator().DropIndex(&MoziaPriceBookItem{}, "uq_mozia_price_book_item"); err != nil {
			return err
		}
	}
	if DB.Migrator().HasIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override") {
		if err := DB.Migrator().DropIndex(&MoziaUserPriceOverride{}, "uq_mozia_user_price_override"); err != nil {
			return err
		}
	}
	if _, err := EnsurePlatformDefaultPriceBook(DB); err != nil {
		return err
	}
	return LoadMoziaPriceBookCache()
}
