package rules

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"astrules/internal/peg"
	"astrules/internal/sema"
)

type PatKind int

const (
	PatNode PatKind = iota
	PatCapture
	PatText
	PatWildcard
)

// Pattern is a structural pattern matched against CST nodes.
type Pattern struct {
	Kind          PatKind
	Name          string // node name, capture name, or literal text
	Capture       string // optional capture assigned to this node
	Children      []*Pattern
	ExactChildren bool
}

// Rule phases run in a fixed order; within a phase rules are ordered by
// priority, then by deterministic plugin/user order.
const (
	PhaseDesugar  = "desugar"
	PhaseNormalize = "normalize"
	PhaseVerify   = "verify"
)

// PhaseOrder returns the execution order of a phase ("desugar" by default).
func PhaseOrder(phase string) int {
	switch phase {
	case "", PhaseDesugar:
		return 0
	case PhaseNormalize:
		return 1
	case PhaseVerify:
		return 2
	default:
		return -1
	}
}

// Rule is one transformation rule.
type Rule struct {
	ID       string // namespaced identity: "<plugin-id>:<name>" or "<name>" for user rules
	Name     string
	Origin   string // plugin or file that provided the rule
	Pattern  *Pattern
	Where    string
	Action   string // "replace", "generate" or "assert" (verify phase)
	Text     string
	Priority int
	Phase    string
	File     string
	User     bool
	Rank     int // deterministic order after merge (lower wins ties)
	Seq      int // position within source file
}

// ShortName returns the rule name without its plugin namespace.
func (r *Rule) ShortName() string {
	if idx := strings.LastIndexByte(r.ID, ':'); idx >= 0 {
		return r.ID[idx+1:]
	}
	return r.ID
}

// Replacement is a textual edit to apply to a source range (byte offsets).
type Replacement struct {
	Start    int
	End      int
	Text     string
	Rule     string
	Priority int
	Rank     int
}

// ParseRules parses a .rules file.
func ParseRules(filename, src string) ([]*Rule, error) {
	src = strings.TrimPrefix(src, "\ufeff")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")
	var out []*Rule
	var cur *Rule
	inBlock := false

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if inBlock {
			idx := strings.Index(line, ">>>")
			if idx < 0 {
				cur.Text += lines[i] + "\n"
				continue
			}
			if strings.TrimSpace(line[:idx]) == "" {
				cur.Text = strings.TrimRight(cur.Text, "\n")
			} else {
				cur.Text += line[:idx]
			}
			inBlock = false
			continue
		}
		if strings.HasPrefix(line, "rule ") {
			if cur != nil {
				if err := validateRule(cur); err != nil {
					return nil, fmt.Errorf("%s: %w", filename, err)
				}
				out = append(out, cur)
			}
			rest := strings.TrimSpace(line[5:])
			rest = strings.TrimSuffix(rest, "{")
			name := strings.TrimSpace(rest)
			id, short := name, name
			if idx := strings.LastIndexByte(name, ':'); idx >= 0 {
				id, short = name, name[idx+1:]
				if !isNamespace(name[:idx]) {
					return nil, fmt.Errorf("%s:%d: invalid rule namespace %q", filename, i+1, name[:idx])
				}
			}
			if !isIdent(short) {
				return nil, fmt.Errorf("%s:%d: invalid rule name %q", filename, i+1, name)
			}
			cur = &Rule{ID: id, Name: short, File: filename, Seq: len(out)}
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("%s:%d: unexpected line %q", filename, i+1, line)
		}
		if line == "}" {
			if err := validateRule(cur); err != nil {
				return nil, fmt.Errorf("%s: %w", filename, err)
			}
			out = append(out, cur)
			cur = nil
			continue
		}
		key, val, ok := splitKey(line)
		if !ok {
			return nil, fmt.Errorf("%s:%d: invalid rule property %q", filename, i+1, line)
		}
		switch key {
		case "match":
			p, err := ParsePattern(val)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: %w", filename, i+1, err)
			}
			cur.Pattern = p
		case "where":
			cur.Where = val
		case "replace", "generate":
			if strings.HasPrefix(val, "<<<") {
				cur.Action = key
				rest := strings.TrimPrefix(val, "<<<")
				idx := strings.Index(rest, ">>>")
				if idx >= 0 {
					cur.Text = rest[:idx]
				} else {
					cur.Text = strings.TrimLeft(rest, "\r\n")
					inBlock = true
				}
			} else {
				cur.Action = key
				cur.Text = trimDelimited(val)
			}
		case "priority":
			n, err := strconv.Atoi(val)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: invalid priority %q", filename, i+1, val)
			}
			cur.Priority = n
		case "phase":
			cur.Phase = val
		default:
			return nil, fmt.Errorf("%s:%d: unknown property %q", filename, i+1, key)
		}
	}
	if cur != nil {
		return nil, fmt.Errorf("%s: unterminated rule %q", filename, cur.Name)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority > out[j].Priority })
	return out, nil
}

