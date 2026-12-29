package sema

import (
	"fmt"
	"strings"

	"astrules/internal/hooks"
	"astrules/internal/peg"
)

// Resolver supplies external semantic information (types, overloads, imports)
// from a plugin's hooks subprocess. Local declarations always take precedence
// over imported symbols, which take precedence over builtins.
type Resolver interface {
	Symbols() []hooks.Symbol
	Resolve(name string, offset int, node string, captures map[string]string) (kind, typ string, resolves bool, ok bool)
}

// DeclRule describes which capture of a node declares a symbol.
type DeclRule struct {
	Node   string `json:"node"`
	Name   string `json:"name"` // e.g. "$name"
	Kind   string `json:"kind"` // type, value, function, namespace, ...
	Type   string `json:"type,omitempty"`
	InScope string `json:"in_scope,omitempty"` // "inner" (default) or "outer"
}

// RefRule describes which capture of a node references a symbol.
type RefRule struct {
	Node   string `json:"node"`
	Name   string `json:"name"`   // e.g. "$base"
	Expect string `json:"expect"` // expected symbol kind (optional)
}

// Contract is the declarative semantic description of a language or DSL.
type Contract struct {
	Scopes     []string          `json:"scopes"`
	Builtins   map[string]string `json:"builtins,omitempty"` // name -> kind
	Declares   []DeclRule        `json:"declares"`
	References []RefRule         `json:"references"`
}

// Merge combines two contracts, rejecting conflicting rules for the same node.
func (c *Contract) Merge(other *Contract) error {
	if other == nil {
		return nil
	}
	seenScope := map[string]bool{}
	for _, s := range c.Scopes {
		seenScope[s] = true
	}
	for _, s := range other.Scopes {
		if !seenScope[s] {
			c.Scopes = append(c.Scopes, s)
		}
	}
	if c.Builtins == nil && len(other.Builtins) > 0 {
		c.Builtins = map[string]string{}
	}
	for k, v := range other.Builtins {
		if _, ok := c.Builtins[k]; !ok {
			c.Builtins[k] = v
		}
	}
	seenDecl := map[string]bool{}
	for _, d := range c.Declares {
		seenDecl[d.Node+"|"+d.Name] = true
	}
	for _, d := range other.Declares {
		k := d.Node + "|" + d.Name
		if seenDecl[k] {
			return fmt.Errorf("conflicting declaration rule for %s.%s", d.Node, d.Name)
		}
		c.Declares = append(c.Declares, d)
		seenDecl[k] = true
	}
	seenRef := map[string]bool{}
	for _, r := range c.References {
		seenRef[r.Node+"|"+r.Name] = true
	}
	for _, r := range other.References {
		k := r.Node + "|" + r.Name
		if seenRef[k] {
			return fmt.Errorf("conflicting reference rule for %s.%s", r.Node, r.Name)
		}
		c.References = append(c.References, r)
		seenRef[k] = true
	}
	return nil
}

// Result holds the scope tree and semantic diagnostics of a pass.
type Result struct {
	Root        *peg.Node
	Global      *peg.Scope
	Diagnostics []string
	Symbols     []*peg.Symbol
}

// Analyze performs the semantic pass over the CST built by PEG.
// Pass 1 builds the scope tree and collects declarations (hoisted within scopes).
// Pass 2 resolves references against those scopes and annotates nodes.
func Analyze(root *peg.Node, contract *Contract) *Result {
	return AnalyzeWith(root, contract, nil)
}

