package authz

const (
	ResourceModelPricing = "model_pricing"
	ResourceUserRatio    = "user_ratio"
)

var (
	ModelPricingRead  = Permission{Resource: ResourceModelPricing, Action: ActionRead}
	ModelPricingWrite = Permission{Resource: ResourceModelPricing, Action: ActionWrite}
	UserRatioRead     = Permission{Resource: ResourceUserRatio, Action: ActionRead}
	UserRatioWrite    = Permission{Resource: ResourceUserRatio, Action: ActionWrite}
)

func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceModelPricing,
		LabelKey: "Model Pricing Management",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "Read model pricing", DescriptionKey: "View model prices and billing ratios."},
			{Action: ActionWrite, LabelKey: "Edit model pricing", DescriptionKey: "Change model prices and billing ratios."},
		},
	})
	RegisterResource(ResourceDefinition{
		Resource: ResourceUserRatio,
		LabelKey: "User Billing Ratio Management",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "Read user billing ratios", DescriptionKey: "View user-specific model and channel billing ratios."},
			{Action: ActionWrite, LabelKey: "Edit user billing ratios", DescriptionKey: "Create, update, or remove user-specific billing ratios."},
		},
	})
}
