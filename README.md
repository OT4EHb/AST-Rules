# AST-Rules

A standalone CLI for **semantics-aware AST rewriting and full desugaring** of
extended programming languages into their host language.

The grammar of the host language and its semantic contract are supplied by
**plugins** (bundled inside the binary or loaded from disk). DSL plugins add new
syntax at declared extension points and ship their own desugaring rules.
Optional **semantic hooks** (JSON over stdio, provided by the binary itself or
by external tools) supply compiler-backed type/import information without
replacing the original source.

## Build

```sh
go build -o astrules ./cmd/astrules
# static cross-platform binary:
CGO_ENABLED=0 go build -o astrules ./cmd/astrules
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o astrules-linux ./cmd/astrules
```

Only the Go standard library is used; `plugins/` is embedded with `embed.FS`.

## Usage

```sh
astrules --list-plugins
astrules --dump-rules --lang=c --dsl=bfs
astrules --lang=c --dsl=bfs example/input.c -o out.c
astrules --lang=c --dsl=bfs --check example/input.c
astrules --lang=cpp --dsl=cpp.sync example/cpp/input.cpp -o out.cpp
astrules --lang=cpp --dsl=cpp.sync --dump-symbols \
  --verify-cmd='clang++ -std=c++17 -Wall -Wextra -fsyntax-only {file}' example/cpp/input.cpp
astrules --lang=c --dsl=bfs --cache \
  --verify-cmd='clang -std=c11 -Wall -Wextra -fsyntax-only {file}' example/input.c -o out.c
```

| Flag | Meaning |
|---|---|
| `--lang` | language plugin id or short name (default `c` → `lang.c`, `cpp` → `lang.cpp`) |
| `--dsl` | DSL plugin id or short name, repeatable or comma-separated |
| `--rules` | user rules file, repeatable or comma-separated (overrides/adds to plugin rules) |
| `--disable-rule` | disable a rule by namespaced ID (`dsl.bfs:bfs_expand`) or short name |
| `--dump-rules` | print merged, ordered rules and exit |
| `--plugin` | extra user plugin directory, repeatable |
| `-o` | output file (default stdout) |
| `--check` | verify only, do not write output |
| `--dump-ast`, `--dump-symbols` | print CST / symbol table to stderr |
| `--max-iter` | maximum desugaring iterations (default 8) |
| `--strict` / `--relaxed` | fail on surviving DSL nodes or unresolved symbols (strict by default) |
| `--verify-cmd` | external compiler/checker command; `{file}` is replaced by a temp file with the generated code |
| `--cache`, `--cache-dir` | cache results by source, options, rules and plugin contents (`.astrules/cache` by default) |

Exit codes: `0` success, `1` parse/semantic/verification error, `2` usage error.

Environment: `ASTRULES_PLUGIN_PATH` (extra plugin dirs), `ASTRULES_CXX` /
`ASTRULES_CC` (compiler used by `{cxx}` / `{cc}` placeholders, default
`clang++` / `clang`), `ASTRULES_BIN` (override `{astrules}` executable path),
`ASTRULES_DEBUG` (diagnostic logging).

## Architecture

```
optional preprocess (-E) ──► semantic context (never replaces source)
                                    │
PEG grammar(s) ──► CST (byte spans, captures, trivia)
                       │            │
        semantics.json contract ─► scopes, symbols, kinds ──► hooks resolver
                       │
      plugin + user rules (desugar → normalize → verify)
                       │
        re-parse with base-only grammar + semantic pass
                       │
                 pure host-language source
```

- **PEG** is used for syntax only: scannerless, ordered choice gives DSL syntax
  priority, and a built-in packrat interpreter supports left recursion, named
  captures, exact byte spans and semantic predicates `&{is_type($name)}` /
  `&{is_value($name)}`.
- **Semantics** is a separate declarative pass driven by `semantics.json`
  (`scopes`, `declares`, `references`) merged across all loaded plugins.
  Precedence: local declarations > imported symbols > builtins. Rules can query
  `kind`, `resolves`, `type`, `text` in `where` expressions.
