package catalog

import (
	"fmt"
	"slices"

	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools/cataloggroup"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools/channel"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools/logsreport"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools/ops"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools/pricingmozia"
	"github.com/QuantumNous/new-api/mcp-server/internal/tools/usertoken"
)

func All() []tools.Definition {
	var all []tools.Definition
	all = append(all, ops.Definitions()...)
	all = append(all, logsreport.Definitions()...)
	all = append(all, pricingmozia.Definitions()...)
	all = append(all, channel.Definitions()...)
	all = append(all, cataloggroup.Definitions()...)
	all = append(all, usertoken.Definitions()...)

	seen := make(map[string]bool, len(all))
	for _, d := range all {
		if seen[d.Spec.Name] {
			panic(fmt.Sprintf("duplicate tool name: %s", d.Spec.Name))
		}
		seen[d.Spec.Name] = true
	}
	return all
}

func Filtered(cfg config.Config) []tools.Definition {
	all := All()
	out := make([]tools.Definition, 0, len(all))
	for _, d := range all {
		if !cfg.Allow.Allows(d.Spec.Level) {
			continue
		}
		if !slices.Contains(cfg.Toolsets, d.Spec.Toolset) {
			continue
		}
		out = append(out, d)
	}
	return out
}

func Manifest(defs []tools.Definition) []tools.Spec {
	specs := make([]tools.Spec, 0, len(defs))
	for _, d := range defs {
		specs = append(specs, d.Spec)
	}
	return specs
}
