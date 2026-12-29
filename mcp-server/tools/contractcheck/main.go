package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/mcp-server/internal/catalog"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
)

type routeRule struct {
	kind  string // "scope", "any", "session", "public"
	scope string
}

type structFieldExpectation struct {
	file       string
	structName string
	jsonFields []string
}

var expectedStructFields = []structFieldExpectation{
	{
		file:       "model/mozia_pricebook.go",
		structName: "MoziaPriceBook",
		jsonFields: []string{"id", "code", "name", "is_default", "default_official_discount", "description", "enabled"},
	},
	{
		file:       "model/mozia_pricebook.go",
		structName: "MoziaPriceBookItem",
		jsonFields: []string{"price_book_id", "group_name", "model_name", "mode", "official_discount", "currency", "custom_expr", "note"},
	},
	{
		file:       "model/mozia_pricebook.go",
		structName: "MoziaUserPriceOverride",
		jsonFields: []string{"user_id", "group_name", "model_name", "source", "official_discount", "expires_at", "note"},
	},
	{
		file:       "model/model_pricing_config.go",
		structName: "ModelPricingChange",
		jsonFields: []string{"model_name", "expected_version", "pricing", "reset"},
	},
	{
		file:       "model/channel.go",
		structName: "Channel",
		jsonFields: []string{"type", "key", "status", "name", "weight", "base_url", "models", "group", "model_mapping", "priority", "tag", "setting", "header_override", "remark"},
	},
	{
		file:       "controller/channel.go",
		structName: "AddChannelRequest",
		jsonFields: []string{"mode", "channel"},
	},
	{
		file:       "model/vendor_meta.go",
		structName: "Vendor",
		jsonFields: []string{"id", "name", "description", "icon", "status", "version"},
	},
	{
		file:       "model/model_meta.go",
		structName: "Model",
		jsonFields: []string{"id", "model_name", "description", "icon", "tags", "vendor_id", "endpoints", "status", "name_rule"},
	},
}

func main() {
	repoDir := flag.String("repo", "..", "Path to the TokenPower (new-api) repository root")
	flag.Parse()

	root, err := filepath.Abs(*repoDir)
	if err != nil {
		fatalf("resolve repo path: %v", err)
	}

	authzPerms, err := parseAuthzPermissions(filepath.Join(root, "service", "authz"))
	if err != nil {
		fatalf("parse service/authz: %v", err)
	}

	rules, err := parseStaticRouteRules(filepath.Join(root, "middleware", "access_token_routes.go"), authzPerms)
	if err != nil {
		fatalf("parse middleware/access_token_routes.go: %v", err)
	}

	if err := parseChannelRoutes(filepath.Join(root, "router", "channel-router.go"), authzPerms, rules); err != nil {
		fatalf("parse router/channel-router.go: %v", err)
	}
	if err := parsePermissionRouteCalls(filepath.Join(root, "router", "mozia-pricing-router.go"), "/api/mozia", authzPerms, rules); err != nil {
		fatalf("parse router/mozia-pricing-router.go: %v", err)
	}
	if err := parsePermissionRouteCalls(filepath.Join(root, "router", "api-router.go"), "/api", authzPerms, rules); err != nil {
		fatalf("parse router/api-router.go: %v", err)
	}
	if err := parsePublicAPIRoutes(filepath.Join(root, "router", "api-router.go"), rules); err != nil {
		fatalf("parse public routes in router/api-router.go: %v", err)
	}

	var failures []string
	declaredSet := make(map[string]bool, len(newapi.AllDeclaredRoutes))
	for _, r := range newapi.AllDeclaredRoutes {
		key := r.Method + " " + r.Path
		declaredSet[key] = true
		rule, ok := rules[key]
		if !ok {
			failures = append(failures, fmt.Sprintf("route missing in TokenPower source: %s (expected scope %q)", key, r.Scope))
			continue
		}
		if r.Scope == "" {
			if rule.kind != "public" && rule.kind != "any" {
				failures = append(failures, fmt.Sprintf("route %s declared public in MCP but requires %s(%q) in TokenPower", key, rule.kind, rule.scope))
			}
			continue
		}
		if rule.kind != "scope" || rule.scope != r.Scope {
			failures = append(failures, fmt.Sprintf("route %s scope mismatch: MCP=%q, TokenPower=%s(%q)", key, r.Scope, rule.kind, rule.scope))
		}
	}

	toolDefs := catalog.All()
	for _, def := range toolDefs {
		if len(def.Spec.Routes) == 0 {
			failures = append(failures, fmt.Sprintf("tool %s declares no routes", def.Spec.Name))
			continue
		}
		for _, r := range def.Spec.Routes {
			key := r.Method + " " + r.Path
			if !declaredSet[key] {
				failures = append(failures, fmt.Sprintf("tool %s uses route %s not listed in newapi.AllDeclaredRoutes", def.Spec.Name, key))
			}
		}
	}

	for _, exp := range expectedStructFields {
		missing, err := checkStructJSONFields(filepath.Join(root, exp.file), exp.structName, exp.jsonFields)
		if err != nil {
			failures = append(failures, fmt.Sprintf("struct check %s.%s failed: %v", exp.file, exp.structName, err))
			continue
		}
		if len(missing) > 0 {
			failures = append(failures, fmt.Sprintf("struct %s.%s missing JSON fields: %s", exp.file, exp.structName, strings.Join(missing, ", ")))
		}
	}

	// Report newly added /api/mozia/* routes not yet covered by MCP as warnings.
	var uncoveredMozia []string
	for key := range rules {
		if strings.Contains(key, " /api/mozia/") && !declaredSet[key] {
			uncoveredMozia = append(uncoveredMozia, key)
		}
	}
	slices.Sort(uncoveredMozia)
	for _, key := range uncoveredMozia {
		fmt.Printf("WARN uncovered Mozia route: %s (scope=%s)\n", key, rules[key].scope)
	}

	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(os.Stderr, "FAIL %s\n", f)
		}
		os.Exit(1)
	}
	fmt.Printf("OK verified %d MCP routes and %d host struct contracts against %s\n", len(newapi.AllDeclaredRoutes), len(expectedStructFields), root)
}

