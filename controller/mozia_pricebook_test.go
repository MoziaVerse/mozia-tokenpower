package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func setupMoziaPriceBookControllerTest(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevRedis := common.RedisEnabled
	prevMainType := common.MainDatabaseType()
	prevLogType := common.LogDatabaseType()
	prevRate := operation_setting.USDExchangeRate
	prevSnap := model.SetMoziaPriceBookSnapshotForTest(nil)

	savedConfig := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		savedConfig[key] = value
		return nil
	}))
	common.OptionMapRWMutex.Lock()
	prevOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()

	dbPath := filepath.Join(t.TempDir(), "mozia-pricebook.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	model.DB = db
	model.LOG_DB = db
	operation_setting.USDExchangeRate = 1.0

	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.AuditLog{},
		&model.SystemTask{},
		&model.User{},
		&model.Channel{},

		&model.MoziaPriceBook{},
		&model.MoziaPriceBookItem{},
		&model.MoziaUserPriceBookBinding{},
		&model.MoziaUserPriceOverride{},
	))

	t.Cleanup(func() {
		model.SetMoziaPriceBookSnapshotForTest(prevSnap)
		operation_setting.USDExchangeRate = prevRate
		_ = config.GlobalConfig.LoadFromDB(savedConfig)
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptionMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.RedisEnabled = prevRedis
		common.SetDatabaseTypes(prevMainType, prevLogType)
	})
	return db
}

func performJSONRequest(
	t *testing.T,
	method string,
	target string,
	params gin.Params,
	body any,
	handler gin.HandlerFunc,
) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = common.Marshal(body)
		require.NoError(t, err)
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(method, target, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Params = params
	handler(ctx)
	return recorder
}

