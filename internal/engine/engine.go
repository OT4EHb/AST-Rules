package engine

import (
	"fmt"
	"os"
	"strings"

	"astrules/internal/hooks"
	"astrules/internal/peg"
	"astrules/internal/plugin"
	"astrules/internal/rules"
	"astrules/internal/sema"
)

// Options configures one transformation run.
type Options struct {
	Lang          string
	DSLs          []string
	Rules         []string // optional user rules
	DisabledRules []string // disable plugin or user rules by ID / short name
	MaxIter       int
	Strict        bool
	DumpAST       bool
	DumpSyms      bool
	DumpRules     bool
	SourcePath    string // original file path (used by hooks/preprocess)
}

// Report summarizes a transformation run for diagnostics.
type Report struct {
	Changes    int
	Applied    []string
	BaseSem    *sema.Result
	ASTDump    string
	SymbolDump string
	RuleDump   string
	Warnings   []string
}

// Run transforms src from an extended dialect into the pure base language.
// Rules are loaded from plugins (language + selected DSLs) and optionally from
// user files, merged deterministically, then executed phase by phase.
func Run(reg *plugin.Registry, opts Options, src string) (string, *Report, error) {
	lang, err := resolveLang(reg, opts.Lang)
	if err != nil {
		return "", nil, err
	}
	ds, seen, err := resolveDSLs(reg, opts.DSLs)
	if err != nil {
		return "", nil, err
	}
	for _, d := range ds {
		for _, req := range d.Manifest.Requires {
			dep, err := reg.Get(req)
			if err != nil {
				return "", nil, fmt.Errorf("DSL %q requires unknown plugin %q", d.Manifest.ID, req)
			}
			if !seen[dep.Manifest.ID] {
				return "", nil, fmt.Errorf("DSL %q requires %q (add --dsl=%s)",
					d.Manifest.ID, dep.Manifest.ID, dep.Manifest.ID)
			}
		}
		for _, conflict := range d.Manifest.Conflicts {
			other, err := reg.Get(conflict)
			if err == nil && seen[other.Manifest.ID] {
				return "", nil, fmt.Errorf("DSL %q conflicts with %q",
					d.Manifest.ID, other.Manifest.ID)
			}
		}
	}

	combined, contract, err := plugin.Compose(lang, ds)
	if err != nil {
		return "", nil, err
	}

	resolver, err := buildResolver(lang, ds, opts.SourcePath, src)
	if err != nil {
		return "", nil, err
	}
	defer resolver.Close()

	var userRules []*rules.Rule
	for _, f := range opts.Rules {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", nil, fmt.Errorf("rules %s: %w", f, err)
		}
		parsed, err := rules.ParseRules(f, string(data))
		if err != nil {
			return "", nil, err
		}
		for _, r := range parsed {
			r.Origin = "user"
		}
		userRules = append(userRules, parsed...)
	}
	ruleList, err := plugin.MergeRules(lang, ds, userRules, opts.DisabledRules, combined)
	if err != nil {
		return "", nil, err
	}

	rep := &Report{}
	if opts.DumpRules {
		rep.RuleDump = plugin.FormatRules(ruleList)
	}

	maxIter := opts.MaxIter
	if maxIter <= 0 {
		maxIter = 8
	}
	budget := maxIter
	cur := src

	// Phase 1: desugar DSL syntax using the composed grammar and contract.
	desugar := byPhase(ruleList, rules.PhaseDesugar)
	cur, err = runPhase(cur, lang.Manifest.Start, combined, contract, desugar, &budget, rep, "desugar", opts.DumpAST, resolver)
	if err != nil {
		return "", rep, err
	}

	// Phase 2: normalize using the base language grammar only. This guarantees
	// that no DSL syntax survives desugaring.
	normalize := byPhase(ruleList, rules.PhaseNormalize)
	cur, err = runPhase(cur, lang.Manifest.Start, lang.Grammar, lang.Contract, normalize, &budget, rep, "normalize", false, resolver)
	if err != nil {
		return "", rep, fmt.Errorf("desugared output is not valid %s: %w", lang.Manifest.ID, err)
	}

	// Final base parse and semantic pass.
	baseRoot, baseSem, err := parseAndAnalyze(cur, lang.Manifest.Start, lang.Grammar, lang.Contract, resolver)
	if err != nil {
		return "", rep, fmt.Errorf("desugared output is not valid %s: %w", lang.Manifest.ID, err)
	}
	rep.BaseSem = baseSem
	if opts.DumpAST {
		rep.ASTDump = baseRoot.Dump(0)
	}
	if opts.DumpSyms {
		rep.SymbolDump = rep.BaseSem.DumpSymbols()
	}

	if opts.Strict {
		dslRules := plugin.DSLRuleNames(ds)
		baseRoot.Walk(func(n *peg.Node) {
			if dslRules[n.Name] {
				rep.Warnings = append(rep.Warnings,
					fmt.Sprintf("DSL node %q survived at %d:%d", n.Name, n.Line, n.Col))
			}
		})
		rep.Warnings = append(rep.Warnings, rules.CheckVerify(baseRoot, byPhase(ruleList, rules.PhaseVerify))...)
		if len(rep.Warnings) > 0 {
			return "", rep, fmt.Errorf("strict check failed: %s", strings.Join(rep.Warnings, "; "))
		}
		if len(rep.BaseSem.Diagnostics) > 0 {
			return "", rep, fmt.Errorf("semantic check failed: %s",
				strings.Join(rep.BaseSem.Diagnostics, "; "))
		}
	}
	return cur, rep, nil
}

