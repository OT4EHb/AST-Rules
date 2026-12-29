package peg

import (
	"fmt"
	"sort"
	"strings"
)

// Grammar is a set of named PEG expressions plus extension metadata.
type Grammar struct {
	Rules    map[string]*Expr
	Order    []string
	Points   map[string]string // point name -> base rule name (@point)
	Entry    string            // @entry rule name for DSL plugins
	Injected []string          // common rules added by InjectCommon (skipped on compose)
	Filename string
}

type ExprKind int

const (
	ExprRef ExprKind = iota
	ExprLit
	ExprClass
	ExprAny
	ExprSeq
	ExprChoice
	ExprOpt
	ExprStar
	ExprPlus
	ExprAnd
	ExprNot
	ExprToken
	ExprLabel
	ExprSemPred
)

// Expr is a node of a PEG expression.
type Expr struct {
	Kind     ExprKind
	Name     string // rule name, label, or predicate name
	Arg      string // predicate argument text, e.g. $name in &{is_type($name)}
	Text     string // literal text or character class body
	Negated  bool   // negated character class [^...]
	Children []*Expr
}

func NewGrammar() *Grammar {
	return &Grammar{
		Rules:  map[string]*Expr{},
		Points: map[string]string{},
	}
}

// Clone returns a deep copy of the grammar (expressions are shared read-only).
func (g *Grammar) Clone() *Grammar {
	c := NewGrammar()
	c.Filename = g.Filename
	c.Entry = g.Entry
	for k, v := range g.Points {
		c.Points[k] = v
	}
	c.Rules = make(map[string]*Expr, len(g.Rules))
	c.Order = append(c.Order, g.Order...)
	c.Injected = append(c.Injected, g.Injected...)
	for k, v := range g.Rules {
		c.Rules[k] = v
	}
	return c
}

func (g *Grammar) AddRule(name string, expr *Expr) error {
	if name == "" {
		return fmt.Errorf("empty rule name")
	}
	if _, exists := g.Rules[name]; exists {
		return fmt.Errorf("duplicate rule %q in %s", name, g.Filename)
	}
	g.Rules[name] = expr
	g.Order = append(g.Order, name)
	return nil
}

// ParseGrammar parses a .peg file into a Grammar.
// Lines starting with '#' are comments; directives start with '@'.
// A rule starts with "Name <- expr" and may continue on following lines
// until the next rule or directive.
func ParseGrammar(filename, src string) (*Grammar, error) {
	g, err := ParseGrammarUnchecked(filename, src)
	if err != nil {
		return nil, err
	}
	if err := g.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	return g, nil
}

// ParseGrammarUnchecked parses a grammar without resolving cross-grammar
// references (used for DSL plugins whose rules refer to the base language).
func ParseGrammarUnchecked(filename, src string) (*Grammar, error) {
	src = strings.TrimPrefix(src, "\ufeff")
	g := NewGrammar()
	g.Filename = filename
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var curName string
	var curBody []string

	flush := func() error {
		if curName == "" {
			return nil
		}
		body := strings.TrimSpace(strings.Join(curBody, " "))
		if body == "" {
			return fmt.Errorf("%s: empty body for rule %q", filename, curName)
		}
		ep := &exprParser{s: body, grammar: g}
		expr, err := ep.parseChoice()
		if err != nil {
			return fmt.Errorf("%s: rule %q: %w", filename, curName, err)
		}
		ep.skipWS()
		if ep.pos != len(ep.s) {
			return fmt.Errorf("%s: rule %q: unexpected %q", filename, curName, ep.s[ep.pos:])
		}
		if err := g.AddRule(curName, expr); err != nil {
			return fmt.Errorf("%s: %w", filename, err)
		}
		curName = ""
		curBody = nil
		return nil
	}

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "@") {
			if err := flush(); err != nil {
				return nil, err
			}
			if err := g.parseDirective(trimmed, i+1); err != nil {
				return nil, fmt.Errorf("%s:%d: %w", filename, i+1, err)
			}
			continue
		}
		if name, body, ok := splitRule(trimmed); ok {
			if err := flush(); err != nil {
				return nil, err
			}
			curName = name
			curBody = []string{body}
			continue
		}
		if curName == "" {
			return nil, fmt.Errorf("%s:%d: expected rule or directive, got %q", filename, i+1, trimmed)
		}
		curBody = append(curBody, trimmed)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return g, nil
}

