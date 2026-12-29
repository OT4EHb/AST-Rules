package hooks

import (
	"encoding/json"
	"strings"
	"testing"
)

func escapeJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func unmarshalLine(line string, resp *Response) error {
	return json.Unmarshal([]byte(line), resp)
}

func TestCppHookServer(t *testing.T) {
	pp := `# 1 "input.cpp"
namespace std {
class mutex {
public:
  void lock();
};
}
typedef unsigned long size_t;
int compute(int x);
int total = 0;
`
	in := strings.Join([]string{
		`{"op":"imports","context":"` + escapeJSON(pp) + `"}`,
		`{"op":"resolve","context":"` + escapeJSON(pp) + `","text":"std::mutex"}`,
		`{"op":"resolve","context":"` + escapeJSON(pp) + `","text":"compute"}`,
		`{"op":"predicate","context":"` + escapeJSON(pp) + `","arg":"is_type","text":"std::mutex"}`,
		`{"op":"predicate","context":"` + escapeJSON(pp) + `","arg":"is_type","text":"total"}`,
		`{"op":"predicate","context":"` + escapeJSON(pp) + `","arg":"is_value","text":"total"}`,
	}, "\n") + "\n"
	var out strings.Builder
	if err := Serve("lang.cpp", strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("got %d responses: %s", len(lines), out.String())
	}
	var imports Response
	if err := unmarshalLine(lines[0], &imports); err != nil {
		t.Fatal(err)
	}
	foundMutex, foundCompute := false, false
	for _, s := range imports.Symbols {
		if s.Name == "std::mutex" && s.Kind == "type" {
			foundMutex = true
		}
		if s.Name == "compute" && s.Kind == "function" {
			foundCompute = true
		}
	}
	if !foundMutex || !foundCompute {
		t.Fatalf("imports missing expected symbols: %+v", imports.Symbols)
	}
	var res Response
	if err := unmarshalLine(lines[1], &res); err != nil || res.Kind != "type" || res.Resolves == nil || !*res.Resolves {
		t.Fatalf("resolve std::mutex = %+v (%v)", res, err)
	}
	if err := unmarshalLine(lines[2], &res); err != nil || res.Kind != "function" {
		t.Fatalf("resolve compute = %+v (%v)", res, err)
	}
	var pred Response
	if err := unmarshalLine(lines[3], &pred); err != nil || !pred.Predicates["is_type"] {
		t.Fatalf("is_type(std::mutex) = %+v (%v)", pred, err)
	}
	if err := unmarshalLine(lines[4], &pred); err != nil || pred.Predicates["is_type"] {
		t.Fatalf("is_type(total) = %+v (%v)", pred, err)
	}
	if err := unmarshalLine(lines[5], &pred); err != nil || !pred.Predicates["is_value"] {
		t.Fatalf("is_value(total) = %+v (%v)", pred, err)
	}
	// Subsequent requests may omit context (sent only once per subprocess).
	more := strings.Join([]string{
		`{"op":"imports","context":"` + escapeJSON(pp) + `"}`,
		`{"op":"resolve","text":"std::mutex"}`,
	}, "\n") + "\n"
	out.Reset()
	if err := Serve("lang.cpp", strings.NewReader(more), &out); err != nil {
		t.Fatal(err)
	}
	lines = strings.Split(strings.TrimSpace(out.String()), "\n")
	if err := unmarshalLine(lines[1], &res); err != nil || res.Kind != "type" || res.Resolves == nil || !*res.Resolves {
		t.Fatalf("context reuse resolve = %+v (%v)", res, err)
	}
}
