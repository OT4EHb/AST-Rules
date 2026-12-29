package peg

import (
	"strings"
	"testing"
)

func TestGrammarCapturesAndSpans(t *testing.T) {
	g, err := ParseGrammar("test.peg", `
File     <- _ name:Decl _
Decl     <- "let" _ ident:Ident _ "=" _ num:Num
Ident    <- < [a-zA-Z_][a-zA-Z0-9_]* >
Num      <- < [0-9]+ >
_        <- [ \t\r\n]*
`)
	if err != nil {
		t.Fatal(err)
	}
	src := "  let foo = 42  "
	p := NewParser(g, src)
	root, err := p.Parse("File")
	if err != nil {
		t.Fatal(err)
	}
	decl := root.Captures["name"]
	if decl == nil || decl.Name != "Decl" {
		t.Fatalf("expected Decl capture, got %#v", decl)
	}
	if got := decl.Captures["ident"].Text; got != "foo" {
		t.Fatalf("ident = %q", got)
	}
	if got := decl.Captures["num"].Text; got != "42" {
		t.Fatalf("num = %q", got)
	}
	if src[decl.Start:decl.End] != "let foo = 42" {
		t.Fatalf("span = %q", src[decl.Start:decl.End])
	}
}

func TestLeftRecursion(t *testing.T) {
	g, err := ParseGrammar("test.peg", `
Sum  <- Sum _ "+" _ Num / Num
Num  <- < [0-9]+ >
_    <- [ \t]*
`)
	if err != nil {
		t.Fatal(err)
	}
	p := NewParser(g, "1 + 2 + 3 + 4")
	root, err := p.Parse("Sum")
	if err != nil {
		t.Fatal(err)
	}
	if root.Start != 0 || root.End != 13 {
		t.Fatalf("span = %d:%d, want 0:13", root.Start, root.End)
	}
}

func TestCommentsAndTriviaPreserved(t *testing.T) {
	g, err := ParseGrammar("test.peg", `
File   <- _ (Item _)*
Item   <- "a"
_      <- ([ \t\r\n] / Comment)*
Comment<- "//" [^\n]*
`)
	if err != nil {
		t.Fatal(err)
	}
	src := "// hello\na  // world\n"
	root, err := NewParser(g, src).Parse("File")
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Children) != 1 {
		t.Fatalf("children = %d", len(root.Children))
	}
	if root.Children[0].Name != "Item" || root.Children[0].Start != 9 || root.Children[0].End != 10 {
		t.Fatalf("item = %v, span = %d:%d", root.Children[0].Name,
			root.Children[0].Start, root.Children[0].End)
	}
	if strings.Contains(root.Dump(0), "Comment") {
		t.Fatal("silent trivia rule leaked a Comment node into the CST")
	}
}

func TestSemanticPredicateArgument(t *testing.T) {
	g, err := ParseGrammar("test", `X <- t:"int" &{is_type($t)} " " n:[a-z]+`)
	if err != nil {
		t.Fatal(err)
	}
	p := NewParser(g, "int foo")
	p.SymbolKinds = map[string]string{"int": "type"}
	root, err := p.Parse("X")
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Captures) != 2 || root.Captures["t"].Text != "int" {
		t.Fatalf("unexpected captures: %+v", root.Captures)
	}
	p2 := NewParser(g, "int foo")
	// Without symbol information the built-in predicate must reject.
	if _, err := p2.Parse("X"); err == nil {
		t.Fatal("expected predicate failure")
	}
}

func TestUndefinedRuleRejected(t *testing.T) {
	_, err := ParseGrammar("test.peg", "A <- Missing\n")
	if err == nil || !strings.Contains(err.Error(), "undefined rule") {
		t.Fatalf("expected undefined rule error, got %v", err)
	}
}