// InjectCommon adds the standard whitespace/comment rules if the grammar
// does not define them itself.
func (g *Grammar) InjectCommon() error {
	const common = `_      <- ([ \t\r\n] / Comment)*
Comment <- "/*" (!"*/" .)* "*/" / "//" [^\n]*`
	base, err := ParseGrammarUnchecked("<common>", common)
	if err != nil {
		return err
	}
	for _, name := range []string{"_", "Comment"} {
		if _, ok := g.Rules[name]; !ok {
			g.Rules[name] = base.Rules[name]
			g.Order = append(g.Order, name)
			g.Injected = append(g.Injected, name)
		}
	}
	return nil
}

func (g *Grammar) parseDirective(line string, lineNo int) error {
	fields := strings.Fields(line)
	switch fields[0] {
	case "@point":
		if len(fields) == 2 {
			g.Points[fields[1]] = "" // DSL plugin: attachment point declared in manifest
		} else if len(fields) == 4 && fields[2] == "->" {
			g.Points[fields[1]] = fields[3] // language plugin: point -> base rule
		} else {
			return fmt.Errorf("expected '@point <name>' or '@point <name> -> <RuleName>'")
		}
	case "@entry":
		if len(fields) != 2 {
			return fmt.Errorf("expected '@entry <RuleName>'")
		}
		g.Entry = fields[1]
	default:
		return fmt.Errorf("unknown directive %q", fields[0])
	}
	return nil
}

func splitRule(line string) (string, string, bool) {
	idx := strings.Index(line, "<-")
	if idx <= 0 {
		return "", "", false
	}
	name := strings.TrimSpace(line[:idx])
	if !isIdent(name) {
		return "", "", false
	}
	return name, strings.TrimSpace(line[idx+2:]), true
}

// Validate checks that all referenced rules exist.
func (g *Grammar) Validate() error {
	for _, name := range g.Order {
		if err := validateExpr(g, g.Rules[name]); err != nil {
			return fmt.Errorf("rule %q: %w", name, err)
		}
	}
	return nil
}

func validateExpr(g *Grammar, e *Expr) error {
	if e == nil {
		return fmt.Errorf("nil expression")
	}
	if e.Kind == ExprRef {
		if _, ok := g.Rules[e.Name]; !ok {
			return fmt.Errorf("undefined rule %q", e.Name)
		}
	}
	for _, c := range e.Children {
		if err := validateExpr(g, c); err != nil {
			return err
		}
	}
	return nil
}

// IsSilent reports whether a rule produces no CST node.
func IsSilent(name string) bool {
	return strings.HasPrefix(name, "_") || strings.HasPrefix(name, "~")
}

// RuleNames returns sorted rule names (useful for diagnostics).
func (g *Grammar) RuleNames() []string {
	out := append([]string(nil), g.Order...)
	sort.Strings(out)
	return out
}

type exprParser struct {
	s       string
	pos     int
	grammar *Grammar
}

func (p *exprParser) skipWS() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t') {
		p.pos++
	}
}

func (p *exprParser) peek() byte {
	if p.pos >= len(p.s) {
		return 0
	}
	return p.s[p.pos]
}

func (p *exprParser) parseChoice() (*Expr, error) {
	first, err := p.parseSeq()
	if err != nil {
		return nil, err
	}
	alts := []*Expr{first}
	for {
		p.skipWS()
		if p.peek() != '/' {
			break
		}
		p.pos++
		next, err := p.parseSeq()
		if err != nil {
			return nil, err
		}
		alts = append(alts, next)
	}
	if len(alts) == 1 {
		return first, nil
	}
	return &Expr{Kind: ExprChoice, Children: alts}, nil
}

func (p *exprParser) parseSeq() (*Expr, error) {
	var items []*Expr
	for {
		p.skipWS()
		c := p.peek()
		if c == 0 || c == '/' || c == ')' || c == '>' {
			break
		}
		item, err := p.parsePrefix()
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("empty sequence at offset %d", p.pos)
	}
	if len(items) == 1 {
		return items[0], nil
	}
	return &Expr{Kind: ExprSeq, Children: items}, nil
}

