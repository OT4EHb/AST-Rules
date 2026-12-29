package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"astrules/internal/hooks"
	"astrules/internal/plugin"
	"astrules/plugins"
)

// TestMain lets the test binary act as a hooks subprocess for {astrules}
// placeholders in built-in plugin manifests.
func TestMain(m *testing.M) {
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "-hook=") || strings.HasPrefix(a, "--hook=") {
			id := strings.SplitN(a, "=", 2)[1]
			if err := hooks.Serve(id, os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func testRegistry(t *testing.T) *plugin.Registry {
	t.Helper()
	reg := plugin.NewRegistry()
	if err := reg.LoadFS(plugins.Embedded, "builtin"); err != nil {
		t.Fatal(err)
	}
	return reg
}

func testOpts() Options {
	return Options{
		Lang:    "lang.c",
		DSLs:    []string{"dsl.bfs"},
		MaxIter: 8,
		Strict:  true,
		DumpAST: true,
	}
}

func TestEndToEndDesugar(t *testing.T) {
	data, err := os.ReadFile("../../example/input.c")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../example/expected.c")
	if err != nil {
		t.Fatal(err)
	}
	out, rep, err := Run(testRegistry(t), testOpts(), string(data))
	if err != nil {
		t.Fatal(err)
	}
	norm := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if norm(out) != norm(string(want)) {
		t.Fatalf("golden mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}
	if strings.Contains(out, "BFS(") || strings.Contains(out, "NULL") || strings.Contains(out, "${") {
		t.Fatalf("DSL, NULL or unexpanded template survived:\n%s", out)
	}
	if strings.Contains(rep.ASTDump, "BFSStatement") {
		t.Fatalf("DSL node survived in final CST")
	}
}

func TestSemanticGuardBlocksShadowing(t *testing.T) {
	src := `
struct Node { int visited; int n; struct Node **neighbors; };
int main() {
    int node = 0;
    struct Node *graph = 0;
    BFS(node in graph) { node->n = 1; }
    return 0;
}
`
	_, _, err := Run(testRegistry(t), testOpts(), src)
	if err == nil {
		t.Fatal("expected failure: BFS introduces a shadowing binding")
	}
	if !strings.Contains(err.Error(), "not valid lang.c") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStrictSemanticDiagnostics(t *testing.T) {
	src := `int main() { struct Node *x = missing; return 0; }`
	_, _, err := Run(testRegistry(t), testOpts(), src)
	if err == nil || !strings.Contains(err.Error(), "semantic check failed") {
		t.Fatalf("expected semantic error, got %v", err)
	}
	opts := testOpts()
	opts.Strict = false
	if _, _, err := Run(testRegistry(t), opts, src); err != nil {
		t.Fatalf("relaxed mode failed: %v", err)
	}
}

func TestShortPluginAliases(t *testing.T) {
	reg := testRegistry(t)
	opts := testOpts()
	opts.Lang = "c"
	opts.DSLs = []string{"bfs"}
	if _, _, err := Run(reg, opts, `struct Node { int n; }; int main() { struct Node *g = 0; BFS(n in g) { return 0; } }`); err != nil {
		t.Fatal(err)
	}
}

func TestDSLRequiresAndConflicts(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("a/plugin.json", `{"api_version":1,"id":"dsl.a","kind":"dsl","name":"A","grammar":"grammar.peg","point":"statement","entry":"AStmt"}`)
	write("a/grammar.peg", `@point statement
@entry AStmt
AStmt <- "A" _ ";"`)
	write("b/plugin.json", `{"api_version":1,"id":"dsl.b","kind":"dsl","name":"B","grammar":"grammar.peg","point":"statement","entry":"BStmt","requires":["dsl.a"],"conflicts":["dsl.c"]}`)
	write("b/grammar.peg", `@point statement
@entry BStmt
BStmt <- "B" _ ";"`)
	write("c/plugin.json", `{"api_version":1,"id":"dsl.c","kind":"dsl","name":"C","grammar":"grammar.peg","point":"statement","entry":"CStmt"}`)
	write("c/grammar.peg", `@point statement
@entry CStmt
CStmt <- "C" _ ";"`)

	reg := testRegistry(t)
	if err := reg.LoadDir(dir); err != nil {
		t.Fatal(err)
	}
	opts := testOpts()
	opts.DSLs = []string{"dsl.b"}
	_, _, err := Run(reg, opts, `int main() { A; B; return 0; }`)
	if err == nil || !strings.Contains(err.Error(), "requires") {
		t.Fatalf("expected requires error, got %v", err)
	}
	opts.DSLs = []string{"dsl.a", "dsl.b", "dsl.c"}
	_, _, err = Run(reg, opts, `int main() { A; B; C; return 0; }`)
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("expected conflicts error, got %v", err)
	}
	opts.DSLs = []string{"dsl.a", "dsl.b"}
	out, _, err := Run(reg, opts, `int main() { A; B; return 0; }`)
	if err == nil {
		t.Fatalf("expected strict failure for surviving DSL nodes, got nil; output=%q", out)
	}
}

func TestUserRulePriorityAndDisable(t *testing.T) {
	data, err := os.ReadFile("../../example/input.c")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	userFile := filepath.Join(dir, "user.meta")
	// User rule overrides plugin rule by ID with higher priority.
	if err := os.WriteFile(userFile, []byte(`
rule lang.c:null_to_zero {
  phase: normalize
  priority: 50
  match: NullLiteral
  replace: 0
}
`), 0644); err != nil {
		t.Fatal(err)
	}
	opts := testOpts()
	opts.Rules = []string{userFile}
	opts.DumpRules = true
	out, rep, err := Run(testRegistry(t), opts, string(data))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rep.RuleDump, "lang.c:null_to_zero") || !strings.Contains(rep.RuleDump, " (user)") {
		t.Fatalf("rule dump missing user override:\n%s", rep.RuleDump)
	}
	want, err := os.ReadFile("../../example/expected.c")
	if err != nil {
		t.Fatal(err)
	}
	norm := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if norm(out) != norm(string(want)) {
		t.Fatal("user override changed output unexpectedly")
	}

	// Disabling normalization keeps NULL in relaxed mode.
	opts.Rules = nil
	opts.DisabledRules = []string{"lang.c:null_to_zero"}
	opts.Strict = false
	out, _, err = Run(testRegistry(t), opts, string(data))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "NULL") {
		t.Fatal("expected NULL to survive when null_to_zero is disabled")
	}
}

func TestCppHooksAndDesugar(t *testing.T) {
	path := "../../example/cpp/input.cpp"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../example/cpp/expected.cpp")
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Lang:       "lang.cpp",
		DSLs:       []string{"dsl.cpp.sync"},
		MaxIter:    8,
		Strict:     true,
		SourcePath: path,
	}
	out, rep, err := Run(testRegistry(t), opts, string(data))
	if err != nil {
		t.Fatal(err)
	}
	norm := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if norm(out) != norm(string(want)) {
		t.Fatalf("C++ golden mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}
	if rep.Changes != 1 || !strings.Contains(rep.Applied[0], "cpp_sync_expand") {
		t.Fatalf("unexpected changes: %+v", rep.Applied)
	}
	if strings.Contains(out, "synchronized (") {
		t.Fatalf("DSL syntax survived:\n%s", out)
	}
	if cxx, err := exec.LookPath("clang++"); err == nil {
		tmp := filepath.Join(t.TempDir(), "generated.cpp")
		if err := os.WriteFile(tmp, []byte(out), 0644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(cxx, "-std=c++17", "-Wall", "-Wextra", "-fsyntax-only", tmp)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generated C++ failed compiler check: %v\n%s", err, data)
		}
	}
}

func TestCppHookPredicateRejectsUnknownValue(t *testing.T) {
	src := `#include <mutex>
int main() {
    std::mutex m;
    synchronized (missing_mutex) { }
    return 0;
}
`
	opts := Options{Lang: "lang.cpp", DSLs: []string{"dsl.cpp.sync"}, MaxIter: 8, Strict: true}
	if _, _, err := Run(testRegistry(t), opts, src); err == nil {
		t.Fatal("expected failure: synchronized argument is not a known value")
	}
}

func TestVerifyPhaseDiagnostics(t *testing.T) {
	dir := t.TempDir()
	userFile := filepath.Join(dir, "checks.meta")
	if err := os.WriteFile(userFile, []byte(`
rule no_null {
  phase: verify
  match: NullLiteral
  generate: NULL found in verified output
}
`), 0644); err != nil {
		t.Fatal(err)
	}
	opts := testOpts()
	opts.Rules = []string{userFile}
	opts.DisabledRules = []string{"lang.c:null_to_zero"}
	_, _, err := Run(testRegistry(t), opts, `int main() { int *p = NULL; return 0; }`)
	if err == nil || !strings.Contains(err.Error(), "NULL found in verified output") {
		t.Fatalf("expected verify diagnostic, got %v", err)
	}
}