// AnalyzeWith performs the semantic pass with an optional external resolver.
func AnalyzeWith(root *peg.Node, contract *Contract, resolver Resolver) *Result {
	res := &Result{Root: root}
	if contract == nil {
		contract = &Contract{}
	}
	scopes := map[string]bool{}
	for _, s := range contract.Scopes {
		scopes[s] = true
	}
	decls := map[string][]DeclRule{}
	for _, d := range contract.Declares {
		decls[d.Node] = append(decls[d.Node], d)
	}
	refs := map[string][]RefRule{}
	for _, r := range contract.References {
		refs[r.Node] = append(refs[r.Node], r)
	}

	nextID := 1
	newScope := func(parent *peg.Scope) *peg.Scope {
		s := &peg.Scope{ID: nextID, Parent: parent, Symbols: map[string]*peg.Symbol{}}
		nextID++
		return s
	}
	res.Global = newScope(nil)
	for name, kind := range contract.Builtins {
		res.Global.Symbols[name] = &peg.Symbol{
			Name: name, Kind: kind, ScopeID: res.Global.ID,
		}
	}
	if resolver != nil {
		for _, s := range resolver.Symbols() {
			if s.Name == "" {
				continue
			}
			kind := s.Kind
			if kind == "" {
				kind = "value"
			}
			res.Global.Symbols[s.Name] = &peg.Symbol{
				Name: s.Name, Kind: kind, Type: s.Type, ScopeID: res.Global.ID,
			}
		}
	}

	var collect func(n *peg.Node, sc *peg.Scope)
	collect = func(n *peg.Node, sc *peg.Scope) {
		n.Scope = sc
		inner := sc
		if scopes[n.Name] {
			inner = newScope(sc)
			n.Scope = inner
		}
		// Names introduced by a declaration capture are looked up in the
		// enclosing scope so they can be checked for shadowing by rules.
		declCaps := map[*peg.Node]bool{}
		for _, d := range decls[n.Name] {
			name := captureText(n, d.Name)
			if name == "" {
				continue
			}
			target := inner
			if d.InScope == "outer" {
				target = sc
			}
			sym := &peg.Symbol{
				Name:    name,
				Kind:    d.Kind,
				Type:    captureText(n, d.Type),
				Decl:    n,
				ScopeID: target.ID,
			}
			target.Symbols[name] = sym
			res.Symbols = append(res.Symbols, sym)
			if cap := captureNode(n, d.Name); cap != nil {
				declCaps[cap] = true
			}
		}
		for _, c := range n.Children {
			if declCaps[c] {
				collect(c, sc)
			} else {
				collect(c, inner)
			}
		}
	}
	collect(root, res.Global)

	var resolve func(n *peg.Node)
	resolve = func(n *peg.Node) {
		for _, r := range refs[n.Name] {
			name := captureText(n, r.Name)
			if name == "" {
				continue
			}
			sc := n.Scope
			if sc == nil {
				sc = res.Global
			}
			sym := sc.Lookup(name)
			info := &peg.SemanticInfo{
				Symbol:   sym,
				Expected: r.Expect,
				Resolved: sym != nil,
			}
			if sym != nil {
				info.Kind = sym.Kind
			}
			if sym == nil && resolver != nil {
				caps := map[string]string{}
				for k := range n.Captures {
					caps[k] = captureText(n, "$"+k)
				}
				kind, typ, resolves, ok := resolver.Resolve(name, n.Start, n.Name, caps)
				if ok && resolves {
					info.Resolved = true
					info.Kind = kind
					if info.Kind == "" {
						info.Kind = r.Expect
					}
					if typ != "" {
						// External symbols are represented as synthetic globals.
						info.Symbol = &peg.Symbol{Name: name, Kind: info.Kind, Type: typ, ScopeID: res.Global.ID}
					}
					sym = info.Symbol
				}
			}
			if !info.Resolved && r.Expect != "" {
				info.Kind = r.Expect
				res.Diagnostics = append(res.Diagnostics,
					fmt.Sprintf("%d:%d: unresolved %s %q (expected %s)",
						n.Line, n.Col, r.Expect, name, r.Expect))
			} else if info.Resolved && sym != nil && r.Expect != "" && sym.Kind != r.Expect {
				info.Kind = sym.Kind
				res.Diagnostics = append(res.Diagnostics,
					fmt.Sprintf("%d:%d: %q has kind %s, expected %s",
						n.Line, n.Col, name, sym.Kind, r.Expect))
			} else if info.Resolved && sym == nil && r.Expect != "" && info.Kind != "" && info.Kind != r.Expect {
				res.Diagnostics = append(res.Diagnostics,
					fmt.Sprintf("%d:%d: %q has kind %s, expected %s",
						n.Line, n.Col, name, info.Kind, r.Expect))
			}
			n.Sem = info
		}
		for _, c := range n.Children {
			resolve(c)
		}
	}
	resolve(root)
	return res
}

// captureNode returns the CST node bound to a "$name" capture spec.
func captureNode(n *peg.Node, spec string) *peg.Node {
	if !strings.HasPrefix(spec, "$") || n == nil || n.Captures == nil {
		return nil
	}
	return n.Captures[spec[1:]]
}

// captureText resolves a "$name" reference against a node's named captures.
// An empty or non-$ argument returns the argument as-is.
func captureText(n *peg.Node, spec string) string {
	if spec == "" || n == nil {
		return ""
	}
	if spec == "$self" {
		return n.TokenText()
	}
	if !strings.HasPrefix(spec, "$") {
		return spec
	}
	if n.Captures == nil {
		return ""
	}
	cap, ok := n.Captures[spec[1:]]
	if !ok {
		return ""
	}
	if strings.TrimSpace(cap.Text) != "" {
		return strings.TrimSpace(cap.Text)
	}
	return cap.TokenText()
}

// Lookup returns the symbol visible from a node's scope for name.
func Lookup(n *peg.Node, name string) *peg.Symbol {
	if n == nil || n.Scope == nil {
		return nil
	}
	return n.Scope.Lookup(name)
}

// DumpSymbols prints the collected symbol table for diagnostics.
func (r *Result) DumpSymbols() string {
	var b strings.Builder
	for _, s := range r.Symbols {
		fmt.Fprintf(&b, "scope#%d %-10s %-12s %s\n", s.ScopeID, s.Kind, s.Name, s.Type)
	}
	return b.String()
}
