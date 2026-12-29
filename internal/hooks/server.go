package hooks

import (
	"bufio"
	"encoding/json"
	"io"
	"regexp"
	"sort"
	"strings"
)

// Serve runs a newline-delimited JSON hooks server for the given plugin id.
// It is used by the astrules executable itself (`astrules --hook=lang.cpp`) so
// built-in plugins can provide compiler-backed semantics without extra tooling.
func Serve(pluginID string, in io.Reader, out io.Writer) error {
	w := bufio.NewWriter(out)
	defer w.Flush() //nolint:errcheck
	scanner := bufio.NewScanner(in)
	// Preprocessed C++ context can be several megabytes (large standard headers).
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	var cpp *cppContext
	lastKey := ""
	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			writeResponse(w, Response{Error: "invalid request: " + err.Error()})
			continue
		}
		resp := Response{}
		switch pluginID {
		case "lang.cpp":
			if req.Context != "" || req.Source != "" {
				key := req.Context + "\x00" + req.Source
				if cpp == nil || key != lastKey {
					cpp = newCppContext(req.Context, req.Source)
					lastKey = key
				}
			} else if cpp == nil {
				cpp = newCppContext("", "")
			}
			resp = cpp.answer(req)
		}
		writeResponse(w, resp)
	}
	return scanner.Err()
}

func writeResponse(w *bufio.Writer, resp Response) {
	b, err := json.Marshal(resp)
	if err != nil {
		b = []byte(`{"error":"cannot encode response"}`)
	}
	_, _ = w.Write(append(b, '\n'))
	_ = w.Flush()
}

// --- C++ semantic context extracted from preprocessed source ---

var (
	reNamespace = regexp.MustCompile(`\bnamespace\s+([A-Za-z_]\w*)\s*\{`)
	reTypeDecl  = regexp.MustCompile(`\b(class|struct|union|enum(?:\s+class)?)\s+(?:\[\[[^\]]*\]\]\s*|__attribute__\s*\([^)]*\)\s*)*([A-Za-z_]\w*)\b`)
	reUsing     = regexp.MustCompile(`\busing\s+([A-Za-z_]\w*)\s*=`)
	reTypedef   = regexp.MustCompile(`\btypedef\s+([\w:<>,\s*&*]+?)\s+([A-Za-z_]\w*)\s*;`)
	reDefine    = regexp.MustCompile(`^#\s*define\s+([A-Za-z_]\w*)([^\n]*)`)
	reFunc      = regexp.MustCompile(`(?:^|[;{}])\s*([\w:<>,\s*&*]+?)\s+([A-Za-z_]\w*)\s*\(([^()]*)\)\s*(?:const\s*)?(?:noexcept\s*)?[;{]`)
	reVar       = regexp.MustCompile(`(?:^|[;{}])\s*([\w:<>,\s*&*]+?)\s+([A-Za-z_]\w*)\s*(?:\[[^\]]*\])?\s*(?:=|;)`)
)

var cppKeywords = map[string]bool{
	"alignas": true, "alignof": true, "and": true, "auto": true, "bool": true,
	"break": true, "case": true, "catch": true, "char": true, "char8_t": true,
	"char16_t": true, "char32_t": true, "class": true, "const": true, "consteval": true,
	"constexpr": true, "constinit": true, "const_cast": true, "continue": true,
	"decltype": true, "default": true, "delete": true, "do": true, "double": true,
	"dynamic_cast": true, "else": true, "enum": true, "explicit": true, "extern": true,
	"false": true, "float": true, "for": true, "friend": true, "goto": true, "if": true,
	"inline": true, "int": true, "long": true, "mutable": true, "namespace": true,
	"new": true, "noexcept": true, "nullptr": true, "operator": true, "or": true,
	"private": true, "protected": true, "public": true, "register": true,
	"reinterpret_cast": true, "return": true, "short": true, "signed": true,
	"sizeof": true, "static": true, "static_assert": true, "static_cast": true,
	"struct": true, "switch": true, "template": true, "this": true, "thread_local": true,
	"throw": true, "true": true, "try": true, "typedef": true, "typeid": true,
	"typename": true, "union": true, "unsigned": true, "using": true, "virtual": true,
	"void": true, "volatile": true, "wchar_t": true, "while": true, "xor": true,
}

