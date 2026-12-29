package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"astrules/internal/build"
	"astrules/internal/engine"
	"astrules/internal/hooks"
	"astrules/internal/plugin"
	"astrules/plugins"
)

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			*l = append(*l, item)
		}
	}
	return nil
}

const version = "0.1.0"

func main() {
	var (
		lang         = flag.String("lang", "c", "language plugin id")
		dsls          listFlag
		rulesFiles    listFlag
		disabledRules listFlag
		extraPlugins  listFlag
		listPlugins   = flag.Bool("list-plugins", false, "list available plugins and exit")
		dumpRules     = flag.Bool("dump-rules", false, "print merged rules and exit")
		output       = flag.String("o", "", "output file (default: stdout)")
		check        = flag.Bool("check", false, "verify only, do not write output")
		dumpAST      = flag.Bool("dump-ast", false, "dump CST to stderr")
		dumpSyms     = flag.Bool("dump-symbols", false, "dump symbol table to stderr")
		maxIter      = flag.Int("max-iter", 8, "maximum desugaring iterations")
		strict       = flag.Bool("strict", true, "fail on surviving DSL nodes or unresolved symbols")
		relaxed      = flag.Bool("relaxed", false, "disable strict verification")
		verifyCmd    = flag.String("verify-cmd", "", "external compiler/checker command ({file} placeholder)")
		useCache     = flag.Bool("cache", false, "enable result cache in .astrules/cache")
		cacheDir     = flag.String("cache-dir", "", "enable result cache in this directory")
		showVersion  = flag.Bool("version", false, "print version and exit")
		hookPlugin   = flag.String("hook", "", "run as JSON stdio semantic hooks subprocess for a plugin")
	)
	flag.Var(&dsls, "dsl", "DSL plugin id (repeatable or comma-separated)")
	flag.Var(&rulesFiles, "rules", "user rules file (repeatable or comma-separated)")
	flag.Var(&disabledRules, "disable-rule", "disable a rule by id or short name (repeatable)")
	flag.Var(&extraPlugins, "plugin", "path to a user plugin directory (repeatable)")
	flag.CommandLine.Parse(reorderArgs(os.Args[1:]))

	if *showVersion {
		fmt.Println("astrules " + version)
		return
	}

	if *hookPlugin != "" {
		if err := hooks.Serve(*hookPlugin, os.Stdin, os.Stdout); err != nil {
			fatal(err)
		}
		return
	}

	reg := plugin.NewRegistry()
	if err := reg.LoadFS(plugins.Embedded, "builtin"); err != nil {
		fatal(err)
	}
	for _, dir := range plugin.DiscoverDefaultPaths() {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			if err := reg.LoadDir(dir); err != nil {
				fatal(err)
			}
		}
	}
	for _, dir := range extraPlugins {
		if err := reg.LoadDir(dir); err != nil {
			fatal(err)
		}
	}

	if *listPlugins {
		fmt.Println("languages:")
		for _, id := range reg.Languages {
			fmt.Printf("  %s  %s\n", id, reg.Plugins[id].Manifest.Name)
		}
		fmt.Println("dsls:")
		for _, id := range reg.DSLs {
			fmt.Printf("  %s  %s (point=%s, entry=%s)\n", id,
				reg.Plugins[id].Manifest.Name,
				reg.Plugins[id].Manifest.Point, reg.Plugins[id].Manifest.Entry)
		}
		return
	}

	if *dumpRules {
		dump, err := engine.DumpRules(reg, engine.Options{
			Lang: *lang, DSLs: dsls, Rules: rulesFiles, DisabledRules: disabledRules,
		})
		if err != nil {
			fatal(err)
		}
		fmt.Print(dump)
		return
	}

	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: astrules [flags] <input-file | ->")
		fmt.Fprintln(os.Stderr, "run 'astrules --list-plugins' to see available plugins")
		os.Exit(2)
	}

	inputPath := flag.Arg(0)
	var src []byte
	var err error
	if inputPath == "-" {
		src, err = io.ReadAll(os.Stdin)
	} else {
		src, err = os.ReadFile(inputPath)
	}
	if err != nil {
		fatal(err)
	}

	opts := engine.Options{
		Lang:          *lang,
		DSLs:          dsls,
		Rules:         rulesFiles,
		DisabledRules: disabledRules,
		MaxIter:       *maxIter,
		Strict:        *strict && !*relaxed,
		DumpAST:       *dumpAST,
		DumpSyms:      *dumpSyms,
		SourcePath:    inputPath,
	}

	var cache *build.Cache
	if *cacheDir != "" {
		cache = build.NewCache(*cacheDir)
	} else if *useCache {
		cache = build.NewCache(filepath.Join(".astrules", "cache"))
	}

	var out string
	var rep *engine.Report
	var key string
	cached := false
	if cache != nil {
		key, err = cache.Key(reg, opts, string(src))
		if err != nil {
			fatal(err)
		}
		if !*dumpAST && !*dumpSyms {
			if out, cached, err = cache.Load(key); err != nil {
				fatal(err)
			}
		}
	}
	if cached {
		rep = &engine.Report{}
	} else {
		out, rep, err = engine.Run(reg, opts, string(src))
		if *dumpAST && rep != nil && rep.ASTDump != "" {
			fmt.Fprint(os.Stderr, rep.ASTDump)
		}
		if *dumpSyms && rep != nil && rep.SymbolDump != "" {
			fmt.Fprint(os.Stderr, rep.SymbolDump)
		}
		if *dumpRules && rep != nil && rep.RuleDump != "" {
			fmt.Fprint(os.Stderr, rep.RuleDump)
		}
		if err != nil {
			fatal(err)
		}
	}

	langPlugin, err := reg.Get(opts.Lang)
	if err != nil {
		fatal(err)
	}
	ext := ".txt"
	if len(langPlugin.Manifest.Extensions) > 0 {
		ext = langPlugin.Manifest.Extensions[0]
	}
	if err := build.Verify(*verifyCmd, out, ext); err != nil {
		fatal(err)
	}
	if cache != nil && !cached {
		if err := cache.Store(key, out); err != nil {
			fatal(err)
		}
	}
	if cached {
		fmt.Fprintln(os.Stderr, "astrules: cache hit")
	} else {
		fmt.Fprintf(os.Stderr, "astrules: applied %d change(s): %s\n",
			rep.Changes, strings.Join(rep.Applied, ", "))
	}
	if *check {
		return
	}
	if *output != "" {
		if err := os.WriteFile(*output, []byte(out), 0644); err != nil {
			fatal(err)
		}
	} else {
		if _, err := os.Stdout.WriteString(out); err != nil {
			fatal(err)
		}
	}
}

// reorderArgs lets flags appear after the positional input file.
func reorderArgs(args []string) []string {
	valueFlags := map[string]bool{
		"-lang": true, "--lang": true,
		"-dsl": true, "--dsl": true,
		"-rules": true, "--rules": true,
		"-disable-rule": true, "--disable-rule": true,
		"-plugin": true, "--plugin": true,
		"-o": true, "--o": true,
		"-max-iter": true, "--max-iter": true,
		"-verify-cmd": true, "--verify-cmd": true,
		"-cache-dir": true, "--cache-dir": true,
		"-hook": true, "--hook": true,
	}
	var flags, positional []string
	endOfFlags := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			endOfFlags = true
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := a
			if eq := strings.IndexByte(a, '='); eq >= 0 {
				name = a[:eq]
			}
			if valueFlags[name] && !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			positional = append(positional, a)
		}
	}
	if endOfFlags {
		return append(append(flags, "--"), positional...)
	}
	return append(flags, positional...)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "astrules: error:", err)
	os.Exit(1)
}
