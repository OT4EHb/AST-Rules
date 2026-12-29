package peg

import (
	"fmt"
	"sort"
	"strings"
)

// Predicate is a semantic predicate callable from a PEG grammar via &{name} or &{name(arg)}.
type Predicate func(p *Parser, pos int, arg string, caps map[string]*Node) bool

type memoKey struct {
	rule string
	pos  int
}

type result struct {
	end   int
	nodes []*Node
	caps  map[string]*Node
}

// lrState tracks an active rule invocation that may be left-recursive.
type lrState struct {
	called  bool      // a recursive call to the same (rule, pos) occurred
	seed    *result   // current best result during iterative growth (nil = failure)
	derived []memoKey // memo entries computed while this state is active
}

// PredicateHook can answer semantic predicates that the parser doesn't know
// built-in (for example, compiler-backed type/name classification).
type PredicateHook func(name, arg, text string, pos int, caps map[string]*Node) (bool, bool)

// Parser interprets a PEG Grammar over a source string using packrat
// memoization with iterative-seed left-recursion support.
type Parser struct {
	Grammar       *Grammar
	Source        string
	Predicates    map[string]Predicate
	PredicateHook PredicateHook
	SymbolKinds   map[string]string // optional parse-time symbol table (name -> kind)

	memo        map[memoKey]*result
	active      map[memoKey]*lrState
	activeOrder []memoKey

	lineStarts []int
}

// NewParser creates a parser ready to parse src with grammar g.
func NewParser(g *Grammar, src string) *Parser {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &Parser{
		Grammar:    g,
		Source:     src,
		Predicates: map[string]Predicate{},
		memo:       map[memoKey]*result{},
		active:     map[memoKey]*lrState{},
		lineStarts: starts,
	}
}

// Parse parses src starting from startRule and returns the root CST node.
func (p *Parser) Parse(startRule string) (*Node, error) {
	if _, ok := p.Grammar.Rules[startRule]; !ok {
		return nil, fmt.Errorf("unknown start rule %q", startRule)
	}
	r := p.applyRule(startRule, 0)
	if r == nil {
		return nil, fmt.Errorf("parse failed: rule %q did not match", startRule)
	}
	if r.end != len(p.Source) {
		line, col := p.LineCol(r.end)
		return nil, fmt.Errorf("parse failed at %d:%d: unexpected input %q",
			line, col, preview(p.Source[r.end:]))
	}
	if len(r.nodes) == 0 {
		return nil, fmt.Errorf("rule %q produced no CST node", startRule)
	}
	return r.nodes[0], nil
}

