package newapi

import "net/http"

// Route declares an upstream TokenPower HTTP endpoint and the PAT scope
// required by TokenPower's router/middleware. Every entry here is verified
// against the host repository by tools/contractcheck.
type Route struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Scope  string `json:"scope"` // empty means anonymous/public route (e.g. /api/status)
}

var (
	// Ops & status
	RouteStatus           = Route{Method: http.MethodGet, Path: "/api/status", Scope: ""}
	RouteUserSelf         = Route{Method: http.MethodGet, Path: "/api/user/self", Scope: "profile:read"}
	RouteTelemetryStatus  = Route{Method: http.MethodGet, Path: "/api/system/mozia-telemetry/status", Scope: "ops:read"}
	RouteTelemetrySync    = Route{Method: http.MethodPost, Path: "/api/system/mozia-telemetry/sync-policy", Scope: "ops:write"}
	RouteGroupList        = Route{Method: http.MethodGet, Path: "/api/group/", Scope: "group:read"}
	RouteModelsMissing    = Route{Method: http.MethodGet, Path: "/api/models/missing", Scope: "model:read"}
	RoutePerformanceStats = Route{Method: http.MethodGet, Path: "/api/performance/stats", Scope: "ops:read"}

	// Logs, usage data & audit
	RouteLogsList   = Route{Method: http.MethodGet, Path: "/api/log/", Scope: "log:read"}
	RouteLogsStat   = Route{Method: http.MethodGet, Path: "/api/log/stat", Scope: "log:read"}
	RouteDataAll    = Route{Method: http.MethodGet, Path: "/api/data/", Scope: "log:read"}
	RouteDataByUser = Route{Method: http.MethodGet, Path: "/api/data/users", Scope: "log:read"}
	RouteAuditList  = Route{Method: http.MethodGet, Path: "/api/audit", Scope: "audit:read"}

	// Channels
	RouteChannelList            = Route{Method: http.MethodGet, Path: "/api/channel/", Scope: "channel:read"}
	RouteChannelSearch          = Route{Method: http.MethodGet, Path: "/api/channel/search", Scope: "channel:read"}
	RouteChannelGet             = Route{Method: http.MethodGet, Path: "/api/channel/:id", Scope: "channel:read"}
	RouteChannelTest            = Route{Method: http.MethodGet, Path: "/api/channel/test/:id", Scope: "channel:operate"}
	RouteChannelStatusUpdate    = Route{Method: http.MethodPost, Path: "/api/channel/:id/status", Scope: "channel:operate"}
	RouteChannelStatusBatch     = Route{Method: http.MethodPost, Path: "/api/channel/status/batch", Scope: "channel:operate"}
	RouteChannelFetchModelsByID = Route{Method: http.MethodGet, Path: "/api/channel/fetch_models/:id", Scope: "channel:operate"}
	RouteChannelFixAbilities    = Route{Method: http.MethodPost, Path: "/api/channel/fix", Scope: "channel:operate"}
	RouteChannelCreate          = Route{Method: http.MethodPost, Path: "/api/channel/", Scope: "channel:sensitive_write"}
	RouteChannelCopy            = Route{Method: http.MethodPost, Path: "/api/channel/copy/:id", Scope: "channel:sensitive_write"}
	RouteChannelUpdate          = Route{Method: http.MethodPut, Path: "/api/channel/", Scope: "channel:write"}
	RouteChannelDelete          = Route{Method: http.MethodDelete, Path: "/api/channel/:id", Scope: "channel:sensitive_write"}
	RouteChannelDeleteBatch     = Route{Method: http.MethodPost, Path: "/api/channel/batch", Scope: "channel:sensitive_write"}
	RouteChannelPriorityOrder   = Route{Method: http.MethodGet, Path: "/api/channel/priority/order", Scope: "channel:read"}
	RouteChannelPriorityReorder = Route{Method: http.MethodPost, Path: "/api/channel/priority/reorder", Scope: "channel:write"}

	// Mozia price books & overrides
	RouteMoziaPriceBooksList      = Route{Method: http.MethodGet, Path: "/api/mozia/price-books/", Scope: "model_pricing:read"}
	RouteMoziaPriceBookCreate     = Route{Method: http.MethodPost, Path: "/api/mozia/price-books/", Scope: "model_pricing:write"}
	RouteMoziaPriceBookUpdate     = Route{Method: http.MethodPut, Path: "/api/mozia/price-books/:id", Scope: "model_pricing:write"}
	RouteMoziaPriceBookClone      = Route{Method: http.MethodPost, Path: "/api/mozia/price-books/:id/clone", Scope: "model_pricing:write"}
	RouteMoziaPriceBookItemUpsert = Route{Method: http.MethodPut, Path: "/api/mozia/price-books/:id/items", Scope: "model_pricing:write"}
	RouteMoziaPriceBookItemDelete = Route{Method: http.MethodDelete, Path: "/api/mozia/price-books/:id/items", Scope: "model_pricing:write"}
	RouteMoziaBindingsList        = Route{Method: http.MethodGet, Path: "/api/mozia/price-books/bindings", Scope: "user_ratio:read"}
	RouteMoziaBindingUpsert       = Route{Method: http.MethodPut, Path: "/api/mozia/price-books/bindings", Scope: "user_ratio:write"}
	RouteMoziaBindingDelete       = Route{Method: http.MethodDelete, Path: "/api/mozia/price-books/bindings/:user_id", Scope: "user_ratio:write"}
	RouteMoziaOverridesList       = Route{Method: http.MethodGet, Path: "/api/mozia/user-price-overrides/", Scope: "user_ratio:read"}
	RouteMoziaOverrideUpsert      = Route{Method: http.MethodPost, Path: "/api/mozia/user-price-overrides/", Scope: "user_ratio:write"}
	RouteMoziaOverrideDelete      = Route{Method: http.MethodDelete, Path: "/api/mozia/user-price-overrides/:user_id", Scope: "user_ratio:write"}
	RouteMoziaModelPricingOpts    = Route{Method: http.MethodGet, Path: "/api/mozia/model-pricing/", Scope: "model_pricing:read"}
	RouteMoziaPreviewExpr         = Route{Method: http.MethodPost, Path: "/api/mozia/model-pricing/preview-expr", Scope: "model_pricing:read"}

	// Options & base model pricing
	RouteOptionList          = Route{Method: http.MethodGet, Path: "/api/option/", Scope: "option:read"}
	RouteOptionUpdate        = Route{Method: http.MethodPut, Path: "/api/option/", Scope: "option:write"}
	RouteModelPricingGet     = Route{Method: http.MethodGet, Path: "/api/option/model_pricing", Scope: "option:read"}
	RouteModelPricingPatch   = Route{Method: http.MethodPatch, Path: "/api/option/model_pricing", Scope: "option:write"}
	RouteModelPricingPreview = Route{Method: http.MethodPost, Path: "/api/option/model_pricing/preview", Scope: "option:read"}

	// Vendors & model catalog metadata
	RouteVendorList   = Route{Method: http.MethodGet, Path: "/api/vendors/", Scope: "model:read"}
	RouteVendorSearch = Route{Method: http.MethodGet, Path: "/api/vendors/search", Scope: "model:read"}
	RouteVendorCreate = Route{Method: http.MethodPost, Path: "/api/vendors/", Scope: "model:write"}
	RouteVendorUpdate = Route{Method: http.MethodPut, Path: "/api/vendors/", Scope: "model:write"}
	RouteModelList    = Route{Method: http.MethodGet, Path: "/api/models/", Scope: "model:read"}
	RouteModelSearch  = Route{Method: http.MethodGet, Path: "/api/models/search", Scope: "model:read"}
	RouteModelCreate  = Route{Method: http.MethodPost, Path: "/api/models/", Scope: "model:write"}
	RouteModelUpdate  = Route{Method: http.MethodPut, Path: "/api/models/", Scope: "model:write"}

	// Users (optional toolset)
	RouteUserSearch = Route{Method: http.MethodGet, Path: "/api/user/search", Scope: "user:read"}
	RouteUserGet    = Route{Method: http.MethodGet, Path: "/api/user/:id", Scope: "user:read"}
	RouteUserCreate = Route{Method: http.MethodPost, Path: "/api/user/", Scope: "user:write"}
	RouteUserUpdate = Route{Method: http.MethodPut, Path: "/api/user/", Scope: "user:write"}
)