// DumpRules returns the merged, ordered rule list without transforming input.
func DumpRules(reg *plugin.Registry, opts Options) (string, error) {
	lang, err := resolveLang(reg, opts.Lang)
	if err != nil {
		return "", err
	}
	ds, _, err := resolveDSLs(reg, opts.DSLs)
	if err != nil {
		return "", err
	}
	combined, _, err := plugin.Compose(lang, ds)
	if err != nil {
		return "", err
	}
	var userRules []*rules.Rule
	for _, f := range opts.Rules {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("rules %s: %w", f, err)
		}
		parsed, err := rules.ParseRules(f, string(data))
		if err != nil {
			return "", err
		}
		for _, r := range parsed {
			r.Origin = "user"
		}
		userRules = append(userRules, parsed...)
	}
	ruleList, err := plugin.MergeRules(lang, ds, userRules, opts.DisabledRules, combined)
	if err != nil {
		return "", err
	}
	return plugin.FormatRules(ruleList), nil
}

func buildResolver(lang *plugin.Plugin, ds []*plugin.Plugin, file, src string) (*hooks.Resolver, error) {
	if file == "" || file == "-" {
		file = "<stdin>"
	}
	var context string
	var sm *hooks.SourceMap
	if strings.TrimSpace(lang.Manifest.Preprocess) != "" {
		pp, m, err := hooks.Preprocess(lang.Manifest.Preprocess, file, src)
		if err != nil {
			// Preprocessing is strictly optional semantic context: DSL syntax may
			// not be valid host code, or the external tool may be unavailable.
			debugf("preprocess skipped: %v", err)
		} else {
			context = pp
			sm = m
		}
	}
	var cmds []string
	if strings.TrimSpace(lang.Manifest.Hooks) != "" {
		cmds = append(cmds, lang.Manifest.Hooks)
	}
	for _, d := range ds {
		if strings.TrimSpace(d.Manifest.Hooks) != "" {
			cmds = append(cmds, d.Manifest.Hooks)
		}
	}
	r := hooks.NewResolver(cmds, file, src, context, sm)
	if !r.Empty() {
		if err := r.LoadImports(); err != nil {
			debugf("hooks imports skipped: %v", err)
		}
	}
	return r, nil
}

func debugf(format string, args ...any) {
	if os.Getenv("ASTRULES_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "astrules: "+format+"\n", args...)
	}
}

