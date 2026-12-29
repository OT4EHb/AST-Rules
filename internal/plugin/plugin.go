package plugin

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"astrules/internal/peg"
	"astrules/internal/rules"
	"astrules/internal/sema"
)

const APIVersion = 1

// StringList accepts either a single string or an array of strings in JSON.
type StringList []string

func (s *StringList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = nil
		return nil
	}
	if trimmed[0] == '[' {
		var list []string
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return err
		}
		*s = list
		return nil
	}
	var one string
	if err := json.Unmarshal([]byte(trimmed), &one); err != nil {
		return err
	}
	*s = []string{one}
	return nil
}

// Manifest describes a language or DSL plugin.
type Manifest struct {
	APIVersion  int        `json:"api_version"`
	ID          string     `json:"id"`
	Kind        string     `json:"kind"` // "lang" or "dsl"
	Name        string     `json:"name"`
	Version     string     `json:"version"`
	Start       string     `json:"start,omitempty"`
	Extensions  []string   `json:"extensions,omitempty"`
	Grammar     string     `json:"grammar"`
	Semantics   string     `json:"semantics,omitempty"`
	Rules       StringList `json:"rules,omitempty"`
	Hooks       string     `json:"hooks,omitempty"`
	Preprocess  string     `json:"preprocess,omitempty"`
	Point       string     `json:"point,omitempty"`
	Entry       string     `json:"entry,omitempty"`
	Requires    []string   `json:"requires,omitempty"`
	Conflicts   []string   `json:"conflicts,omitempty"`
}

// Plugin is a loaded manifest together with its grammar, semantic contract and rules.
type Plugin struct {
	Manifest  Manifest
	FS        fs.FS
	Dir       string // path prefix within FS
	Source    string // human-readable origin
	Grammar   *peg.Grammar
	Contract  *sema.Contract
	RuleFiles []string // paths relative to plugin dir
	Rules     []*rules.Rule
}

// Registry holds all discovered plugins keyed by manifest ID.
type Registry struct {
	Plugins   map[string]*Plugin
	Languages []string
	DSLs      []string
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{Plugins: map[string]*Plugin{}}
}

// LoadFS discovers plugins inside an fs.FS, looking for plugin.json files.
// Later registrations override earlier ones with the same ID (user plugins
// override built-ins).
func (r *Registry) LoadFS(fsys fs.FS, origin string) error {
	var found []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == "plugin.json" {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(found)
	for _, p := range found {
		dir := filepath.ToSlash(filepath.Dir(p))
		if dir == "." {
			dir = ""
		}
		if err := r.LoadOne(fsys, dir, origin+"/"+dir); err != nil {
			return err
		}
	}
	return nil
}

// LoadDir loads plugins from a filesystem directory.
func (r *Registry) LoadDir(dir string) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("plugin directory not found: %s", dir)
	}
	return r.LoadFS(os.DirFS(dir), dir)
}

