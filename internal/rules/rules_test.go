package rules

import (
	"testing"

	"astrules/internal/peg"
)

func TestParsePatternAndMatch(t *testing.T) {
	pat, err := ParsePattern("BFSStatement(root:Ident graph:Name body:Block)")
	if err != nil {
		t.Fatal(err)
	}
	g, err := peg.ParseGrammar("t.peg", `
BFSStatement <- "BFS" _ root:Ident _ "in" _ graph:Name _ body:Block
Block        <- "{" _ "x" _ "}"
Ident        <- < [a-z]+ >
Name         <- < [a-z]+ >
_            <- [ \t]*
`)
	if err != nil {
		t.Fatal(err)
	}
	src := "BFS node in graph { x }"
	root, err := peg.NewParser(g, src).Parse("BFSStatement")
	if err != nil {
		t.Fatal(err)
	}
	caps, ok := Match(pat, root)
	if !ok {
		t.Fatal("pattern did not match")
	}
	if caps["root"].Text != "node" || caps["graph"].Text != "graph" {
		t.Fatalf("captures = %v, %v", caps["root"], caps["graph"])
	}
}

func TestWherePredicates(t *testing.T) {
	root := &peg.Node{Name: "BFSStatement", Scope: &peg.Scope{Symbols: map[string]*peg.Symbol{
		"graph": {Name: "graph", Kind: "value"},
	}}}
	root.Scope.ID = 1
	graph := &peg.Node{Name: "Name", Text: "graph", Scope: root.Scope}
	node := &peg.Node{Name: "Ident", Text: "node", Scope: root.Scope}
	caps := map[string]*peg.Node{"graph": graph, "root": node}

	ok, err := EvaluateWhere("kind(graph) == value && resolves(graph) == true && resolves(root) == false", root, caps)
	if err != nil || !ok {
		t.Fatalf("expected true, got %v (%v)", ok, err)
	}
	ok, err = EvaluateWhere("resolves(root) == true", root, caps)
	if err != nil || ok {
		t.Fatalf("expected false, got %v (%v)", ok, err)
	}
}

func TestWhereTypePredicate(t *testing.T) {
	root := &peg.Node{Name: "Block", Scope: &peg.Scope{
		ID: 1,
		Symbols: map[string]*peg.Symbol{
			"graph": {Name: "graph", Kind: "value", Type: "struct Node *"},
		},
	}}
	graph := &peg.Node{Name: "Name", Text: "graph", Scope: root.Scope}
	caps := map[string]*peg.Node{"graph": graph}
	ok, err := EvaluateWhere(`text(graph) == "graph" && type(graph) == "struct Node *"`, root, caps)
	if err != nil || !ok {
		t.Fatalf("expected true, got %v (%v)", ok, err)
	}
}

func TestInterpolate(t *testing.T) {
	caps := map[string]*peg.Node{
		"body": {Text: "{ a; b; }"},
		"root": {Text: "node"},
	}
	got := Interpolate("use $root; ${body:inner}; ${body};", caps)
	want := "use node; a; b;; { a; b; };"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestInterpolateInnerDedent(t *testing.T) {
	caps := map[string]*peg.Node{
		"body": {Text: "{\n        first();\n        second();\n    }"},
	}
	got := Interpolate("{\n    guard();\n    ${body:inner}\n}", caps)
	want := "{\n    guard();\n    first();\n    second();\n}"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
