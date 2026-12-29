package peg

import "strings"

// Node is a node of the concrete syntax tree produced by the PEG interpreter.
// Start and End are byte offsets into the original source (End is exclusive).
type Node struct {
	Name     string
	Start    int
	End      int
	Line     int
	Col      int
	IsToken  bool
	Text     string
	Children []*Node
	Captures map[string]*Node

	// Scope and Sem are filled by the semantic pass.
	Scope *Scope
	Sem   *SemanticInfo
}

// SemanticInfo holds semantic annotations attached to a CST node.
type SemanticInfo struct {
	Symbol   *Symbol
	Kind     string
	Expected string
	Resolved bool
}

// Symbol represents a declaration in a scope.
type Symbol struct {
	Name    string
	Kind    string
	Type    string
	Decl    *Node
	ScopeID int
}

// Scope is a lexical scope built during the semantic pass.
type Scope struct {
	ID      int
	Parent  *Scope
	Symbols map[string]*Symbol
}

// Lookup searches this scope and its parents for name.
func (s *Scope) Lookup(name string) *Symbol {
	for cur := s; cur != nil; cur = cur.Parent {
		if sym, ok := cur.Symbols[name]; ok {
			return sym
		}
	}
	return nil
}

// Source returns the original text covered by the node.
func (n *Node) Source() string {
	if n.IsToken && n.Text != "" {
		return n.Text
	}
	return n.Text
}

// TokenText returns the first token text found in the subtree, trimmed.
func (n *Node) TokenText() string {
	if n == nil {
		return ""
	}
	if n.IsToken {
		return strings.TrimSpace(n.Text)
	}
	for _, c := range n.Children {
		if t := c.TokenText(); t != "" {
			return t
		}
	}
	return strings.TrimSpace(n.Text)
}

// Walk calls fn for every node in pre-order.
func (n *Node) Walk(fn func(*Node)) {
	if n == nil {
		return
	}
	fn(n)
	for _, c := range n.Children {
		c.Walk(fn)
	}
}

// Dump returns an indented human-readable representation of the tree.
func (n *Node) Dump(indent int) string {
	var b strings.Builder
	pad := strings.Repeat("  ", indent)
	kind := "+"
	if n.IsToken {
		kind = "-"
	}
	b.WriteString(pad + kind + " " + n.Name + " [" + itoa(n.Start) + ":" + itoa(n.End) + "]")
	if n.IsToken {
		b.WriteString(" " + strings.ReplaceAll(strings.TrimSpace(n.Text), "\n", "\\n"))
	}
	if n.Sem != nil {
		b.WriteString(" sem{kind=" + n.Sem.Kind + ",resolved=" + boolStr(n.Sem.Resolved) + "}")
	}
	b.WriteString("\n")
	for _, c := range n.Children {
		b.WriteString(c.Dump(indent + 1))
	}
	return b.String()
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