// AllDeclaredRoutes lists every route constant used by tools so contractcheck
// can verify 100% of them against the TokenPower source tree.
var AllDeclaredRoutes = []Route{
	RouteStatus, RouteUserSelf, RouteTelemetryStatus, RouteTelemetrySync, RouteGroupList, RouteModelsMissing, RoutePerformanceStats,
	RouteLogsList, RouteLogsStat, RouteDataAll, RouteDataByUser, RouteAuditList,
	RouteChannelList, RouteChannelSearch, RouteChannelGet, RouteChannelTest, RouteChannelStatusUpdate, RouteChannelStatusBatch,
	RouteChannelFetchModelsByID, RouteChannelFixAbilities, RouteChannelCreate, RouteChannelCopy, RouteChannelUpdate,
	RouteChannelDelete, RouteChannelDeleteBatch, RouteChannelPriorityOrder, RouteChannelPriorityReorder,
	RouteMoziaPriceBooksList, RouteMoziaPriceBookCreate, RouteMoziaPriceBookUpdate, RouteMoziaPriceBookClone,
	RouteMoziaPriceBookItemUpsert, RouteMoziaPriceBookItemDelete, RouteMoziaBindingsList, RouteMoziaBindingUpsert,
	RouteMoziaBindingDelete, RouteMoziaOverridesList, RouteMoziaOverrideUpsert, RouteMoziaOverrideDelete,
	RouteMoziaModelPricingOpts, RouteMoziaPreviewExpr,
	RouteOptionList, RouteOptionUpdate, RouteModelPricingGet, RouteModelPricingPatch, RouteModelPricingPreview,
	RouteVendorList, RouteVendorSearch, RouteVendorCreate, RouteVendorUpdate,
	RouteModelList, RouteModelSearch, RouteModelCreate, RouteModelUpdate,
	RouteUserSearch, RouteUserGet, RouteUserCreate, RouteUserUpdate,
}
