package controller

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func GetMoziaPriceBooks(c *gin.Context) {
	if _, err := model.EnsurePlatformDefaultPriceBook(model.DB); err != nil {
		common.ApiError(c, err)
		return
	}
	books, err := model.ListMoziaPriceBooks()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, books)
}

func CreateMoziaPriceBook(c *gin.Context) {
	var request struct {
		Code                    string  `json:"code"`
		Name                    string  `json:"name"`
		DefaultOfficialDiscount float64 `json:"default_official_discount"`
		Description             string  `json:"description"`
		Enabled                 *bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	enabled := true
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	created, err := model.CreateMoziaPriceBook(model.MoziaPriceBook{
		Code:                    request.Code,
		Name:                    request.Name,
		Kind:                    model.MoziaPriceBookKindPlatformDirect,
		DefaultOfficialDiscount: request.DefaultOfficialDiscount,
		Description:             request.Description,
		Enabled:                 enabled,
	})
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "mozia.price_book.create", map[string]any{
		"price_book_id":             created.Id,
		"code":                      created.Code,
		"name":                      created.Name,
		"default_official_discount": created.DefaultOfficialDiscount,
		"enabled":                   created.Enabled,
	})
	common.ApiSuccess(c, created)
}

func UpdateMoziaPriceBook(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var request struct {
		Code                    string  `json:"code"`
		Name                    string  `json:"name"`
		DefaultOfficialDiscount float64 `json:"default_official_discount"`
		Description             string  `json:"description"`
		Enabled                 *bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	enabled := true
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	updated, err := model.UpdateMoziaPriceBook(id, model.MoziaPriceBook{
		Code:                    request.Code,
		Name:                    request.Name,
		DefaultOfficialDiscount: request.DefaultOfficialDiscount,
		Description:             request.Description,
		Enabled:                 enabled,
	})
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "mozia.price_book.update", map[string]any{
		"price_book_id":             updated.Id,
		"code":                      updated.Code,
		"name":                      updated.Name,
		"default_official_discount": updated.DefaultOfficialDiscount,
		"enabled":                   updated.Enabled,
	})
	common.ApiSuccess(c, updated)
}

func CloneMoziaPriceBook(c *gin.Context) {
	sourceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || sourceID <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var request struct {
		Code                    string  `json:"code"`
		Name                    string  `json:"name"`
		DefaultOfficialDiscount float64 `json:"default_official_discount"`
		Description             string  `json:"description"`
		Enabled                 *bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	enabled := true
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	cloned, err := model.CloneMoziaPriceBook(sourceID, model.MoziaPriceBook{
		Code:                    request.Code,
		Name:                    request.Name,
		Kind:                    model.MoziaPriceBookKindPlatformDirect,
		DefaultOfficialDiscount: request.DefaultOfficialDiscount,
		Description:             request.Description,
		Enabled:                 enabled,
	})
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "mozia.price_book.clone", map[string]any{
		"source_price_book_id":      sourceID,
		"price_book_id":             cloned.Id,
		"code":                      cloned.Code,
		"name":                      cloned.Name,
		"default_official_discount": cloned.DefaultOfficialDiscount,
		"cloned_items":              len(cloned.Items),
		"enabled":                   cloned.Enabled,
	})
	common.ApiSuccess(c, cloned)
}

func DeleteMoziaPriceBook(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.DeleteMoziaPriceBook(id); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "mozia.price_book.delete", map[string]any{
		"price_book_id": id,
	})
	common.ApiSuccess(c, nil)
}

func UpsertMoziaPriceBookItem(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var request model.MoziaPriceBookItem
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	saved, err := model.UpsertMoziaPriceBookItem(id, request)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "mozia.price_book.item_upsert", map[string]any{
		"price_book_id":     id,
		"group_name":        saved.GroupName,
		"model_name":        saved.ModelName,
		"mode":              saved.Mode,
		"official_discount": saved.OfficialDiscount,
		"currency":          saved.Currency,
	})
	common.ApiSuccess(c, saved)
}

func DeleteMoziaPriceBookItem(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	groupName := strings.TrimSpace(c.Query("group_name"))
	modelName := strings.TrimSpace(c.Query("model_name"))
	if modelName == "" {
		common.ApiErrorMsg(c, "model_name is required")
		return
	}
	deleted, err := model.DeleteMoziaPriceBookItem(id, groupName, modelName)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "mozia.price_book.item_delete", map[string]any{
		"price_book_id": id,
		"group_name":    groupName,
		"model_name":    modelName,
		"deleted":       deleted,
	})
	common.ApiSuccess(c, gin.H{"deleted": deleted})
}