func validateRule(r *Rule) error {
	if r.Pattern == nil {
		return fmt.Errorf("rule %q: missing match", r.Name)
	}
	if r.Action == "" {
		return fmt.Errorf("rule %q: missing replace or generate", r.Name)
	}
	if PhaseOrder(r.Phase) < 0 {
		return fmt.Errorf("rule %q: unknown phase %q", r.Name, r.Phase)
	}
	if r.Where != "" {
		if _, err := parseWhere(r.Where); err != nil {
			return fmt.Errorf("rule %q: %w", r.Name, err)
		}
	}
	return nil
}

// ValidatePatterns checks that every named CST node in rule patterns exists
// in the composed grammar, catching typos when plugins and rules are loaded.
func ValidatePatterns(rs []*Rule, g *peg.Grammar) error {
	for _, r := range rs {
		var check func(*Pattern) error
		check = func(p *Pattern) error {
			if p.Kind == PatNode && p.Name != "" {
				if _, ok := g.Rules[p.Name]; !ok {
					return fmt.Errorf("rule %q: unknown CST node %q in match", r.ID, p.Name)
				}
			}
			for _, c := range p.Children {
				if err := check(c); err != nil {
					return err
				}
			}
			return nil
		}
		if err := check(r.Pattern); err != nil {
			return err
		}
	}
	return nil
}

// PatternRootName returns the CST node name required at the root, or "" when
// the pattern root is generic (wildcard, capture or multi-node sequence).
func PatternRootName(p *Pattern) string {
	if p != nil && p.Kind == PatNode {
		return p.Name
	}
	return ""
}

// PatternsConflict reports whether two rules can match the same CST node at
// the same phase and priority with different identities.
func PatternsConflict(a, b *Rule) bool {
	if a.ID == b.ID || a.Phase != b.Phase || a.Priority != b.Priority {
		return false
	}
	na, nb := PatternRootName(a.Pattern), PatternRootName(b.Pattern)
	return na != "" && na == nb
}

// CheckVerify returns diagnostics for every verify-phase rule that matches.
func CheckVerify(root *peg.Node, rs []*Rule) []string {
	var out []string
	var walk func(*peg.Node)
	walk = func(n *peg.Node) {
		for _, r := range rs {
			caps, ok := Match(r.Pattern, n)
			if !ok {
				continue
			}
			ok, err := EvaluateWhere(r.Where, root, caps)
			if err != nil || !ok {
				continue
			}
			msg := strings.TrimSpace(Interpolate(r.Text, caps))
			if msg == "" {
				msg = "verification rule matched"
			}
			out = append(out, fmt.Sprintf("%s: %s (at %d:%d)", r.ID, msg, n.Line, n.Col))
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

func splitKey(line string) (string, string, bool) {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+1:]), true
}

func trimDelimited(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func isNamespace(s string) bool {
	for _, part := range strings.Split(s, ".") {
		if !isIdent(part) {
			return false
		}
	}
	return true
}

// ParsePattern parses a structural match pattern, e.g.
// "BFSStatement(root:Ident graph:Ident body:Block)".
func ParsePattern(s string) (*Pattern, error) {
	p := &patParser{s: strings.TrimSpace(s)}
	parts, err := p.parseSeq(false)
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.s) {
		return nil, fmt.Errorf("unexpected %q in pattern", p.s[p.pos:])
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return &Pattern{Kind: PatNode, Children: parts, ExactChildren: true}, nil
}

type patParser struct {
	s   string
	pos int
}

func (p *patParser) skipWS() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t') {
		p.pos++
	}
}