func TestCustomerCatalogChoosesOneWholeQuote(t *testing.T) {
	setupMoziaPriceBookControllerTest(t)
	operation_setting.USDExchangeRate = 7.3
	const official = `tier("official", fixed(0.02))`
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"flat":"tiered_expr","tokens":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"flat":"tier(\"official\", fixed(0.02))","tokens":"tier(\"official\", p * 10 + c * 2)"}`,
	}))
	groups := map[string]float64{"default": 1, "free": 0}
	resolved := model.MoziaResolvedCustomerPricing{Mode: model.MoziaPriceBookItemModeCustomExpr, CustomExpr: `tier("contract", fixed(0.016))`, CustomCurrency: "USD", HasOverride: true, OverrideDiscount: 0.5}
	flat := model.Pricing{ModelName: "flat"}
	flat.ApplyCustomerPricing(groups, resolved)
	assert.Equal(t, official, flat.BillingExpr)
	assert.Equal(t, 0.5, flat.GroupRatio["default"])
	assert.Equal(t, 0.5, flat.CustomerDiscountFactor)
	assert.Equal(t, "user_override", flat.CustomerDiscountSource)
	assert.Zero(t, flat.GroupRatio["free"])
	assert.Equal(t, 1.0, groups["default"])
	resolved.CustomExpr = `tier("contract", p * 2 + c * 8)`
	tokens := model.Pricing{ModelName: "tokens"}
	tokens.ApplyCustomerPricing(groups, resolved)
	assert.True(t, tokens.CompareWholeRequest)
	assert.Equal(t, resolved.CustomExpr, tokens.BillingExpr)
	assert.Zero(t, tokens.CustomerDiscountFactor)
	assert.Equal(t, "custom_expr", tokens.CustomerDiscountSource)

	defaultDisc := model.Pricing{ModelName: "claude-opus-4-7"}
	defaultDisc.ApplyCustomerPricing(groups, model.MoziaResolvedCustomerPricing{
		Applied:            true,
		PriceBookCode:      model.MoziaPlatformDefaultPriceBookCode,
		IsDefaultPriceBook: true,
		Mode:               model.MoziaPriceBookItemModeOfficialDiscount,
		OfficialFactor:     0.35,
	})
	assert.InDelta(t, 0.35, defaultDisc.CustomerDiscountFactor, 1e-9)
	assert.Equal(t, "default_price_book", defaultDisc.CustomerDiscountSource)

	filtered := filterPricingByUsableGroups([]model.Pricing{
		{ModelName: "gpt-image-2", EnableGroup: []string{"default", "private"}},
		{ModelName: "private-only", EnableGroup: []string{"private"}},
	}, map[string]string{"default": "Default group"})
	require.Len(t, filtered, 1)
	assert.Equal(t, []string{"default"}, filtered[0].EnableGroup)
}

func TestMoziaPriceBookControllerCRUDAndScenarioPack(t *testing.T) {
	db := setupMoziaPriceBookControllerTest(t)
	require.NoError(t, db.Create(&model.User{Id: 396, Username: "customer396", Group: "default", Status: common.UserStatusEnabled, AffCode: "U396"}).Error)

	// 1. GET /api/mozia/price-books/ auto-creates platform_default.
	rec := performJSONRequest(t, http.MethodGet, "/api/mozia/price-books/", nil, nil, GetMoziaPriceBooks)
	var listResp struct {
		Success bool                            `json:"success"`
		Data    []model.MoziaPriceBookWithItems `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &listResp))
	require.True(t, listResp.Success)
	require.Len(t, listResp.Data, 1)
	defaultBookID := listResp.Data[0].Id
	assert.True(t, listResp.Data[0].IsDefault)
	options := performJSONRequest(t, http.MethodGet, "/api/mozia/price-books/bindings?view=options", nil, nil, GetMoziaUserPriceBookBindings)
	var choices struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(options.Body.Bytes(), &choices))
	require.Len(t, choices.Data, 1)
	assert.Equal(t, map[string]any{"id": float64(defaultBookID), "name": listResp.Data[0].Name, "code": listResp.Data[0].Code, "is_default": true}, choices.Data[0])

	// Default price book cannot be deleted.
	delDefault := performJSONRequest(t, http.MethodDelete, "/api/mozia/price-books/1", gin.Params{{Key: "id", Value: strconv.FormatInt(defaultBookID, 10)}}, nil, DeleteMoziaPriceBook)
	var errResp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(delDefault.Body.Bytes(), &errResp))
	assert.False(t, errResp.Success)

	// 2. Create KA price book (0.75 default), add 0.62 rule on vendor/video-v1, and bind user 396.
	createRec := performJSONRequest(t, http.MethodPost, "/api/mozia/price-books/", nil, map[string]any{
		"code":                      "ka_vip",
		"name":                      "KA VIP 价目表",
		"default_official_discount": 0.75,
		"description":               "VIP contract",
	}, CreateMoziaPriceBook)
	var createResp struct {
		Success bool                 `json:"success"`
		Data    model.MoziaPriceBook `json:"data"`
	}
	require.NoError(t, common.Unmarshal(createRec.Body.Bytes(), &createResp))
	require.True(t, createResp.Success)
	kaBookID := createResp.Data.Id

	itemRec := performJSONRequest(
		t,
		http.MethodPut,
		"/api/mozia/price-books/items",
		gin.Params{{Key: "id", Value: strconv.FormatInt(kaBookID, 10)}},
		map[string]any{
			"model_name":        "vendor/video-v1",
			"mode":              "official_discount",
			"official_discount": 0.62,
		},
		UpsertMoziaPriceBookItem,
	)
	require.Contains(t, itemRec.Body.String(), `"success":true`)

	bindRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/bindings", nil, map[string]any{
		"user_id":       396,
		"price_book_id": kaBookID,
		"note":          "Enterprise KA",
	}, UpsertMoziaUserPriceBookBinding)
	require.Contains(t, bindRec.Body.String(), `"success":true`)

	assert.InDelta(t, 0.62, model.ResolveMoziaCustomerPricing(396, "vendor/video-v1", "vendor/video-v1").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.75, model.ResolveMoziaCustomerPricing(396, "other-model", "other-model").OfficialFactor, 1e-9)

	// Customer pricing summary exposes only effective customer discounts without internal price book names or notes.
	summary := model.GetMoziaCustomerPricingSummary(396)
	require.NotNil(t, summary)
	assert.InDelta(t, 0.75, summary.DefaultOfficialDiscount, 1e-9)
	assert.Empty(t, summary.ActiveOverrides)
	assert.Nil(t, model.GetMoziaCustomerPricingSummary(0))

	groups := map[string]float64{"default": 2, "free": 0}
	catalog := []model.Pricing{{ModelName: "vendor/video-v1"}, {ModelName: "other-model"}}
	applyCustomerPricing(catalog, groups, 396)
	assert.InDelta(t, 1.24, catalog[0].GroupRatio["default"], 1e-9)
	assert.InDelta(t, 0.62, catalog[0].CustomerDiscountFactor, 1e-9)
	assert.Equal(t, "price_book", catalog[0].CustomerDiscountSource)
	assert.Zero(t, catalog[0].GroupRatio["free"])
	assert.InDelta(t, 1.5, catalog[1].GroupRatio["default"], 1e-9)
	assert.InDelta(t, 0.75, catalog[1].CustomerDiscountFactor, 1e-9)
	assert.Equal(t, "price_book", catalog[1].CustomerDiscountSource)
	assert.Equal(t, 2.0, groups["default"])

	futureUnix := time.Now().Add(24 * time.Hour).Unix()
	packUpsert := performJSONRequest(t, http.MethodPost, "/api/mozia/user-price-overrides/", nil, map[string]any{
		"user_id":           396,
		"model_name":        "vendor/video-v1",
		"official_discount": 0.00001,
		"source":            "scenario_pack:tts",
		"expires_at":        futureUnix,
	}, UpsertMoziaUserPriceOverride)
	require.Contains(t, packUpsert.Body.String(), `"success":true`)
	assert.InDelta(t, 0.00001, model.ResolveMoziaCustomerPricing(396, "vendor/video-v1", "vendor/video-v1").OfficialFactor, 1e-12)
	withOverrideSummary := model.GetMoziaCustomerPricingSummary(396)
	require.NotNil(t, withOverrideSummary)
	require.Len(t, withOverrideSummary.ActiveOverrides, 1)
	assert.Equal(t, "vendor/video-v1", withOverrideSummary.ActiveOverrides[0].ModelName)
	assert.InDelta(t, 0.00001, withOverrideSummary.ActiveOverrides[0].OfficialDiscount, 1e-12)
	assert.Equal(t, futureUnix, withOverrideSummary.ActiveOverrides[0].ExpiresAt)

	// A worse promotional override (0.80) does NOT overwrite or compound with KA's 0.62 after pack deletion!
	delPack := performJSONRequest(
		t,
		http.MethodDelete,
		"/api/mozia/user-price-overrides/396?model_name="+url.QueryEscape("vendor/video-v1")+"&source="+url.QueryEscape("scenario_pack:tts"),
		gin.Params{{Key: "user_id", Value: "396"}},
		nil,
		DeleteMoziaUserPriceOverride,
	)
	require.Contains(t, delPack.Body.String(), `"success":true`)

	worsePromo := performJSONRequest(t, http.MethodPost, "/api/mozia/user-price-overrides/", nil, map[string]any{
		"user_id":           396,
		"model_name":        "vendor/video-v1",
		"official_discount": 0.80,
		"source":            "promo",
	}, UpsertMoziaUserPriceOverride)
	require.Contains(t, worsePromo.Body.String(), `"success":true`)
	// MIN(0.62 KA PriceBook, 0.80 promo) == 0.62, and shadowed 0.80 override is hidden from customer summary.
	assert.InDelta(t, 0.62, model.ResolveMoziaCustomerPricing(396, "vendor/video-v1", "vendor/video-v1").OfficialFactor, 1e-9)
	shadowedSummary := model.GetMoziaCustomerPricingSummary(396)
	require.NotNil(t, shadowedSummary)
	assert.Empty(t, shadowedSummary.ActiveOverrides)
}