func GetMoziaUserPriceBookBindings(c *gin.Context) {
	if c.Query("view") == "options" {
		options, err := model.ListMoziaBindingOptions()
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, options)
		return
	}
	bindings, err := model.ListMoziaUserPriceBookBindings()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, bindings)
}

func UpsertMoziaUserPriceBookBinding(c *gin.Context) {
	var request struct {
		UserId      int    `json:"user_id"`
		PriceBookId int64  `json:"price_book_id"`
		Note        string `json:"note"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.UserId <= 0 || request.PriceBookId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if _, err := model.GetUserById(request.UserId, false); err != nil {
		common.ApiErrorMsg(c, "User not found")
		return
	}
	saved, err := model.UpsertMoziaUserPriceBookBinding(request.UserId, request.PriceBookId, request.Note)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAuditFor(c, request.UserId, "mozia.price_book.binding_upsert", map[string]any{
		"price_book_id": saved.PriceBookId,
		"note":          saved.Note,
	})
	common.ApiSuccess(c, saved)
}

func DeleteMoziaUserPriceBookBinding(c *gin.Context) {
	userId, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || userId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.DeleteMoziaUserPriceBookBinding(userId); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAuditFor(c, userId, "mozia.price_book.binding_delete", nil)
	common.ApiSuccess(c, nil)
}

func GetMoziaUserPriceOverrides(c *gin.Context) {
	userIdFilter, _ := strconv.Atoi(strings.TrimSpace(c.Query("user_id")))
	rows, err := model.ListActiveMoziaUserPriceOverrides(userIdFilter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, rows)
}

func UpsertMoziaUserPriceOverride(c *gin.Context) {
	var request model.MoziaUserPriceOverride
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	request = model.NormalizeMoziaUserPriceOverride(request)
	if err := model.ValidateMoziaUserPriceOverride(request); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	if _, err := model.GetUserById(request.UserId, false); err != nil {
		common.ApiErrorMsg(c, "User not found")
		return
	}
	saved, err := model.UpsertMoziaUserPriceOverride(request)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAuditFor(c, saved.UserId, "mozia.user_price_override.upsert", map[string]any{
		"group_name":        saved.GroupName,
		"model_name":        saved.ModelName,
		"official_discount": saved.OfficialDiscount,
		"source":            saved.Source,
		"expires_at":        saved.ExpiresAt,
	})
	common.ApiSuccess(c, saved)
}

func DeleteMoziaUserPriceOverride(c *gin.Context) {
	userId, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || userId <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	groupName := strings.TrimSpace(c.Query("group_name"))
	modelName := strings.TrimSpace(c.Query("model_name"))
	if modelName == "" {
		modelName = strings.TrimSpace(c.Query("model"))
	}
	if modelName == "" {
		common.ApiErrorMsg(c, "model_name is required")
		return
	}
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	if err := model.DeleteMoziaUserPriceOverride(userId, groupName, modelName, source); err != nil {
		if errors.Is(err, model.ErrMoziaPriceOverrideNotFound) {
			common.ApiErrorMsg(c, err.Error())
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, userId, "mozia.user_price_override.delete", map[string]any{
		"group_name": groupName,
		"model_name": modelName,
		"source":     source,
	})
	common.ApiSuccess(c, nil)
}

// GetModelPricingOptions returns only the two public pricing settings required by
// the price-book workspace, never the general system options or credentials.
func GetModelPricingOptions(c *gin.Context) {
	entries, err := common.Marshal(billing_setting.GetOfficialPricingCopy())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, []model.Option{
		{Key: billing_setting.OfficialPricingOptionKey, Value: string(entries)},
		{Key: billing_setting.OfficialUSDRateOptionKey, Value: strconv.FormatFloat(billing_setting.GetEffectiveOfficialUSDRate(), 'f', -1, 64)},
	})
}

func PreviewModelBillingExpr(c *gin.Context) {
	var request model.BillingExprPreviewRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	result := model.PreviewBillingExpression(request)
	common.ApiSuccess(c, result)
}