func (p *patParser) parseSeq(inParens bool) ([]*Pattern, error) {
	var out []*Pattern
	for {
		p.skipWS()
		if p.pos >= len(p.s) {
			break
		}
		c := p.s[p.pos]
		if c == ')' {
			if inParens {
				break
			}
			return nil, fmt.Errorf("unexpected ')' at %d", p.pos)
		}
		pat, err := p.parseOne()
		if err != nil {
			return nil, err
		}
		out = append(out, pat)
	}
	return out, nil
}

func (p *patParser) parseOne() (*Pattern, error) {
	p.skipWS()
	if strings.HasPrefix(p.s[p.pos:], "...") {
		p.pos += 3
		return &Pattern{Kind: PatWildcard}, nil
	}
	if p.s[p.pos] == '"' || p.s[p.pos] == '\'' {
		q := p.s[p.pos]
		p.pos++
		start := p.pos
		for p.pos < len(p.s) && p.s[p.pos] != q {
			p.pos++
		}
		if p.pos >= len(p.s) {
			return nil, fmt.Errorf("unterminated string in pattern")
		}
		text := p.s[start:p.pos]
		p.pos++
		return &Pattern{Kind: PatText, Name: text}, nil
	}
	if p.s[p.pos] == '$' {
		p.pos++
		name, err := p.readIdent()
		if err != nil {
			return nil, err
		}
		return &Pattern{Kind: PatCapture, Name: name}, nil
	}
	name, err := p.readIdent()
	if err != nil {
		return nil, fmt.Errorf("invalid pattern at %d: %q", p.pos, p.s[p.pos:])
	}
	var capture string
	if p.skipColon() {
		capture = name
		name, err = p.readIdent()
		if err != nil {
			return nil, err
		}
	}
	pat := &Pattern{Kind: PatNode, Name: name, Capture: capture}
	p.skipWS()
	if p.pos < len(p.s) && p.s[p.pos] == '(' {
		p.pos++
		children, err := p.parseSeq(true)
		if err != nil {
			return nil, err
		}
		p.skipWS()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return nil, fmt.Errorf("expected ')' in pattern")
		}
		p.pos++
		pat.Children = children
		pat.ExactChildren = true
	}
	return pat, nil
}

func (p *patParser) skipColon() bool {
	save := p.pos
	p.skipWS()
	if p.pos < len(p.s) && p.s[p.pos] == ':' {
		p.pos++
		p.skipWS()
		return true
	}
	p.pos = save
	return false
}