func TestMoziaPriceBookGroupDimensionWildcardPrecedenceAndClone(t *testing.T) {
	db := setupMoziaPriceBookControllerTest(t)
	require.NoError(t, db.Create(&model.User{Id: 401, Username: "direct401", Group: "default", Status: common.UserStatusEnabled, AffCode: "U401"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 402, Username: "ka402", Group: "default", Status: common.UserStatusEnabled, AffCode: "U402"}).Error)

	defaultBook, err := model.EnsurePlatformDefaultPriceBook(db)
	require.NoError(t, err)
	defaultID := strconv.FormatInt(defaultBook.Id, 10)

	// Validation guards: group_name="*", ("", "*"), and custom_expr on "*" must be rejected.
	for _, invalid := range []map[string]any{
		{"group_name": "*", "model_name": "claude-opus-4-7", "mode": "official_discount", "official_discount": 0.5},
		{"group_name": "", "model_name": "*", "mode": "official_discount", "official_discount": 0.5},
		{"group_name": "AWS Bedrock", "model_name": "*", "mode": "custom_expr", "currency": "USD", "custom_expr": `tier("bad", p * 2 + c * 8)`},
	} {
		rec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/items", gin.Params{{Key: "id", Value: defaultID}}, invalid, UpsertMoziaPriceBookItem)
		assert.Contains(t, rec.Body.String(), `"success":false`)
	}

	// Configure all 4 precedence levels on platform_default:
	// P1: (Claude优质, claude-opus-4-7) = 0.40
	// P2: (Claude优质, *) = 0.35, (Claude优质(支持蒸馏), *) = 0.45, (AWS Bedrock, *) = 0.64
	// P3: ("", gemini-4-neon) = 0.56
	// P4: book default = 1.0
	for _, rule := range []map[string]any{
		{"group_name": "Claude优质", "model_name": "*", "mode": "official_discount", "official_discount": 0.35},
		{"group_name": "Claude优质", "model_name": "claude-opus-4-7", "mode": "official_discount", "official_discount": 0.40},
		{"group_name": "Claude优质(支持蒸馏)", "model_name": "*", "mode": "official_discount", "official_discount": 0.45},
		{"group_name": "AWS Bedrock", "model_name": "*", "mode": "official_discount", "official_discount": 0.64},
		{"group_name": "", "model_name": "gemini-4-neon", "mode": "official_discount", "official_discount": 0.56},
	} {
		rec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/items", gin.Params{{Key: "id", Value: defaultID}}, rule, UpsertMoziaPriceBookItem)
		require.Contains(t, rec.Body.String(), `"success":true`)
	}

	assert.InDelta(t, 0.40, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-sonnet-4-6", "claude-sonnet-4-6").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.45, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质(支持蒸馏)", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.64, model.ResolveMoziaCustomerPricingForGroup(401, "AWS Bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.56, model.ResolveMoziaCustomerPricingForGroup(401, "Gemini-T3", "gemini-4-neon", "gemini-4-neon").OfficialFactor, 1e-9)
	assert.InDelta(t, 1.00, model.ResolveMoziaCustomerPricingForGroup(401, "default", "gpt-image-2", "gpt-image-2").OfficialFactor, 1e-9)

	// Group-scoped wildcard UserPriceOverride ("AWS Bedrock", "*") = 0.55 applies ONLY to AWS Bedrock.
	ovRec := performJSONRequest(t, http.MethodPost, "/api/mozia/user-price-overrides/", nil, map[string]any{
		"user_id":           401,
		"group_name":        "AWS Bedrock",
		"model_name":        "*",
		"official_discount": 0.55,
		"source":            "promo_campaign",
	}, UpsertMoziaUserPriceOverride)
	require.Contains(t, ovRec.Body.String(), `"success":true`)
	assert.InDelta(t, 0.55, model.ResolveMoziaCustomerPricingForGroup(401, "AWS Bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.40, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-sonnet-4-6", "claude-sonnet-4-6").OfficialFactor, 1e-9)

	// Sidebar group display discounts & per-model ApplyCustomerPricingByGroup reflect each group independently.
	usable := map[string]string{
		"Claude优质":       "Claude",
		"Claude优质(支持蒸馏)": "Claude distill",
		"AWS Bedrock":    "AWS",
		"default":        "Default",
	}
	groupDiscounts := model.ResolveMoziaGroupDisplayDiscounts(401, usable)
	assert.InDelta(t, 0.35, groupDiscounts["Claude优质"], 1e-9)
	assert.InDelta(t, 0.45, groupDiscounts["Claude优质(支持蒸馏)"], 1e-9)
	assert.InDelta(t, 0.55, groupDiscounts["AWS Bedrock"], 1e-9)
	_, hasDefault := groupDiscounts["default"]
	assert.False(t, hasDefault)

	catalog := []model.Pricing{{
		ModelName:   "claude-opus-4-7",
		EnableGroup: []string{"Claude优质", "Claude优质(支持蒸馏)", "AWS Bedrock"},
	}}
	applyCustomerPricing(catalog, map[string]float64{
		"Claude优质":       1,
		"Claude优质(支持蒸馏)": 1,
		"AWS Bedrock":    1,
	}, 401)
	assert.InDelta(t, 0.40, catalog[0].GroupRatio["Claude优质"], 1e-9)
	assert.InDelta(t, 0.45, catalog[0].GroupRatio["Claude优质(支持蒸馏)"], 1e-9)
	assert.InDelta(t, 0.55, catalog[0].GroupRatio["AWS Bedrock"], 1e-9)
	assert.InDelta(t, 0.40, catalog[0].GroupDiscountFactors["Claude优质"], 1e-9)
	assert.InDelta(t, 0.45, catalog[0].GroupDiscountFactors["Claude优质(支持蒸馏)"], 1e-9)
	assert.InDelta(t, 0.55, catalog[0].GroupDiscountFactors["AWS Bedrock"], 1e-9)
	assert.Equal(t, "default_price_book", catalog[0].GroupDiscountSources["Claude优质"])
	assert.Equal(t, "user_override", catalog[0].GroupDiscountSources["AWS Bedrock"])
	assert.InDelta(t, 0.40, catalog[0].CustomerDiscountFactor, 1e-9)

	// Clone platform_default into KA book and verify all 5 items are copied, plus per-group custom_expr works.
	cloneRec := performJSONRequest(t, http.MethodPost, "/api/mozia/price-books/clone", gin.Params{{Key: "id", Value: defaultID}}, map[string]any{
		"code":                      "ka_enterprise",
		"name":                      "KA Enterprise",
		"default_official_discount": 0.9,
		"description":               "Cloned KA book",
	}, CloneMoziaPriceBook)
	var cloneResp struct {
		Success bool                          `json:"success"`
		Data    model.MoziaPriceBookWithItems `json:"data"`
	}
	require.NoError(t, common.Unmarshal(cloneRec.Body.Bytes(), &cloneResp))
	require.True(t, cloneResp.Success)
	require.Len(t, cloneResp.Data.Items, 5)
	kaIDStr := strconv.FormatInt(cloneResp.Data.Id, 10)

	// Add a per-group custom_expr on AWS Bedrock only, bind user 402, and verify mixed GroupBillingOverrides.
	customRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/items", gin.Params{{Key: "id", Value: kaIDStr}}, map[string]any{
		"group_name":  "AWS Bedrock",
		"model_name":  "claude-opus-4-7",
		"mode":        "custom_expr",
		"currency":    "USD",
		"custom_expr": `tier("ka_aws", p * 2.5 + c * 12.5)`,
	}, UpsertMoziaPriceBookItem)
	require.Contains(t, customRec.Body.String(), `"success":true`)
	bindRec := performJSONRequest(t, http.MethodPut, "/api/mozia/price-books/bindings", nil, map[string]any{
		"user_id":       402,
		"price_book_id": cloneResp.Data.Id,
	}, UpsertMoziaUserPriceBookBinding)
	require.Contains(t, bindRec.Body.String(), `"success":true`)

	kaCatalog := []model.Pricing{{
		ModelName:   "claude-opus-4-7",
		EnableGroup: []string{"Claude优质", "AWS Bedrock"},
	}}
	applyCustomerPricing(kaCatalog, map[string]float64{"Claude优质": 1, "AWS Bedrock": 1}, 402)
	assert.Equal(t, "price_book", kaCatalog[0].GroupDiscountSources["Claude优质"])
	assert.Equal(t, "custom_expr", kaCatalog[0].GroupDiscountSources["AWS Bedrock"])
	assert.Equal(t, `tier("ka_aws", p * 2.5 + c * 12.5)`, kaCatalog[0].GroupBillingOverrides["AWS Bedrock"].BillingExpr)
	assert.Empty(t, kaCatalog[0].BillingExpr)

	// Deleting one group's rule leaves sibling group rules intact.
	delRec := performJSONRequest(
		t,
		http.MethodDelete,
		"/api/mozia/price-books/items?group_name="+url.QueryEscape("Claude优质")+"&model_name="+url.QueryEscape("claude-opus-4-7"),
		gin.Params{{Key: "id", Value: defaultID}},
		nil,
		DeleteMoziaPriceBookItem,
	)
	require.Contains(t, delRec.Body.String(), `"deleted":true`)
	// Falls back cleanly to ("Claude优质", "*") = 0.35 while ("AWS Bedrock", "*") stays intact.
	assert.InDelta(t, 0.35, model.ResolveMoziaCustomerPricingForGroup(401, "Claude优质", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
	assert.InDelta(t, 0.55, model.ResolveMoziaCustomerPricingForGroup(401, "AWS Bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)

	// Deleting group-scoped override requires matching group_name.
	delOvRec := performJSONRequest(
		t,
		http.MethodDelete,
		"/api/mozia/user-price-overrides/401?group_name="+url.QueryEscape("AWS Bedrock")+"&model_name=*&source=promo_campaign",
		gin.Params{{Key: "user_id", Value: "401"}},
		nil,
		DeleteMoziaUserPriceOverride,
	)
	require.Contains(t, delOvRec.Body.String(), `"success":true`)
	assert.InDelta(t, 0.64, model.ResolveMoziaCustomerPricingForGroup(401, "AWS Bedrock", "claude-opus-4-7", "claude-opus-4-7").OfficialFactor, 1e-9)
}