type cppContext struct {
	key       string
	qualified map[string]Symbol // "std::mutex" -> symbol
	short     map[string]Symbol // "mutex" -> symbol
	suffix    map[string]Symbol // "mutex" -> last "std::mutex" seen
}

func newCppContext(context, source string) *cppContext {
	c := &cppContext{
		key:       context + "\x00" + source,
		qualified: map[string]Symbol{},
		short:     map[string]Symbol{},
		suffix:    map[string]Symbol{},
	}
	c.scanText(context, 250000)
	// Original source retains #define directives (consumed by -E) and makes
	// local declarations available even when preprocessing is disabled.
	if strings.TrimSpace(source) != "" {
		c.scanText(source, 250000)
	}
	return c
}

func (c *cppContext) Key() string { return c.key }

func (c *cppContext) scanText(text string, maxLines int) {
	lines := strings.Split(text, "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	depth := 0
	type nsFrame struct {
		name  string
		depth int
	}
	var nsStack []nsFrame
	ns := func() string {
		var parts []string
		for _, f := range nsStack {
			parts = append(parts, f.name)
		}
		return strings.Join(parts, "::")
	}
	updateDepth := func(line string) {
		for _, ch := range line {
			if ch == '{' {
				depth++
			} else if ch == '}' {
				if depth > 0 {
					depth--
				}
				for len(nsStack) > 0 && depth <= nsStack[len(nsStack)-1].depth {
					nsStack = nsStack[:len(nsStack)-1]
				}
			}
		}
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line[0] == '#' {
			if m := reDefine.FindStringSubmatch(line); m != nil {
				kind := "value"
				if strings.HasPrefix(strings.TrimSpace(m[2]), "(") {
					kind = "function"
				}
				c.add("", m[1], kind, "macro")
			}
			continue
		}
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.ReplaceAll(line, `extern "C++"`, "")
		line = strings.ReplaceAll(line, `extern "C"`, "")
		if m := reNamespace.FindStringSubmatch(line); m != nil {
			c.add(ns(), m[1], "namespace", "")
			nsStack = append(nsStack, nsFrame{name: m[1], depth: depth})
		}
		if m := reTypeDecl.FindStringSubmatch(line); m != nil {
			c.add(ns(), m[2], "type", m[1])
		}
		if m := reUsing.FindStringSubmatch(line); m != nil {
			c.add(ns(), m[1], "type", "")
		}
		if m := reTypedef.FindStringSubmatch(line); m != nil {
			if !cppKeywords[m[2]] {
				c.add(ns(), m[2], "type", strings.TrimSpace(m[1]))
			}
		}
		if m := reFunc.FindStringSubmatch(line); m != nil {
			typ, name := cleanType(m[1]), m[2]
			if typ != "" && !cppKeywords[name] && !isControlKeyword(name) {
				c.add(ns(), name, "function", typ)
			}
		}
		if m := reVar.FindStringSubmatch(line); m != nil {
			typ, name := cleanType(m[1]), m[2]
			if typ != "" && !cppKeywords[name] && !isControlKeyword(name) {
				c.add(ns(), name, "value", typ)
			}
		}
		updateDepth(line)
	}
}

func isControlKeyword(name string) bool {
	switch name {
	case "if", "while", "for", "switch", "catch", "return", "sizeof", "alignof", "decltype",
		"static_assert", "noexcept", "requires", "synchronized", "foreach", "bfs":
		return true
	}
	return false
}

var cppModifiers = map[string]bool{
	"static": true, "extern": true, "inline": true, "constexpr": true, "consteval": true,
	"constinit": true, "virtual": true, "explicit": true, "mutable": true,
	"register": true, "thread_local": true, "volatile": true, "const": true,
	"typename": true, "struct": true, "class": true, "union": true, "enum": true,
	"friend": true, "typedef": true, "using": true, "return": true, "new": true,
}

func cleanType(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "::")
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == ',' || r == '*' || r == '&'
	})
	var keep []string
	for _, f := range fields {
		if cppModifiers[f] {
			continue
		}
		keep = append(keep, f)
	}
	return strings.Join(keep, " ")
}