func preview(s string) string {
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// LineCol converts a byte offset into 1-based line and column.
func (p *Parser) LineCol(offset int) (int, int) {
	i := sort.SearchInts(p.lineStarts, offset+1) - 1
	if i < 0 {
		i = 0
	}
	return i + 1, offset - p.lineStarts[i] + 1
}

func (p *Parser) makeNode(name string, start, end int, children []*Node, caps map[string]*Node, isToken bool) *Node {
	line, col := p.LineCol(start)
	text := p.Source[start:end]
	if isToken {
		children = nil
	}
	return &Node{
		Name:     name,
		Start:    start,
		End:      end,
		Line:     line,
		Col:      col,
		IsToken:  isToken,
		Text:     text,
		Children: children,
		Captures: caps,
	}
}

func isTerminalExpr(e *Expr) bool {
	return e != nil && (e.Kind == ExprToken || e.Kind == ExprLit)
}

// storeMemo records a memoized result and notifies enclosing active states
// so their left-recursion growth can invalidate dependent results.
func (p *Parser) storeMemo(key memoKey, r *result) {
	p.memo[key] = r
	for _, activeKey := range p.activeOrder {
		st := p.active[activeKey]
		if st != nil && len(st.derived) < 1024 {
			st.derived = append(st.derived, key)
		}
	}
}

func (p *Parser) applyRule(name string, pos int) *result {
	key := memoKey{name, pos}
	if st, ok := p.active[key]; ok {
		st.called = true
		return st.seed // failure on the initial seed, best result during growth
	}
	if entry, ok := p.memo[key]; ok {
		return entry
	}

	expr := p.Grammar.Rules[name]
	st := &lrState{}
	p.active[key] = st
	p.activeOrder = append(p.activeOrder, key)

	ans := p.evalExpr(expr, pos)
	if st.called {
		// Left recursion detected: iteratively grow the seed until the match
		// stops consuming more input.
		keepDerived := append([]memoKey(nil), st.derived...)
		seed := ans
		for {
			st.derived = nil
			st.seed = seed
			st.called = false
			next := p.evalExpr(expr, pos)
			if next == nil || (seed != nil && next.end <= seed.end) {
				break
			}
			for _, d := range keepDerived {
				delete(p.memo, d)
			}
			keepDerived = append([]memoKey(nil), st.derived...)
			seed = next
		}
		st.seed = nil
		st.derived = keepDerived
		ans = seed
	}

	p.activeOrder = p.activeOrder[:len(p.activeOrder)-1]
	delete(p.active, key)

	if ans != nil {
		if IsSilent(name) {
			// Trivia/helper rules do not contribute CST nodes or captures.
			ans = &result{end: ans.end}
		} else {
			ans = &result{
				end:   ans.end,
				nodes: []*Node{p.makeNode(name, pos, ans.end, ans.nodes, ans.caps, isTerminalExpr(expr))},
				caps:  ans.caps,
			}
		}
	}
	p.storeMemo(key, ans)
	return ans
}

func mergeCaps(dst, src map[string]*Node) map[string]*Node {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = map[string]*Node{}
	}
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (p *Parser) evalExpr(e *Expr, pos int) *result {
	return p.evalExprCaps(e, pos, nil)
}

func (p *Parser) evalExprCaps(e *Expr, pos int, inherited map[string]*Node) *result {
	switch e.Kind {
	case ExprRef:
		r := p.applyRule(e.Name, pos)
		if r == nil {
			return nil
		}
		// Captures belong to the rule that declares them; child rule captures
		// stay on the child node instead of leaking into parent captures.
		// The invoking expression may still need named captures for predicates.
		if len(inherited) == 0 || len(r.nodes) == 0 {
			return &result{end: r.end, nodes: r.nodes}
		}
		return &result{end: r.end, nodes: r.nodes}

	case ExprLit:
		if stringsHasPrefix(p.Source[pos:], e.Text) {
			return &result{end: pos + len(e.Text)}
		}
		return nil

	case ExprClass:
		if pos < len(p.Source) && matchClass(e.Text, e.Negated, p.Source[pos]) {
			return &result{end: pos + 1}
		}
		return nil

	case ExprAny:
		if pos < len(p.Source) {
			return &result{end: pos + 1}
		}
		return nil

	case ExprSeq:
		cur := pos
		var nodes []*Node
		var caps map[string]*Node
		for _, child := range e.Children {
			ctx := mergeCaps(inherited, caps)
			r := p.evalExprCaps(child, cur, ctx)
			if r == nil {
				return nil
			}
			cur = r.end
			nodes = append(nodes, r.nodes...)
			caps = mergeCaps(caps, r.caps)
		}
		return &result{end: cur, nodes: nodes, caps: caps}

	case ExprChoice:
		for _, child := range e.Children {
			if r := p.evalExpr(child, pos); r != nil {
				return r
			}
		}
		return nil

	case ExprOpt:
		if r := p.evalExprCaps(e.Children[0], pos, inherited); r != nil {
			return r
		}
		return &result{end: pos}

	case ExprStar:
		cur := pos
		var nodes []*Node
		var caps map[string]*Node
		for {
			r := p.evalExprCaps(e.Children[0], cur, mergeCaps(inherited, caps))
			if r == nil || r.end == cur {
				break
			}
			cur = r.end
			nodes = append(nodes, r.nodes...)
			caps = mergeCaps(caps, r.caps)
		}
		return &result{end: cur, nodes: nodes, caps: caps}

	case ExprPlus:
		first := p.evalExprCaps(e.Children[0], pos, inherited)
		if first == nil {
			return nil
		}
		cur := first.end
		nodes := append([]*Node(nil), first.nodes...)
		caps := mergeCaps(nil, first.caps)
		for {
			r := p.evalExprCaps(e.Children[0], cur, mergeCaps(inherited, caps))
			if r == nil || r.end == cur {
				break
			}
			cur = r.end
			nodes = append(nodes, r.nodes...)
			caps = mergeCaps(caps, r.caps)
		}
		return &result{end: cur, nodes: nodes, caps: caps}

	case ExprAnd:
		if p.evalExprCaps(e.Children[0], pos, inherited) != nil {
			return &result{end: pos}
		}
		return nil

	case ExprNot:
		if p.evalExprCaps(e.Children[0], pos, inherited) == nil {
			return &result{end: pos}
		}
		return nil

	case ExprToken:
		inner := p.evalExprCaps(e.Children[0], pos, inherited)
		if inner == nil {
			return nil
		}
		node := p.makeNode("Token", pos, inner.end, nil, nil, true)
		return &result{end: inner.end, nodes: []*Node{node}, caps: inner.caps}

	case ExprLabel:
		inner := p.evalExprCaps(e.Children[0], pos, inherited)
		if inner == nil {
			return nil
		}
		var captured *Node
		if len(inner.nodes) > 0 {
			captured = inner.nodes[len(inner.nodes)-1]
		} else {
			captured = p.makeNode("Token", pos, inner.end, nil, nil, true)
		}
		caps := mergeCaps(mergeCaps(nil, inner.caps), map[string]*Node{e.Name: captured})
		return &result{end: inner.end, nodes: inner.nodes, caps: caps}

	case ExprSemPred:
		text := p.resolvePredicateArg(e.Arg, pos, inherited)
		if fn, ok := p.Predicates[e.Name]; ok {
			if fn(p, pos, e.Arg, inherited) {
				return &result{end: pos}
			}
			return nil
		}
		if p.PredicateHook != nil {
			if ok, handled := p.PredicateHook(e.Name, e.Arg, text, pos, inherited); handled {
				if ok {
					return &result{end: pos}
				}
				return nil
			}
		}
		if ok, handled := p.builtinPredicate(e.Name, text); handled {
			if ok {
				return &result{end: pos}
			}
			return nil
		}
		return nil
	}
	return nil
}

func (p *Parser) resolvePredicateArg(arg string, pos int, caps map[string]*Node) string {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return ""
	}
	if strings.HasPrefix(arg, "$") {
		name := strings.TrimPrefix(arg, "$")
		if n, ok := caps[name]; ok && n != nil {
			if t := n.TokenText(); strings.TrimSpace(t) != "" {
				return strings.TrimSpace(t)
			}
			return strings.TrimSpace(n.Text)
		}
		return ""
	}
	return strings.Trim(arg, "\"'")
}

// CheckSymbolKind evaluates built-in semantic predicates against the parser's
// local symbol table. The second result reports whether the predicate is known.
func (p *Parser) CheckSymbolKind(name, text string) (bool, bool) {
	return p.builtinPredicate(name, text)
}

func (p *Parser) builtinPredicate(name, text string) (bool, bool) {
	if text == "" || len(p.SymbolKinds) == 0 {
		return false, false
	}
	kind, ok := p.SymbolKinds[text]
	switch name {
	case "is_type":
		return ok && kind == "type", true
	case "is_not_type":
		return !ok || kind != "type", true
	case "is_declared":
		return ok, true
	case "is_value":
		return ok && kind == "value", true
	case "is_function":
		return ok && kind == "function", true
	default:
		return false, false
	}
}

func stringsHasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

func matchClass(class string, negated bool, ch byte) bool {
	found := false
	for i := 0; i < len(class); i++ {
		if i+2 < len(class) && class[i+1] == '-' {
			if class[i] <= ch && ch <= class[i+2] {
				found = true
				break
			}
			i += 2
			continue
		}
		if class[i] == ch {
			found = true
			break
		}
	}
	if negated {
		return !found
	}
	return found
}
