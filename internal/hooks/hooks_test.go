package hooks

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestHelperHook runs this test binary as a JSON-over-stdio hooks subprocess.
func TestHelperHook(t *testing.T) {
	if os.Getenv("ASTRULES_HOOK_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			fmt.Println(`{"error":"bad request"}`)
			continue
		}
		var resp Response
		switch req.Op {
		case "imports":
			resp.Symbols = []Symbol{{Name: "ext_value", Kind: "value", Type: "int"}}
		case "resolve":
			if req.Text == "ext_value" {
				v := true
				resp.Kind, resp.Type, resp.Resolves = "value", "int", &v
			} else if req.Text == "MyType" {
				v := true
				resp.Kind, resp.Resolves = "type", &v
			} else if req.Text == "unknown_name" {
				v := false
				resp.Resolves = &v
			}
		case "predicate":
			if req.Arg == "is_type" {
				resp.Predicates = map[string]bool{"is_type": req.Text == "MyType"}
			}
		case "hang":
			time.Sleep(5 * time.Second)
		}
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
	}
	os.Exit(0)
}

func helperCommand(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%q -test.run=^TestHelperHook$", exe)
}

func TestClientAndResolver(t *testing.T) {
	t.Setenv("ASTRULES_HOOK_HELPER", "1")
	cmd := helperCommand(t)
	r := NewResolver([]string{cmd}, "input.c", "", "preprocessed", nil)
	defer r.Close()
	if err := r.LoadImports(); err != nil {
		t.Fatal(err)
	}
	if len(r.Symbols()) != 1 || r.Symbols()[0].Name != "ext_value" {
		t.Fatalf("imports = %+v", r.Symbols())
	}
	kind, typ, resolves, ok := r.Resolve("ext_value", 0, "Name", nil)
	if !ok || kind != "value" || typ != "int" || !resolves {
		t.Fatalf("resolve ext_value = %q %q %v %v", kind, typ, resolves, ok)
	}
	kind, _, resolves, ok = r.Resolve("unknown_name", 0, "Name", nil)
	if !ok || resolves || kind != "" {
		t.Fatalf("resolve unknown_name = %q %v %v", kind, resolves, ok)
	}
	if v, ok := r.Predicate("is_type", "MyType", "MyType", 0, nil); !ok || !v {
		t.Fatalf("predicate is_type(MyType) = %v %v", v, ok)
	}
	if v, ok := r.Predicate("is_type", "other", "other", 0, nil); !ok || v {
		t.Fatalf("predicate is_type(other) = %v %v", v, ok)
	}
}

func TestClientTimeout(t *testing.T) {
	t.Setenv("ASTRULES_HOOK_HELPER", "1")
	c := New(helperCommand(t), 150*time.Millisecond)
	defer c.Close()
	_, err := c.Call(Request{Op: "hang"})
	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestParseSourceMap(t *testing.T) {
	pp := "int a;\n# 10 \"input.c\"\nint b;\n# 20 \"input.c\" 1\nint c;\n"
	m := ParseSourceMap(pp, "input.c")
	if got := m.Lines[2]; got != 10 {
		t.Fatalf("line 2 -> %d, want 10", got)
	}
	line, _ := m.Original(2, 5)
	if line != 10 {
		t.Fatalf("Original(2) = %d, want 10", line)
	}
	line, _ = m.Original(3, 5)
	if line != 20 {
		t.Fatalf("Original(3) = %d, want 20", line)
	}
	line, _ = m.Original(4, 1)
	if line != 21 {
		t.Fatalf("Original(4) = %d, want 21", line)
	}
}

func TestPreprocessCommand(t *testing.T) {
	if _, _, err := Preprocess("astrules-no-such-preprocessor {file}", "input.c", "int x;"); err == nil {
		t.Fatal("expected preprocessor failure")
	}
	if args, err := SplitCommand(`clang++ "-std=c++17" -E {file}`); err != nil || len(args) != 4 {
		t.Fatalf("SplitCommand = %v (%v)", args, err)
	}
}