func attachPredicates(p *peg.Parser, resolver *hooks.Resolver) {
	if resolver == nil || resolver.Empty() {
		return
	}
	p.PredicateHook = func(name, arg, text string, pos int, caps map[string]*peg.Node) (bool, bool) {
		// Local declarations and imported symbols take precedence over hooks.
		if ok, handled := p.CheckSymbolKind(name, text); handled {
			return ok, true
		}
		textCaps := map[string]string{}
		for k, v := range caps {
			if v == nil {
				continue
			}
			if t := strings.TrimSpace(v.TokenText()); t != "" {
				textCaps[k] = t
			} else {
				textCaps[k] = strings.TrimSpace(v.Text)
			}
		}
		ok, handled := resolver.Predicate(name, arg, text, pos, textCaps)
		if os.Getenv("ASTRULES_DEBUG") != "" {
			debugf("predicate %s(%q) arg=%q = %v (handled=%v)", name, text, arg, ok, handled)
		}
		return ok, handled
	}
}

// parseAndAnalyze parses src, runs the semantic pass, and re-parses once with
// the resulting local symbol kinds so parse-time predicates see declarations
// from earlier in the file. Local symbols always win over hook answers.
func parseAndAnalyze(src, start string, g *peg.Grammar, c *sema.Contract,
	resolver *hooks.Resolver) (*peg.Node, *sema.Result, error) {
	p := peg.NewParser(g, src)
	attachPredicates(p, resolver)
	root, err := p.Parse(start)
	if err != nil {
		return nil, nil, err
	}
	res := sema.AnalyzeWith(root, c, resolver)
	if len(res.Symbols) == 0 {
		return root, res, nil
	}
	kinds := map[string]string{}
	for _, sym := range res.Symbols {
		if sym != nil && sym.Name != "" {
			kinds[sym.Name] = sym.Kind
		}
	}
	p2 := peg.NewParser(g, src)
	attachPredicates(p2, resolver)
	p2.SymbolKinds = kinds
	if root2, err2 := p2.Parse(start); err2 == nil {
		root = root2
		res = sema.AnalyzeWith(root, c, resolver)
	}
	return root, res, nil
}

func resolveLang(reg *plugin.Registry, id string) (*plugin.Plugin, error) {
	p, err := reg.Get(id)
	if err != nil {
		return nil, err
	}
	if p.Manifest.Kind != "lang" {
		return nil, fmt.Errorf("%q is not a language plugin", p.Manifest.ID)
	}
	return p, nil
}

func resolveDSLs(reg *plugin.Registry, ids []string) ([]*plugin.Plugin, map[string]bool, error) {
	var ds []*plugin.Plugin
	seen := map[string]bool{}
	for _, id := range ids {
		d, err := reg.Get(id)
		if err != nil {
			return nil, nil, err
		}
		if seen[d.Manifest.ID] {
			continue
		}
		seen[d.Manifest.ID] = true
		ds = append(ds, d)
	}
	return ds, seen, nil
}

func byPhase(rs []*rules.Rule, phase string) []*rules.Rule {
	var out []*rules.Rule
	for _, r := range rs {
		if r.Phase == phase || (phase == rules.PhaseDesugar && r.Phase == "") {
			out = append(out, r)
		}
	}
	return out
}

func runPhase(cur, start string, g *peg.Grammar, c *sema.Contract, rs []*rules.Rule,
	budget *int, rep *Report, label string, dumpInitialAST bool, resolver *hooks.Resolver) (string, error) {
	if len(rs) == 0 {
		return cur, nil
	}
	for *budget > 0 {
		root, _, err := parseAndAnalyze(cur, start, g, c, resolver)
		if err != nil {
			return "", fmt.Errorf("%s iteration %d: %w", label, rep.Changes+1, err)
		}
		if dumpInitialAST {
			rep.ASTDump = root.Dump(0)
			dumpInitialAST = false
		}
		repls, err := rules.SelectWith(root, cur, rs, resolver)
		if err != nil {
			return "", err
		}
		if len(repls) == 0 {
			break
		}
		for _, r := range repls {
			rep.Applied = append(rep.Applied, r.Rule)
		}
		cur = rules.Apply(cur, repls)
		rep.Changes++
		*budget--
		if os.Getenv("ASTRULES_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "--- %s iteration %d ---\n%s\n", label, rep.Changes, cur)
		}
	}
	return cur, nil
}
