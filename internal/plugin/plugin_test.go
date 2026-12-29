package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"astrules/internal/peg"
	"astrules/internal/rules"
	"astrules/internal/sema"
	"astrules/plugins"
)

func builtinRegistry(t *testing.T) *Registry {
	t.Helper()
	r := NewRegistry()
	if err := r.LoadFS(plugins.Embedded, "builtin"); err != nil {
		t.Fatal(err)
	}
	return r
}

func writePlugin(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestComposeExpressionPoint(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "sqr/plugin.json", `{
	  "api_version": 1, "id": "dsl.sqr", "kind": "dsl", "name": "square",
	  "grammar": "grammar.peg", "semantics": "semantics.json",
	  "point": "expression", "entry": "SqrExpr"
	}`)
	writePlugin(t, dir, "sqr/grammar.peg", `@point expression
@entry SqrExpr
SqrExpr <- "sqr" _ "(" _ arg:Expr _ ")"`)
	writePlugin(t, dir, "sqr/semantics.json", `{"scopes":[],"declares":[],"references":[]}`)

	reg := builtinRegistry(t)
	if err := reg.LoadDir(dir); err != nil {
		t.Fatal(err)
	}
	lang, _ := reg.Get("c")
	dsl, _ := reg.Get("sqr")
	g, contract, err := Compose(lang, []*Plugin{dsl})
	if err != nil {
		t.Fatal(err)
	}
	src := `int main() { int x = sqr(3); return 0; }`
	root, err := peg.NewParser(g, src).Parse(lang.Manifest.Start)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	root.Walk(func(n *peg.Node) {
		if n.Name == "SqrExpr" {
			found = true
		}
	})
	if !found {
		t.Fatal("SqrExpr not found in composed CST")
	}
	if len(contract.References) != len(lang.Contract.References) {
		t.Fatalf("contract references = %d, want %d", len(contract.References), len(lang.Contract.References))
	}
}

func TestContractMergeRejectsConflict(t *testing.T) {
	base := &sema.Contract{
		Declares: []sema.DeclRule{{Node: "VarDecl", Name: "$name", Kind: "value"}},
	}
	other := &sema.Contract{
		Declares: []sema.DeclRule{{Node: "VarDecl", Name: "$name", Kind: "type"}},
	}
	if err := base.Merge(other); err == nil || !strings.Contains(err.Error(), "conflicting declaration") {
		t.Fatalf("expected conflict error, got %v", err)
	}
}

func TestUserPluginOverridesBuiltin(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "c/plugin.json", `{
	  "api_version": 1, "id": "lang.c", "kind": "lang", "name": "Custom C",
	  "start": "File", "grammar": "grammar.peg"
	}`)
	writePlugin(t, dir, "c/grammar.peg", `File <- "only-custom"`)
	reg := builtinRegistry(t)
	if err := reg.LoadDir(dir); err != nil {
		t.Fatal(err)
	}
	lang, err := reg.Get("lang.c")
	if err != nil {
		t.Fatal(err)
	}
	if lang.Manifest.Name != "Custom C" {
		t.Fatalf("override failed, got %q", lang.Manifest.Name)
	}
	count := 0
	for _, id := range reg.Languages {
		if id == "lang.c" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("duplicate language entry: %v", reg.Languages)
	}
}