func (p *patParser) readIdent() (string, error) {
	start := p.pos
	for p.pos < len(p.s) && isIdentByte(p.s[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", fmt.Errorf("expected identifier at %d", p.pos)
	}
	return p.s[start:p.pos], nil
}

func isIdentByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// Match tries a pattern against a node, returning named captures on success.
func Match(pat *Pattern, n *peg.Node) (map[string]*peg.Node, bool) {
	caps := map[string]*peg.Node{}
	if matchOne(pat, n, caps) {
		return caps, true
	}
	return nil, false
}

func matchOne(pat *Pattern, n *peg.Node, caps map[string]*peg.Node) bool {
	if n == nil {
		return false
	}
	switch pat.Kind {
	case PatCapture:
		caps[pat.Name] = n
		return true
	case PatText:
		return n.IsToken && strings.TrimSpace(n.Text) == pat.Name
	case PatNode:
		if pat.Name != "" && n.Name != pat.Name {
			return false
		}
		if pat.Capture != "" {
			caps[pat.Capture] = n
		}
		if pat.ExactChildren {
			return matchChildren(pat.Children, n.Children, caps)
		}
		return true
	}
	return false
}

func matchChildren(pats []*Pattern, nodes []*peg.Node, caps map[string]*peg.Node) bool {
	if len(pats) == 0 {
		return len(nodes) == 0
	}
	if pats[0].Kind == PatWildcard {
		for skip := 0; skip <= len(nodes); skip++ {
			trial := map[string]*peg.Node{}
			for k, v := range caps {
				trial[k] = v
			}
			if matchChildren(pats[1:], nodes[skip:], trial) {
				for k, v := range trial {
					caps[k] = v
				}
				return true
			}
		}
		return false
	}
	if len(nodes) == 0 {
		return false
	}
	return matchOne(pats[0], nodes[0], caps) && matchChildren(pats[1:], nodes[1:], caps)
}

// SemanticResolver answers kind/type/resolves queries from plugin hooks when
// the local scope table has no symbol for a name.
type SemanticResolver interface {
	Resolve(name string, offset int, node string, captures map[string]string) (kind, typ string, resolves bool, ok bool)
}

// EvaluateWhere evaluates a rule's semantic predicate expression.
func EvaluateWhere(expr string, root *peg.Node, caps map[string]*peg.Node) (bool, error) {
	return EvaluateWhereWith(expr, root, caps, nil)
}

// EvaluateWhereWith evaluates a where expression with an optional hook resolver.
func EvaluateWhereWith(expr string, root *peg.Node, caps map[string]*peg.Node, resolver SemanticResolver) (bool, error) {
	if strings.TrimSpace(expr) == "" {
		return true, nil
	}
	w, err := parseWhere(expr)
	if err != nil {
		return false, err
	}
	return w.eval(root, caps, resolver)
}

// Select computes non-overlapping replacements for a CST.
// Larger (outer) spans win, then higher priority rules, then earlier offsets.
func Select(root *peg.Node, src string, ruleList []*Rule) ([]Replacement, error) {
	return SelectWith(root, src, ruleList, nil)
}

// SelectWith computes replacements using an optional semantic hook resolver.
func SelectWith(root *peg.Node, src string, ruleList []*Rule, resolver SemanticResolver) ([]Replacement, error) {
	var candidates []Replacement
	var walk func(*peg.Node) error
	walk = func(n *peg.Node) error {
		for _, r := range ruleList {
			captures, ok := Match(r.Pattern, n)
			if !ok {
				continue
			}
			ok, err := EvaluateWhereWith(r.Where, root, captures, resolver)
			if err != nil {
				return fmt.Errorf("rule %q: %w", r.Name, err)
			}
			if !ok {
				continue
			}
			var text string
			switch r.Action {
			case "replace", "generate":
				text = Interpolate(r.Text, captures)
			default:
				return fmt.Errorf("rule %q: unknown action %q", r.Name, r.Action)
			}
			candidates = append(candidates, Replacement{
				Start: n.Start, End: n.End, Text: text, Rule: r.ID, Priority: r.Priority, Rank: r.Rank,
			})
			break // first matching rule for this node wins
		}
		for _, c := range n.Children {
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return nil, err
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		li := candidates[i].End - candidates[i].Start
		lj := candidates[j].End - candidates[j].Start
		if li != lj {
			return li > lj
		}
		if candidates[i].Priority != candidates[j].Priority {
			return candidates[i].Priority > candidates[j].Priority
		}
		if candidates[i].Rank != candidates[j].Rank {
			return candidates[i].Rank < candidates[j].Rank
		}
		return candidates[i].Start < candidates[j].Start
	})
	var selected []Replacement
	for _, c := range candidates {
		overlap := false
		for _, s := range selected {
			if c.Start < s.End && s.Start < c.End {
				overlap = true
				break
			}
		}
		if !overlap {
			selected = append(selected, c)
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Start > selected[j].Start })
	return selected, nil
}

// Apply applies non-overlapping replacements (sorted descending by Start) to src.
// Multi-line generated code inherits the indentation of the replaced statement.
func Apply(src string, repls []Replacement) string {
	out := src
	for _, r := range repls {
		if r.Start < 0 || r.End > len(out) || r.Start > r.End {
			continue
		}
		text := indentText(out, r.Start, r.Text)
		out = out[:r.Start] + text + out[r.End:]
	}
	return out
}

func indentText(src string, pos int, text string) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	lineStart := strings.LastIndexByte(src[:pos], '\n') + 1
	indent := src[lineStart:pos]
	if strings.Trim(indent, " \t") != "" {
		return text
	}
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			lines[i] = indent + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// Interpolates $name, ${name} and ${name:inner} in a template using captures.
func Interpolate(tpl string, caps map[string]*peg.Node) string {
	var b strings.Builder
	lineStart := 0
	for i := 0; i < len(tpl); {
		if tpl[i] == '\n' {
			lineStart = i + 1
		}
		if tpl[i] != '$' || i+1 >= len(tpl) {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		j := i + 1
		braced := false
		if tpl[j] == '{' {
			braced = true
			j++
		}
		start := j
		for j < len(tpl) && isIdentByte(tpl[j]) {
			j++
		}
		if j == start {
			b.WriteByte('$')
			i++
			continue
		}
		name := tpl[start:j]
		inner := false
		if braced && strings.HasPrefix(tpl[j:], ":inner}") {
			inner = true
			j += len(":inner}")
		} else if braced && j < len(tpl) && tpl[j] == '}' {
			j++
		} else if braced {
			b.WriteByte('$')
			i++
			continue
		}
		if n, ok := caps[name]; ok {
			text := n.Text
			if inner {
				text = stripBraces(text)
				// Align every line of an expanded block with the template line
				// that contains the interpolation.
				indent := tpl[lineStart:i]
				if strings.TrimSpace(indent) == "" && strings.Contains(text, "\n") {
					text = strings.ReplaceAll(text, "\n", "\n"+indent)
				}
			}
			b.WriteString(text)
		} else {
			b.WriteString(tpl[i:j])
		}
		i = j
	}
	return b.String()
}

func nodeLookupName(n *peg.Node) string {
	if text := strings.TrimSpace(n.Text); text != "" {
		return text
	}
	return n.TokenText()
}

func stripBraces(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '{' && s[len(s)-1] == '}' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	lines := strings.Split(s, "\n")
	if len(lines) < 2 {
		return s
	}
	// Remove indentation inherited from the source so the template's own
	// layout (plus the outer statement indent) formats every emitted line.
	common := ""
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		ind := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if common == "" {
			common = ind
		} else {
			for !strings.HasPrefix(ind, common) {
				common = common[:len(common)-1]
				if common == "" {
					return s
				}
			}
		}
	}
	if common != "" {
		for i := 1; i < len(lines); i++ {
			lines[i] = strings.TrimPrefix(lines[i], common)
		}
	}
	return strings.Join(lines, "\n")
}

// --- where-expression parser ---

type whereParser struct {
	s   string
	pos int
}

type whereExpr struct {
	op      string // "or", "and", "not", "cmp"
	left    *whereExpr
	right   *whereExpr
	fn      string
	arg     string
	value   string
	negate  bool
}

func parseWhere(s string) (*whereExpr, error) {
	p := &whereParser{s: strings.TrimSpace(s)}
	e, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.s) {
		return nil, fmt.Errorf("unexpected %q in where expression", p.s[p.pos:])
	}
	return e, nil
}