- **Rules** live in plugins (`"rules": "rules.meta"`) and/or user files. IDs are
  namespaced `<plugin-id>:<name>`; deterministic order is
  `phase → priority desc → user wins ties → topological plugin order → seq`.
  Conflicting rules at the same phase/priority/root are reported as errors.
- **Verification**: the result is always re-parsed with the base language's
  grammar (without DSL plugins) and re-checked semantically; `--verify-cmd`
  can additionally run a real compiler on the generated source.

## Plugin format

A plugin is a directory containing `plugin.json`, `grammar.peg` and optionally
`semantics.json`, `rules.meta`:

```json
{
  "api_version": 1,
  "id": "dsl.cpp.sync",
  "kind": "dsl",
  "name": "synchronized scope guard",
  "version": "0.1.0",
  "grammar": "grammar.peg",
  "semantics": "semantics.json",
  "rules": "rules.meta",
  "point": "statement",
  "entry": "SyncStatement"
}
```

Built-in plugins live in `plugins/`. User plugins are discovered in
`./.astrules/plugins`, `~/.astrules/plugins`, `$ASTRULES_PLUGIN_PATH`, or passed
explicitly with `--plugin=<dir>`. A user plugin with the same `id` overrides a
built-in one.

### Extending a language

The base grammar declares `@point statement -> Statement` (or `@point
expression -> Expr`). A DSL plugin declares `@point statement` and `@entry
SyncStatement`; the engine inserts the DSL entry as the first alternative of
`Statement` and merges the DSL rules and semantic contract at the rule level.

### Rules syntax

```
rule cpp_sync_expand {
  phase: desugar
  priority: 10
  match: SyncStatement(mtx:Name body:Block)
  where: resolves(mtx) == true && kind(mtx) == value
  generate: <<<
{
    std::lock_guard astrules_lock_($mtx);
    ${body:inner}
}
  >>>
}
```

### Semantic hooks and optional preprocessing

A language plugin may declare:

```json
"preprocess": "{cxx} -std=c++17 -E -x c++ {file}",
"hooks": "{astrules} --hook=lang.cpp"
```

`preprocess` is **optional context only**: it expands macros and `#include`
headers for the semantic hooks, while the transformed output always comes from
the original unpreprocessed source. Failed preprocessing is skipped with a
diagnostic under `ASTRULES_DEBUG`. Placeholders: `{file}` (temp source path),
`{astrules}` (this executable), `{cxx}`, `{cc}`.

`hooks` names a command speaking newline-delimited JSON on stdin/stdout. Requests
have `op` = `imports`, `resolve` or `predicate`, plus `file`, `offset`, `text`,
`node`, `captures`, `context`, `source`, `arg`; responses carry `symbols`,
`kind`, `type`, `resolves`, `predicates`, `diagnostics`, `error`. The built-in
`lang.cpp` hooks server (`astrules --hook=lang.cpp`) extracts C++ declarations
and macros from compiler-preprocessed context, so `is_type(std::mutex)`,
`is_value(m)` and `resolves(std::cout)` work with real headers.

## Tests

```sh
go test ./...
```

`internal/engine/engine_test.go` checks the golden pairs
`example/input.c` → `example/expected.c` (generated C compiles cleanly with
`clang -std=c11 -Wall -Wextra -fsyntax-only`) and
`example/cpp/input.cpp` → `example/cpp/expected.cpp` (generated C++ compiles
cleanly with `clang++ -std=c++17 -Wall -Wextra -fsyntax-only`), plus semantic
guards, hook predicates, DSL requirements/conflicts, plugin aliases and cache.

## Current status

- Built-in `lang.c` + `dsl.bfs` (BFS traversal desugaring) and `lang.cpp` +
  `dsl.cpp.sync` (`synchronized (mutex)` → C++17 `std::lock_guard`), both
  producing compiler-verified pure host code without `--rules`.
- Plugin-owned rules, deterministic rule merge/override/disable, `@point`
  grammar composition, semantic contract merging, `requires`/`conflicts`, and
  user override of built-in plugins by id.
- Optional compiler-backed semantic hooks via JSON stdio (`CGO_ENABLED=0`,
  stdlib only); local declarations take precedence over imports and builtins.
- Next steps: directory batching / build-system integration, richer C++ grammar
  (templates, lambdas, inheritance), additional language plugins.