func TestPluginRulesPhasesAndOverride(t *testing.T) {
	reg := builtinRegistry(t)
	lang, err := reg.Get("lang.c")
	if err != nil {
		t.Fatal(err)
	}
	dsl, err := reg.Get("dsl.bfs")
	if err != nil {
		t.Fatal(err)
	}
	// Full merge with default plugin rules.
	merged, err := MergeRules(lang, []*Plugin{dsl}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"dsl.bfs:bfs_expand", "lang.c:null_to_zero"}
	if len(merged) != 2 || merged[0].ID != want[0] || merged[1].ID != want[1] {
		t.Fatalf("merged rule order = %v, want %v", merged, want)
	}
	if merged[0].Phase != rules.PhaseDesugar || merged[1].Phase != rules.PhaseNormalize {
		t.Fatalf("unexpected phases: %s / %s", merged[0].Phase, merged[1].Phase)
	}

	// User rule with the same ID overrides the plugin rule.
	user := []*rules.Rule{{
		ID: "lang.c:null_to_zero", Name: "null_to_zero", Origin: "user", User: true,
		Phase: rules.PhaseNormalize, Priority: 99, Pattern: &rules.Pattern{Kind: rules.PatNode, Name: "NullLiteral"},
		Action: "replace", Text: "NULL_OVERRIDE",
	}}
	merged, err = MergeRules(lang, []*Plugin{dsl}, user, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 2 || merged[0].ID != "dsl.bfs:bfs_expand" || merged[1].Text != "NULL_OVERRIDE" || merged[1].Priority != 99 {
		t.Fatalf("user override failed: %+v", merged)
	}

	// --disable-rule removes by full ID or short name.
	merged, err = MergeRules(lang, []*Plugin{dsl}, nil, []string{"null_to_zero"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged[0].ID != "dsl.bfs:bfs_expand" {
		t.Fatalf("disable-rule failed: %+v", merged)
	}
}

func TestMergeRulesValidationAndConflicts(t *testing.T) {
	reg := builtinRegistry(t)
	lang, _ := reg.Get("lang.c")
	combined, _, err := Compose(lang, nil)
	if err != nil {
		t.Fatal(err)
	}
	bad := []*rules.Rule{{
		ID: "user:typo", Name: "typo", Phase: rules.PhaseNormalize,
		Pattern: &rules.Pattern{Kind: rules.PatNode, Name: "NoSuchNode"},
		Action: "replace", Text: "x",
	}}
	if _, err := MergeRules(lang, nil, bad, nil, combined); err == nil || !strings.Contains(err.Error(), "unknown CST node") {
		t.Fatalf("expected unknown node error, got %v", err)
	}
	// Two plugin rules with same phase/priority/root must be rejected.
	a := &rules.Rule{ID: "dsl.a:r1", Name: "r1", Phase: rules.PhaseDesugar,
		Pattern: &rules.Pattern{Kind: rules.PatNode, Name: "Name"}, Action: "replace", Text: "1"}
	b := &rules.Rule{ID: "dsl.b:r2", Name: "r2", Phase: rules.PhaseDesugar,
		Pattern: &rules.Pattern{Kind: rules.PatNode, Name: "Name"}, Action: "replace", Text: "2"}
	pa := &Plugin{Manifest: Manifest{ID: "dsl.a", Kind: "dsl"}, Rules: []*rules.Rule{a}}
	pb := &Plugin{Manifest: Manifest{ID: "dsl.b", Kind: "dsl"}, Rules: []*rules.Rule{b}}
	if _, err := MergeRules(lang, []*Plugin{pa, pb}, nil, nil, combined); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguity error, got %v", err)
	}
}

func TestOrderDSLsTopological(t *testing.T) {
	a := &Plugin{Manifest: Manifest{ID: "dsl.a", Kind: "dsl"}}
	b := &Plugin{Manifest: Manifest{ID: "dsl.b", Kind: "dsl", Requires: []string{"dsl.a"}}}
	c := &Plugin{Manifest: Manifest{ID: "dsl.c", Kind: "dsl"}}
	got, err := OrderDSLs([]*Plugin{b, c, a})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range got {
		ids = append(ids, p.Manifest.ID)
	}
	if strings.Join(ids, ",") != "dsl.a,dsl.b,dsl.c" {
		t.Fatalf("order = %v", ids)
	}
}

func TestManifestRulesJSONForms(t *testing.T) {
	var single, multi Manifest
	if err := json.Unmarshal([]byte(`{"rules":"rules.meta"}`), &single); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"rules":["a.meta","b.meta"]}`), &multi); err != nil {
		t.Fatal(err)
	}
	if strings.Join(single.Rules, ",") != "rules.meta" || strings.Join(multi.Rules, ",") != "a.meta,b.meta" {
		t.Fatalf("StringList unmarshal: %v / %v", single.Rules, multi.Rules)
	}
}