func (p *whereParser) skipWS() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t') {
		p.pos++
	}
}

func (p *whereParser) parseOr() (*whereExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if !strings.HasPrefix(p.s[p.pos:], "||") {
			break
		}
		p.pos += 2
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &whereExpr{op: "or", left: left, right: right}
	}
	return left, nil
}

func (p *whereParser) parseAnd() (*whereExpr, error) {
	left, err := p.parseCmp()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if !strings.HasPrefix(p.s[p.pos:], "&&") {
			break
		}
		p.pos += 2
		right, err := p.parseCmp()
		if err != nil {
			return nil, err
		}
		left = &whereExpr{op: "and", left: left, right: right}
	}
	return left, nil
}

func (p *whereParser) parseCmp() (*whereExpr, error) {
	p.skipWS()
	if strings.HasPrefix(p.s[p.pos:], "!") {
		p.pos++
		inner, err := p.parseCmp()
		if err != nil {
			return nil, err
		}
		return &whereExpr{op: "not", left: inner}, nil
	}
	if p.pos < len(p.s) && p.s[p.pos] == '(' {
		p.pos++
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		p.skipWS()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return nil, fmt.Errorf("expected ')' in where expression")
		}
		p.pos++
		return inner, nil
	}
	fn, err := p.readIdent()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos >= len(p.s) || p.s[p.pos] != '(' {
		return nil, fmt.Errorf("expected '(' after %q", fn)
	}
	p.pos++
	arg, err := p.readIdent()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos >= len(p.s) || p.s[p.pos] != ')' {
		return nil, fmt.Errorf("expected ')' after %q", arg)
	}
	p.pos++
	p.skipWS()
	var op string
	if strings.HasPrefix(p.s[p.pos:], "==") {
		op = "=="
		p.pos += 2
	} else if strings.HasPrefix(p.s[p.pos:], "!=") {
		op = "!="
		p.pos += 2
	} else {
		return nil, fmt.Errorf("expected '==' or '!=' after %s(%s)", fn, arg)
	}
	p.skipWS()
	val, err := p.readValue()
	if err != nil {
		return nil, err
	}
	return &whereExpr{op: "cmp", fn: fn, arg: arg, value: val, negate: op == "!="}, nil
}

