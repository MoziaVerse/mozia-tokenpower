package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"net/http"
)

func registerMoziaPricingRoutes(api *gin.RouterGroup) {
	group := api.Group("/mozia", middleware.AdminAuth())
	handlePermissionRoute(group, http.MethodGet, "/price-books/", authz.ModelPricingRead, controller.GetMoziaPriceBooks)
	handlePermissionRoute(group, http.MethodPost, "/price-books/", authz.ModelPricingWrite, controller.CreateMoziaPriceBook)
	handlePermissionRoute(group, http.MethodPost, "/price-books/:id/clone", authz.ModelPricingWrite, controller.CloneMoziaPriceBook)
	handlePermissionRoute(group, http.MethodPut, "/price-books/:id", authz.ModelPricingWrite, controller.UpdateMoziaPriceBook)
	handlePermissionRoute(group, http.MethodDelete, "/price-books/:id", authz.ModelPricingWrite, controller.DeleteMoziaPriceBook)
	handlePermissionRoute(group, http.MethodPut, "/price-books/:id/items", authz.ModelPricingWrite, controller.UpsertMoziaPriceBookItem)
	handlePermissionRoute(group, http.MethodDelete, "/price-books/:id/items", authz.ModelPricingWrite, controller.DeleteMoziaPriceBookItem)
	handlePermissionRoute(group, http.MethodGet, "/price-books/bindings", authz.UserRatioRead, controller.GetMoziaUserPriceBookBindings)
	handlePermissionRoute(group, http.MethodPut, "/price-books/bindings", authz.UserRatioWrite, controller.UpsertMoziaUserPriceBookBinding)
	handlePermissionRoute(group, http.MethodDelete, "/price-books/bindings/:user_id", authz.UserRatioWrite, controller.DeleteMoziaUserPriceBookBinding)
	handlePermissionRoute(group, http.MethodGet, "/user-price-overrides/", authz.UserRatioRead, controller.GetMoziaUserPriceOverrides)
	handlePermissionRoute(group, http.MethodPost, "/user-price-overrides/", authz.UserRatioWrite, controller.UpsertMoziaUserPriceOverride)
	handlePermissionRoute(group, http.MethodDelete, "/user-price-overrides/:user_id", authz.UserRatioWrite, controller.DeleteMoziaUserPriceOverride)
	handlePermissionRoute(group, http.MethodGet, "/model-pricing/", authz.ModelPricingRead, controller.GetModelPricingOptions)
	handlePermissionRoute(group, http.MethodPost, "/model-pricing/preview-expr", authz.ModelPricingRead, controller.PreviewModelBillingExpr)
}