// LoadOne loads a single plugin from a directory inside fsys.
func (r *Registry) LoadOne(fsys fs.FS, dir, origin string) error {
	manifestPath := pathJoin(dir, "plugin.json")
	data, err := fs.ReadFile(fsys, manifestPath)
	if err != nil {
		return fmt.Errorf("%s: %w", origin, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("%s: invalid plugin.json: %w", origin, err)
	}
	if m.APIVersion != APIVersion {
		return fmt.Errorf("%s: unsupported api_version %d (expected %d)", origin, m.APIVersion, APIVersion)
	}
	if m.ID == "" || m.Kind == "" {
		return fmt.Errorf("%s: missing id or kind", origin)
	}
	if m.Kind != "lang" && m.Kind != "dsl" {
		return fmt.Errorf("%s: unknown kind %q", origin, m.Kind)
	}
	if m.Grammar == "" {
		return fmt.Errorf("%s: missing grammar file", origin)
	}
	gdata, err := fs.ReadFile(fsys, pathJoin(dir, m.Grammar))
	if err != nil {
		return fmt.Errorf("%s: %w", origin, err)
	}
	var g *peg.Grammar
	if m.Kind == "dsl" {
		g, err = peg.ParseGrammarUnchecked(pathJoin(origin, m.Grammar), string(gdata))
		if err == nil {
			err = g.InjectCommon()
		}
	} else {
		g, err = peg.ParseGrammar(pathJoin(origin, m.Grammar), string(gdata))
	}
	if err != nil {
		return err
	}
	c := &sema.Contract{}
	if m.Semantics != "" {
		sdata, err := fs.ReadFile(fsys, pathJoin(dir, m.Semantics))
		if err != nil {
			return fmt.Errorf("%s: %w", origin, err)
		}
		if err := json.Unmarshal(sdata, c); err != nil {
			return fmt.Errorf("%s: invalid semantics: %w", origin, err)
		}
	}
	p := &Plugin{
		Manifest: m,
		FS:       fsys,
		Dir:      dir,
		Source:   origin,
		Grammar:  g,
		Contract: c,
	}
	for _, rf := range m.Rules {
		rel := pathJoin(dir, rf)
		rdata, err := fs.ReadFile(fsys, rel)
		if err != nil {
			return fmt.Errorf("%s: %w", origin, err)
		}
		parsed, err := rules.ParseRules(pathJoin(origin, rf), string(rdata))
		if err != nil {
			return err
		}
		defaultPhase := rules.PhaseNormalize
		if m.Kind == "dsl" {
			defaultPhase = rules.PhaseDesugar
		}
		for _, r := range parsed {
			if r.Phase == "" {
				r.Phase = defaultPhase
			}
			r.ID = m.ID + ":" + r.Name
			r.Origin = m.ID
		}
		p.RuleFiles = append(p.RuleFiles, rf)
		p.Rules = append(p.Rules, parsed...)
	}
	if _, exists := r.Plugins[m.ID]; !exists {
		if m.Kind == "lang" {
			r.Languages = append(r.Languages, m.ID)
		} else {
			r.DSLs = append(r.DSLs, m.ID)
		}
	}
	r.Plugins[m.ID] = p
	sort.Strings(r.Languages)
	sort.Strings(r.DSLs)
	return nil
}

func pathJoin(dir, file string) string {
	if dir == "" {
		return file
	}
	return dir + "/" + file
}

// Get returns a plugin by full ID or short kind-qualified alias
// ("c" resolves to "lang.c", "bfs" resolves to "dsl.bfs").
func (r *Registry) Get(id string) (*Plugin, error) {
	if p, ok := r.Plugins[id]; ok {
		return p, nil
	}
	for _, prefix := range []string{"lang.", "dsl."} {
		if p, ok := r.Plugins[prefix+id]; ok {
			return p, nil
		}
	}
	return nil, fmt.Errorf("unknown plugin %q (use --list-plugins)", id)
}

// Compose merges a language grammar with the selected DSL plugins at the rule
// level and merges their semantic contracts.
func Compose(lang *Plugin, ds []*Plugin) (*peg.Grammar, *sema.Contract, error) {
	if lang.Manifest.Kind != "lang" {
		return nil, nil, fmt.Errorf("%q is not a language plugin", lang.Manifest.ID)
	}
	g := lang.Grammar.Clone()
	c := &sema.Contract{}
	if err := c.Merge(lang.Contract); err != nil {
		return nil, nil, err
	}

	for _, d := range ds {
		if d.Manifest.Kind != "dsl" {
			return nil, nil, fmt.Errorf("%q is not a DSL plugin", d.Manifest.ID)
		}
		point := d.Manifest.Point
		if point == "" {
			return nil, nil, fmt.Errorf("DSL %q has no point", d.Manifest.ID)
		}
		target, ok := g.Points[point]
		if !ok {
			return nil, nil, fmt.Errorf("language %q has no extension point %q", lang.Manifest.ID, point)
		}
		entry := d.Manifest.Entry
		if entry == "" {
			entry = d.Grammar.Entry
		}
		if entry == "" {
			return nil, nil, fmt.Errorf("DSL %q has no entry rule", d.Manifest.ID)
		}
		if _, ok := d.Grammar.Rules[entry]; !ok {
			return nil, nil, fmt.Errorf("DSL %q entry rule %q not found", d.Manifest.ID, entry)
		}
		// Prepend the DSL entry as the first alternative of the extension point.
		ref := &peg.Expr{Kind: peg.ExprRef, Name: entry}
		baseExpr := g.Rules[target]
		if baseExpr.Kind == peg.ExprChoice {
			g.Rules[target] = &peg.Expr{Kind: peg.ExprChoice, Children: append([]*peg.Expr{ref}, baseExpr.Children...)}
		} else {
			g.Rules[target] = &peg.Expr{Kind: peg.ExprChoice, Children: []*peg.Expr{ref, baseExpr}}
		}
		injected := map[string]bool{}
		for _, name := range d.Grammar.Injected {
			injected[name] = true
		}
		for _, name := range d.Grammar.Order {
			if injected[name] {
				continue
			}
			if err := g.AddRule(name, d.Grammar.Rules[name]); err != nil {
				return nil, nil, fmt.Errorf("composing %q: %w", d.Manifest.ID, err)
			}
		}
		if err := c.Merge(d.Contract); err != nil {
			return nil, nil, fmt.Errorf("composing %q: %w", d.Manifest.ID, err)
		}
	}
	if err := g.Validate(); err != nil {
		return nil, nil, fmt.Errorf("composed grammar invalid: %w", err)
	}
	return g, c, nil
}

// DSLRuleNames returns the set of rule names introduced by DSL plugins.
func DSLRuleNames(ds []*Plugin) map[string]bool {
	out := map[string]bool{}
	for _, d := range ds {
		for _, name := range d.Grammar.Order {
			out[name] = true
		}
	}
	return out
}

// OrderDSLs returns DSL plugins in a deterministic order: dependencies before
// dependents (by requires), then by plugin ID.
func OrderDSLs(ds []*Plugin) ([]*Plugin, error) {
	byID := map[string]*Plugin{}
	for _, d := range ds {
		byID[d.Manifest.ID] = d
	}
	state := map[string]int{}
	var out []*Plugin
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case 2:
			return nil
		case 1:
			return fmt.Errorf("cyclic plugin requirement involving %q", id)
		}
		state[id] = 1
		p := byID[id]
		var deps []string
		for _, req := range p.Manifest.Requires {
			if dep, ok := byID[req]; ok {
				deps = append(deps, dep.Manifest.ID)
			}
		}
		sort.Strings(deps)
		for _, dep := range deps {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = 2
		out = append(out, p)
		return nil
	}
	var ids []string
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// MergeRules combines language, DSL and user rules into one deterministic list.
// Order: phase (desugar → normalize → verify), priority (descending),
// user rules over plugin rules on ties, then topological plugin order.
// Rules with the same ID override earlier definitions; ambiguous overlaps at
// equal phase/priority are rejected.
func MergeRules(lang *Plugin, ds []*Plugin, user []*rules.Rule, disabled []string, g *peg.Grammar) ([]*rules.Rule, error) {
	ordered, err := OrderDSLs(ds)
	if err != nil {
		return nil, err
	}
	sources := []*Plugin{lang}
	sources = append(sources, ordered...)
	off := map[string]bool{}
	for _, d := range disabled {
		off[d] = true
		if idx := strings.LastIndexByte(d, ':'); idx >= 0 {
			off[d[idx+1:]] = true
		}
	}
	byID := map[string]*rules.Rule{}
	var all []*rules.Rule
	add := func(r *rules.Rule) {
		if off[r.ID] || off[r.ShortName()] {
			return
		}
		if _, exists := byID[r.ID]; !exists {
			all = append(all, r)
		}
		byID[r.ID] = r // later definitions override earlier ones
	}
	rank := 0
	for _, p := range sources {
		for _, r := range p.Rules {
			cp := *r
			cp.Rank = rank
			add(&cp)
		}
		rank++
	}
	for _, r := range user {
		cp := *r
		cp.User = true
		cp.Rank = rank
		if cp.ID == "" {
			cp.ID = cp.Name
		}
		if cp.Origin == "" {
			cp.Origin = "user"
		}
		if cp.Phase == "" {
			cp.Phase = rules.PhaseNormalize
		}
		add(&cp)
	}
	var final []*rules.Rule
	for _, r := range all {
		final = append(final, byID[r.ID])
	}
	sort.SliceStable(final, func(i, j int) bool {
		a, b := final[i], final[j]
		pa, pb := rules.PhaseOrder(a.Phase), rules.PhaseOrder(b.Phase)
		if pa != pb {
			return pa < pb
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if a.User != b.User {
			return a.User
		}
		if a.Rank != b.Rank {
			return a.Rank < b.Rank
		}
		return a.Seq < b.Seq
	})
	if g != nil {
		if err := rules.ValidatePatterns(final, g); err != nil {
			return nil, err
		}
	}
	for i := 0; i < len(final); i++ {
		final[i].Rank = i
		for j := i + 1; j < len(final); j++ {
			if rules.PatternsConflict(final[i], final[j]) {
				return nil, fmt.Errorf("ambiguous rules %q and %q: same phase %q and priority %d match %q; use priority or --disable-rule",
					final[i].ID, final[j].ID, final[i].Phase, final[i].Priority,
					rules.PatternRootName(final[i].Pattern))
			}
		}
	}
	return final, nil
}

// FormatRules renders the merged rule list for --dump-rules.
func FormatRules(rs []*rules.Rule) string {
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "%-28s phase=%-9s priority=%-3d origin=%s%s\n",
			r.ID, r.Phase, r.Priority, r.Origin, map[bool]string{true: " (user)"}[r.User])
	}
	return b.String()
}

// DiscoverDefaultPaths returns existing user plugin directories.
func DiscoverDefaultPaths() []string {
	var out []string
	env := os.Getenv("ASTRULES_PLUGIN_PATH")
	if env != "" {
		for _, p := range filepath.SplitList(env) {
			if p != "" {
				out = append(out, p)
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".astrules", "plugins"))
	}
	if wd, err := os.Getwd(); err == nil {
		out = append(out, filepath.Join(wd, ".astrules", "plugins"))
	}
	filtered := out[:0]
	for _, p := range out {
		if strings.TrimSpace(p) != "" {
			filtered = append(filtered, p)
		}
	}
	return filtered
}