func (c *cppContext) add(ns, name, kind, typ string) {
	if name == "" || cppKeywords[name] || len(c.qualified)+len(c.short) > 40000 {
		return
	}
	full := name
	if ns != "" {
		full = ns + "::" + name
	}
	sym := Symbol{Name: full, Kind: kind, Type: typ}
	if prev, ok := c.qualified[full]; ok && prev.Kind == "type" && sym.Kind != "type" {
		return
	}
	c.qualified[full] = sym
	if prev, ok := c.short[name]; !ok || (prev.Kind != "type" && sym.Kind == "type") {
		c.short[name] = sym
	}
	if prev, ok := c.suffix[name]; !ok || (prev.Kind != "type" && sym.Kind == "type") {
		c.suffix[name] = sym
	}
}

func (c *cppContext) answer(req Request) Response {
	switch req.Op {
	case "imports":
		var syms []Symbol
		seen := map[string]bool{}
		for _, s := range c.qualified {
			if seen[s.Name] {
				continue
			}
			seen[s.Name] = true
			syms = append(syms, s)
		}
		sort.Slice(syms, func(i, j int) bool { return syms[i].Name < syms[j].Name })
		if len(syms) > 50000 {
			syms = syms[:50000]
		}
		return Response{Symbols: syms}
	case "resolve", "predicate":
		sym, resolves := c.lookup(req.Text)
		if req.Op == "resolve" {
			v := resolves
			if !resolves {
				return Response{Resolves: &v}
			}
			return Response{Kind: sym.Kind, Type: sym.Type, Resolves: &v}
		}
		name := req.Arg
		if name == "" {
			name = "is_declared"
		}
		return Response{Predicates: map[string]bool{name: c.evalPredicate(name, req.Text, sym, resolves)}}
	}
	return Response{}
}

var cppBuiltinTypes = map[string]bool{
	"bool": true, "char": true, "char8_t": true, "char16_t": true, "char32_t": true,
	"double": true, "float": true, "int": true, "long": true, "short": true,
	"signed": true, "unsigned": true, "void": true, "wchar_t": true,
	"size_t": true, "std::size_t": true, "std::string": true, "auto": true,
}

func (c *cppContext) lookup(text string) (Symbol, bool) {
	text = strings.TrimSpace(strings.TrimPrefix(text, "::"))
	if i := strings.IndexByte(text, '<'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	if text == "" {
		return Symbol{}, false
	}
	if s, ok := c.qualified[text]; ok {
		return s, true
	}
	if s, ok := c.short[text]; ok {
		return s, true
	}
	if s, ok := c.suffix[text]; ok {
		return s, true
	}
	if cppBuiltinTypes[text] {
		return Symbol{Name: text, Kind: "type"}, true
	}
	return Symbol{}, false
}

func (c *cppContext) evalPredicate(name, text string, sym Symbol, resolves bool) bool {
	switch name {
	case "is_type", "is_std_type":
		if !resolves || sym.Kind != "type" {
			return false
		}
		if name == "is_std_type" {
			return strings.HasPrefix(sym.Name, "std::")
		}
		return true
	case "is_not_type":
		return text != "" && (!resolves || sym.Kind != "type")
	case "is_declared", "resolves":
		return resolves
	case "is_value":
		return resolves && sym.Kind == "value"
	case "is_function":
		return resolves && sym.Kind == "function"
	case "is_namespace":
		return resolves && sym.Kind == "namespace"
	default:
		return resolves
	}
}