func parseAuthzPermissions(dir string) (map[string]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	consts := map[string]string{}
	perms := map[string]string{}
	fset := token.NewFileSet()
	var parsed []*ast.File
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, af)
		for _, decl := range af.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if unq, err := strconv.Unquote(lit.Value); err == nil {
							consts[name.Name] = unq
						}
					}
				}
			}
		}
	}
	for _, af := range parsed {
		for _, decl := range af.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					cl, ok := vs.Values[i].(*ast.CompositeLit)
					if !ok {
						continue
					}
					id, ok := cl.Type.(*ast.Ident)
					if !ok || id.Name != "Permission" {
						continue
					}
					var res, act string
					for _, elt := range cl.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key := kv.Key.(*ast.Ident).Name
						val := resolveStringExpr(kv.Value, consts)
						if key == "Resource" {
							res = val
						} else if key == "Action" {
							act = val
						}
					}
					if res != "" && act != "" {
						perms[name.Name] = res + ":" + act
					}
				}
			}
		}
	}
	return perms, nil
}

func parseStaticRouteRules(filePath string, authzPerms map[string]string) (map[string]routeRule, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filePath, nil, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]routeRule{}
	for _, decl := range af.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if name.Name != "accessTokenRouteRules" || i >= len(vs.Values) {
					continue
				}
				cl, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range cl.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					keyLit, ok := kv.Key.(*ast.BasicLit)
					if !ok {
						continue
					}
					routeKey, err := strconv.Unquote(keyLit.Value)
					if err != nil {
						continue
					}
					out[routeKey] = parseRuleExpr(kv.Value, authzPerms)
				}
			}
		}
	}
	return out, nil
}

func parseRuleExpr(expr ast.Expr, authzPerms map[string]string) routeRule {
	switch e := expr.(type) {
	case *ast.Ident:
		switch e.Name {
		case "accessTokenAnyRule":
			return routeRule{kind: "any"}
		case "accessTokenSessionRule":
			return routeRule{kind: "session"}
		}
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "accessTokenScopeRule" && len(e.Args) == 1 {
			if lit, ok := e.Args[0].(*ast.BasicLit); ok {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					return routeRule{kind: "scope", scope: s}
				}
			}
			if call, ok := e.Args[0].(*ast.CallExpr); ok && len(call.Args) == 1 {
				if sel, ok := call.Args[0].(*ast.SelectorExpr); ok {
					if scope, found := authzPerms[sel.Sel.Name]; found {
						return routeRule{kind: "scope", scope: scope}
					}
				}
			}
		}
	}
	return routeRule{}
}