func (p *exprParser) parsePrefix() (*Expr, error) {
	p.skipWS()
	switch p.peek() {
	case '&':
		if p.pos+1 < len(p.s) && p.s[p.pos+1] == '{' {
			p.pos += 2
			name, err := p.readIdent()
			if err != nil {
				return nil, err
			}
			arg := ""
			p.skipWS()
			if p.peek() == '(' {
				p.pos++
				start := p.pos
				depth := 1
				for p.pos < len(p.s) && depth > 0 {
					switch p.s[p.pos] {
					case '(':
						depth++
					case ')':
						depth--
						if depth == 0 {
							arg = strings.TrimSpace(p.s[start:p.pos])
							p.pos++
							continue
						}
					}
					p.pos++
				}
				if depth != 0 {
					return nil, fmt.Errorf("unterminated semantic predicate argument")
				}
			}
			p.skipWS()
			if p.peek() != '}' {
				return nil, fmt.Errorf("expected '}' after semantic predicate")
			}
			p.pos++
			return &Expr{Kind: ExprSemPred, Name: name, Arg: arg}, nil
		}
		p.pos++
		e, err := p.parsePrefix()
		if err != nil {
			return nil, err
		}
		return &Expr{Kind: ExprAnd, Children: []*Expr{e}}, nil
	case '!':
		p.pos++
		e, err := p.parsePrefix()
		if err != nil {
			return nil, err
		}
		return &Expr{Kind: ExprNot, Children: []*Expr{e}}, nil
	}
	return p.parsePostfix()
}

func (p *exprParser) parsePostfix() (*Expr, error) {
	e, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	switch p.peek() {
	case '?':
		p.pos++
		return &Expr{Kind: ExprOpt, Children: []*Expr{e}}, nil
	case '*':
		p.pos++
		return &Expr{Kind: ExprStar, Children: []*Expr{e}}, nil
	case '+':
		p.pos++
		return &Expr{Kind: ExprPlus, Children: []*Expr{e}}, nil
	}
	return e, nil
}

func (p *exprParser) parsePrimary() (*Expr, error) {
	p.skipWS()
	c := p.peek()
	switch {
	case c == '(':
		p.pos++
		e, err := p.parseChoice()
		if err != nil {
			return nil, err
		}
		p.skipWS()
		if p.peek() != ')' {
			return nil, fmt.Errorf("expected ')' at offset %d", p.pos)
		}
		p.pos++
		return e, nil
	case c == '<':
		p.pos++
		e, err := p.parseChoice()
		if err != nil {
			return nil, err
		}
		p.skipWS()
		if p.peek() != '>' {
			return nil, fmt.Errorf("expected '>' at offset %d", p.pos)
		}
		p.pos++
		return &Expr{Kind: ExprToken, Children: []*Expr{e}}, nil
	case c == '"' || c == '\'':
		return p.parseLiteral()
	case c == '[':
		return p.parseClass()
	case c == '.':
		p.pos++
		return &Expr{Kind: ExprAny}, nil
	case isIdentChar(c):
		name, err := p.readIdent()
		if err != nil {
			return nil, err
		}
		save := p.pos
		p.skipWS()
		if p.peek() == ':' {
			p.pos++
			inner, err := p.parsePrimary()
			if err != nil {
				return nil, err
			}
			return &Expr{Kind: ExprLabel, Name: name, Children: []*Expr{inner}}, nil
		}
		p.pos = save
		return &Expr{Kind: ExprRef, Name: name}, nil
	default:
		return nil, fmt.Errorf("unexpected character %q at offset %d", c, p.pos)
	}
}

func (p *exprParser) readIdent() (string, error) {
	start := p.pos
	for p.pos < len(p.s) && isIdentChar(p.s[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", fmt.Errorf("expected identifier at offset %d", p.pos)
	}
	return p.s[start:p.pos], nil
}

func (p *exprParser) parseLiteral() (*Expr, error) {
	quote := p.s[p.pos]
	p.pos++
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '\\' && p.pos+1 < len(p.s) {
			p.pos++
			esc := p.s[p.pos]
			switch esc {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\', '"', '\'':
				b.WriteByte(esc)
			default:
				b.WriteByte('\\')
				b.WriteByte(esc)
			}
			p.pos++
			continue
		}
		if c == quote {
			p.pos++
			return &Expr{Kind: ExprLit, Text: b.String()}, nil
		}
		b.WriteByte(c)
		p.pos++
	}
	return nil, fmt.Errorf("unterminated literal at offset %d", p.pos)
}

func (p *exprParser) parseClass() (*Expr, error) {
	p.pos++ // '['
	neg := false
	if p.peek() == '^' {
		neg = true
		p.pos++
	}
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == ']' && b.Len() > 0 {
			p.pos++
			return &Expr{Kind: ExprClass, Text: b.String(), Negated: neg}, nil
		}
		if c == '\\' && p.pos+1 < len(p.s) {
			p.pos++
			esc := p.s[p.pos]
			switch esc {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(esc)
			}
			p.pos++
			continue
		}
		b.WriteByte(c)
		p.pos++
	}
	return nil, fmt.Errorf("unterminated character class at offset %d", p.pos)
}

func isIdent(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentChar(s[i]) {
			return false
		}
	}
	return true
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