func (p *whereParser) readValue() (string, error) {
	if p.pos < len(p.s) && (p.s[p.pos] == '"' || p.s[p.pos] == '\'') {
		q := p.s[p.pos]
		p.pos++
		start := p.pos
		for p.pos < len(p.s) && p.s[p.pos] != q {
			p.pos++
		}
		if p.pos >= len(p.s) {
			return "", fmt.Errorf("unterminated string in where expression")
		}
		val := p.s[start:p.pos]
		p.pos++
		return val, nil
	}
	return p.readIdent()
}

func (p *whereParser) readIdent() (string, error) {
	start := p.pos
	for p.pos < len(p.s) && isIdentByte(p.s[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", fmt.Errorf("expected identifier at %d", p.pos)
	}
	return p.s[start:p.pos], nil
}

func (e *whereExpr) eval(root *peg.Node, caps map[string]*peg.Node, resolver SemanticResolver) (bool, error) {
	switch e.op {
	case "or":
		l, err := e.left.eval(root, caps, resolver)
		if err != nil || l {
			return l, err
		}
		return e.right.eval(root, caps, resolver)
	case "and":
		l, err := e.left.eval(root, caps, resolver)
		if err != nil || !l {
			return l, err
		}
		return e.right.eval(root, caps, resolver)
	case "not":
		v, err := e.left.eval(root, caps, resolver)
		return !v, err
	case "cmp":
		n, ok := caps[e.arg]
		got := ""
		if ok && n != nil {
			name := nodeLookupName(n)
			sym := sema.Lookup(n, name)
			var hKind, hType string
			var hResolves, hOK bool
			if sym == nil && resolver != nil {
				capsText := map[string]string{}
				for k := range caps {
					if c := caps[k]; c != nil {
						capsText[k] = c.TokenText()
					}
				}
				hKind, hType, hResolves, hOK = resolver.Resolve(name, n.Start, n.Name, capsText)
			}
			switch e.fn {
			case "kind":
				if sym != nil {
					got = sym.Kind
				} else if hOK {
					got = hKind
				} else if n.Sem != nil {
					got = n.Sem.Kind
				}
			case "resolves":
				if sym != nil || (hOK && hResolves) || (n.Sem != nil && n.Sem.Resolved) {
					got = "true"
				} else {
					got = "false"
				}
			case "type":
				if sym != nil {
					got = sym.Type
				} else if hOK {
					got = hType
				}
			case "text":
				got = n.TokenText()
			default:
				return false, fmt.Errorf("unknown predicate function %q", e.fn)
			}
		} else if e.fn == "resolves" {
			got = "false"
		} else if e.fn == "kind" || e.fn == "type" || e.fn == "text" {
			got = ""
		} else {
			return false, fmt.Errorf("unknown predicate function %q", e.fn)
		}
		eq := got == e.value
		if e.negate {
			eq = !eq
		}
		return eq, nil
	}
	return false, nil
}