func parseChannelRoutes(filePath string, authzPerms map[string]string, out map[string]routeRule) error {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filePath, nil, 0)
	if err != nil {
		return err
	}
	for _, decl := range af.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if name.Name != "channelPermissionRoutes" || i >= len(vs.Values) {
					continue
				}
				cl, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range cl.Elts {
					item, ok := elt.(*ast.CompositeLit)
					if !ok {
						continue
					}
					var method, relPath, perm string
					for _, field := range item.Elts {
						kv, ok := field.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						switch kv.Key.(*ast.Ident).Name {
						case "method":
							method = resolveHTTPMethod(kv.Value)
						case "path":
							relPath = unquoteBasic(kv.Value)
						case "permission":
							if sel, ok := kv.Value.(*ast.SelectorExpr); ok {
								perm = authzPerms[sel.Sel.Name]
							}
						}
					}
					if method != "" && relPath != "" && perm != "" {
						full := joinGinPaths("/api/channel", relPath)
						out[method+" "+full] = routeRule{kind: "scope", scope: perm}
					}
				}
			}
		}
	}
	return nil
}

func parsePermissionRouteCalls(filePath, basePrefix string, authzPerms map[string]string, out map[string]routeRule) error {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filePath, nil, 0)
	if err != nil {
		return err
	}
	ast.Inspect(af, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok || id.Name != "handlePermissionRoute" || len(call.Args) < 4 {
			return true
		}
		method := resolveHTTPMethod(call.Args[1])
		relPath := unquoteBasic(call.Args[2])
		var perm string
		if sel, ok := call.Args[3].(*ast.SelectorExpr); ok {
			perm = authzPerms[sel.Sel.Name]
		}
		if method != "" && relPath != "" && perm != "" {
			out[method+" "+joinGinPaths(basePrefix, relPath)] = routeRule{kind: "scope", scope: perm}
		}
		return true
	})
	return nil
}

func parsePublicAPIRoutes(filePath string, out map[string]routeRule) error {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filePath, nil, 0)
	if err != nil {
		return err
	}
	ast.Inspect(af, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		recv, ok := sel.X.(*ast.Ident)
		if !ok || recv.Name != "apiRouter" {
			return true
		}
		switch sel.Sel.Name {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
			rel := unquoteBasic(call.Args[0])
			if rel != "" {
				key := sel.Sel.Name + " " + joinGinPaths("/api", rel)
				if _, exists := out[key]; !exists {
					out[key] = routeRule{kind: "public"}
				}
			}
		}
		return true
	})
	return nil
}

func checkStructJSONFields(filePath, structName string, expected []string) ([]string, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, filePath, nil, 0)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	matched := false
	for _, decl := range af.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts := spec.(*ast.TypeSpec)
			if ts.Name.Name != structName {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			matched = true
			for _, field := range st.Fields.List {
				if field.Tag == nil {
					continue
				}
				tagVal, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					continue
				}
				jsonTag := reflect.StructTag(tagVal).Get("json")
				name, _, _ := strings.Cut(jsonTag, ",")
				if name != "" && name != "-" {
					found[name] = true
				}
			}
		}
	}
	if !matched {
		return nil, fmt.Errorf("struct %s not found in %s", structName, filePath)
	}
	var missing []string
	for _, f := range expected {
		if !found[f] {
			missing = append(missing, f)
		}
	}
	return missing, nil
}

func resolveStringExpr(expr ast.Expr, consts map[string]string) string {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if s, err := strconv.Unquote(e.Value); err == nil {
			return s
		}
	case *ast.Ident:
		return consts[e.Name]
	}
	return ""
}

func resolveHTTPMethod(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return unquoteBasic(e)
	case *ast.SelectorExpr:
		switch e.Sel.Name {
		case "MethodGet":
			return http.MethodGet
		case "MethodPost":
			return http.MethodPost
		case "MethodPut":
			return http.MethodPut
		case "MethodPatch":
			return http.MethodPatch
		case "MethodDelete":
			return http.MethodDelete
		}
	}
	return ""
}

func unquoteBasic(expr ast.Expr) string {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	s, _ := strconv.Unquote(lit.Value)
	return s
}

func joinGinPaths(absPath, relPath string) string {
	if relPath == "" {
		return absPath
	}
	joined := path.Join(absPath, relPath)
	if relPath[len(relPath)-1] == '/' && joined[len(joined)-1] != '/' {
		return joined + "/"
	}
	return joined
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "contractcheck error: "+format+"\n", args...)
	os.Exit(1)
}
