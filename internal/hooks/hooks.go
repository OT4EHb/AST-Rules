package hooks

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Symbol is an external symbol contributed by a context provider.
type Symbol struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Type string `json:"type,omitempty"`
}

// Request is one JSON line sent to a hooks subprocess.
type Request struct {
	Op       string            `json:"op"`                 // "imports", "resolve", "predicate"
	File     string            `json:"file,omitempty"`     // original source path
	Offset   int               `json:"offset,omitempty"`   // byte offset in original source
	Text     string            `json:"text,omitempty"`     // identifier or snippet
	Node     string            `json:"node,omitempty"`     // CST node name
	Captures map[string]string `json:"captures,omitempty"` // named captures
	Context  string            `json:"context,omitempty"`  // preprocessed source / context text
	Source   string            `json:"source,omitempty"`   // original (unpreprocessed) source
	Arg      string            `json:"arg,omitempty"`      // predicate name or argument
	Args     map[string]string `json:"args,omitempty"`
}

// Response is one JSON line returned by a hooks subprocess.
type Response struct {
	Kind        string          `json:"kind,omitempty"`
	Type        string          `json:"type,omitempty"`
	Resolves    *bool           `json:"resolves,omitempty"`
	Diagnostics []string        `json:"diagnostics,omitempty"`
	Symbols     []Symbol        `json:"symbols,omitempty"`
	Predicates  map[string]bool `json:"predicates,omitempty"`
	Error       string          `json:"error,omitempty"`
}

// Client manages a plugin hooks subprocess speaking newline-delimited JSON.
// The process is started lazily on the first call and reused for the run.
type Client struct {
	cmdline string
	timeout time.Duration

	mu          sync.Mutex
	cmd         *exec.Cmd
	in          io.WriteCloser
	out         *bufio.Reader
	cache       map[string]Response
	contextSent bool
}

// New creates a client for cmdline. A zero timeout defaults to 10 seconds.
func New(cmdline string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Client{cmdline: cmdline, timeout: timeout, cache: map[string]Response{}}
}

// CommandLine returns the configured command.
func (c *Client) CommandLine() string { return c.cmdline }

// Call sends a request and returns the parsed response. Responses are memoized
// for the lifetime of the client.
func (c *Client) Call(req Request) (Response, error) {
	if c == nil || strings.TrimSpace(c.cmdline) == "" {
		return Response{}, nil
	}
	// Context is constant for the lifetime of a hooks subprocess: send it once
	// and keep it out of the memoization key so the cache stays small.
	keyReq := req
	keyReq.Context, keyReq.Source = "", ""
	keyBytes, err := json.Marshal(keyReq)
	if err != nil {
		return Response{}, err
	}
	key := string(keyBytes)
	c.mu.Lock()
	defer c.mu.Unlock()
	if resp, ok := c.cache[key]; ok {
		return resp, nil
	}
	if c.contextSent {
		req.Context, req.Source = "", ""
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	if err := c.start(); err != nil {
		return Response{}, err
	}
	if _, err := c.in.Write(append(payload, '\n')); err != nil {
		return Response{}, fmt.Errorf("hooks %q write: %w", c.cmdline, err)
	}
	timer := time.AfterFunc(c.timeout, func() {
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
	})
	line, err := c.out.ReadBytes('\n')
	timer.Stop()
	if err != nil {
		return Response{}, fmt.Errorf("hooks %q read: %w", c.cmdline, err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{}, fmt.Errorf("hooks %q invalid response %q: %w", c.cmdline, strings.TrimSpace(string(line)), err)
	}
	if resp.Error != "" {
		return Response{}, fmt.Errorf("hooks %q: %s", c.cmdline, resp.Error)
	}
	c.contextSent = true
	c.cache[key] = resp
	return resp, nil
}

func (c *Client) start() error {
	if c.in != nil {
		return nil
	}
	expanded, err := ExpandCommand(c.cmdline, "")
	if err != nil {
		return err
	}
	args, err := SplitCommand(expanded)
	if err != nil {
		return err
	}
	cmd := exec.Command(args[0], args[1:]...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("hooks %q start: %w", c.cmdline, err)
	}
	c.cmd = cmd
	c.in = in
	c.out = bufio.NewReader(out)
	return nil
}

// Close terminates the hooks subprocess if it was started.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd == nil || c.cmd.Process == nil {
		return nil
	}
	_ = c.in.Close()
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
	c.cmd = nil
	c.in = nil
	c.out = nil
	return nil
}

// SourceMap maps lines in preprocessed output back to the original source.
type SourceMap struct {
	OrigFile string
	OrigPath string
	Lines    map[int]int // preprocessed 1-based line -> original 1-based line
}

// Original maps a preprocessed line/column back to original line/column.
func (m *SourceMap) Original(outLine, outCol int) (int, int) {
	if m == nil || m.Lines == nil {
		return outLine, outCol
	}
	best := 0
	for k := range m.Lines {
		if k <= outLine && k > best {
			best = k
		}
	}
	if best == 0 {
		return outLine, outCol
	}
	return m.Lines[best] + (outLine - best), outCol
}

// ParseSourceMap parses cpp/clang line markers such as `# 12 "input.c" 1`.
func ParseSourceMap(pp, origPath string) *SourceMap {
	m := &SourceMap{OrigFile: origPath, OrigPath: origPath, Lines: map[int]int{}}
	outLine := 1
	for _, line := range strings.Split(pp, "\n") {
		if rest, ok := parseMarker(line); ok {
			fields := strings.Fields(rest)
			if len(fields) >= 2 {
				if n, err := strconv.Atoi(fields[0]); err == nil {
					file := strings.Trim(fields[1], "\"")
					if file == origPath || filepath.Base(file) == filepath.Base(origPath) {
						m.Lines[outLine] = n
					}
				}
			}
			continue // line markers are not part of the compiler's output text
		}
		outLine++
	}
	if len(m.Lines) == 0 {
		m.Lines[1] = 1
	}
	return m
}

func parseMarker(line string) (string, bool) {
	if strings.HasPrefix(line, "#line ") {
		return strings.TrimSpace(line[len("#line "):]), true
	}
	if strings.HasPrefix(line, "# ") {
		return strings.TrimSpace(line[2:]), true
	}
	return "", false
}

// Preprocess runs cmdline on a temporary copy of src and returns its stdout
// plus a source map to the original lines. It never replaces the source used
// for transformation; the output is only semantic context.
func Preprocess(cmdline, path, src string) (string, *SourceMap, error) {
	if strings.TrimSpace(cmdline) == "" {
		return "", nil, nil
	}
	tmp, err := os.CreateTemp("", "astrules-pp-*"+filepath.Ext(path))
	if err != nil {
		return "", nil, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(src); err != nil {
		tmp.Close()
		return "", nil, err
	}
	if err := tmp.Close(); err != nil {
		return "", nil, err
	}
	expanded, err := ExpandCommand(cmdline, name)
	if err != nil {
		return "", nil, err
	}
	args, err := SplitCommand(expanded)
	if err != nil {
		return "", nil, err
	}
	cmd := exec.Command(args[0], args[1:]...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		return "", nil, fmt.Errorf("preprocess %q failed (%w): %s", cmdline, err, strings.TrimSpace(string(data)))
	}
	pp := string(data)
	// Line markers emitted by cpp/clang refer to the temporary input file.
	sm := ParseSourceMap(pp, name)
	sm.OrigFile, sm.OrigPath = path, path
	return pp, sm, nil
}

// ExpandCommand substitutes portable placeholders in plugin command lines:
// {file} (temp source path), {astrules} (this executable), {cxx}, {cc}.
func ExpandCommand(cmdline, file string) (string, error) {
	exe := os.Getenv("ASTRULES_BIN")
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return "", err
		}
	}
	cxx := os.Getenv("ASTRULES_CXX")
	if cxx == "" {
		cxx = "clang++"
	}
	cc := os.Getenv("ASTRULES_CC")
	if cc == "" {
		cc = "clang"
	}
	r := strings.NewReplacer(
		"{astrules}", quoteArg(exe),
		"{cxx}", quoteArg(cxx),
		"{cc}", quoteArg(cc),
	)
	if file != "" {
		r = strings.NewReplacer(
			"{astrules}", quoteArg(exe),
			"{cxx}", quoteArg(cxx),
			"{cc}", quoteArg(cc),
			"{file}", quoteArg(file),
			"$FILE", quoteArg(file),
			"%FILE%", quoteArg(file),
		)
	}
	return r.Replace(cmdline), nil
}

func quoteArg(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, " \t\"'") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// SplitCommand splits a command line on whitespace, honouring single/double quotes.
func SplitCommand(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	var quote byte
	inToken := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			inToken = true
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote in command")
	}
	if inToken {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	return args, nil
}

// Resolver combines context from hooks subprocesses of selected plugins.
type Resolver struct {
	Clients  []*Client
	Context  string
	Map      *SourceMap
	File     string
	Source   string
	Imported []Symbol
}

// NewResolver creates a resolver from hook command lines in plugin order.
func NewResolver(commands []string, file, src, context string, sm *SourceMap) *Resolver {
	r := &Resolver{Context: context, Map: sm, File: file, Source: src}
	for _, cmd := range commands {
		if strings.TrimSpace(cmd) != "" {
			r.Clients = append(r.Clients, New(cmd, 10*time.Second))
		}
	}
	return r
}

// Empty reports whether no hook clients are configured.
func (r *Resolver) Empty() bool { return r == nil || len(r.Clients) == 0 }

// Close shuts down all hook subprocesses.
func (r *Resolver) Close() {
	if r == nil {
		return
	}
	for _, c := range r.Clients {
		_ = c.Close()
	}
}

// LoadImports asks the hooks for external symbols contributed by imports.
func (r *Resolver) LoadImports() error {
	if r == nil {
		return nil
	}
	var seen = map[string]bool{}
	for _, c := range r.Clients {
		resp, err := c.Call(Request{
			Op: "imports", File: r.File, Context: r.Context, Source: r.Source,
		})
		if err != nil {
			return err
		}
		for _, s := range resp.Symbols {
			if s.Name == "" || seen[s.Name] {
				continue
			}
			seen[s.Name] = true
			r.Imported = append(r.Imported, s)
		}
	}
	return nil
}

// Resolve queries hooks for a symbol at the given offset in the original source.
// The final bool reports whether any hook answered.
func (r *Resolver) Resolve(name string, offset int, node string, captures map[string]string) (kind, typ string, resolves bool, ok bool) {
	if r == nil || name == "" {
		return "", "", false, false
	}
	for _, c := range r.Clients {
		resp, err := c.Call(Request{
			Op: "resolve", File: r.File, Offset: offset,
			Text: name, Node: node, Captures: captures, Context: r.Context, Source: r.Source,
		})
		if err != nil {
			if os.Getenv("ASTRULES_DEBUG") != "" {
				fmt.Fprintf(os.Stderr, "astrules: hooks resolve error: %v\n", err)
			}
			continue
		}
		if resp.Resolves != nil || resp.Kind != "" || resp.Type != "" {
			resolves := resp.Resolves == nil || *resp.Resolves
			return resp.Kind, resp.Type, resolves, true
		}
	}
	return "", "", false, false
}

// Predicate asks hooks to evaluate a named semantic predicate &{name(arg)}.
// The final bool reports whether any hook answered.
func (r *Resolver) Predicate(name, arg, text string, offset int, captures map[string]string) (bool, bool) {
	if r == nil || name == "" {
		return false, false
	}
	for _, c := range r.Clients {
		resp, err := c.Call(Request{
			Op: "predicate", File: r.File, Offset: offset,
			Arg: name, Text: text, Captures: captures, Context: r.Context, Source: r.Source,
		})
		if err != nil {
			if os.Getenv("ASTRULES_DEBUG") != "" {
				fmt.Fprintf(os.Stderr, "astrules: hooks predicate error: %v\n", err)
			}
			continue
		}
		if v, ok := resp.Predicates[name]; ok {
			return v, true
		}
		if resp.Resolves != nil {
			return *resp.Resolves, true
		}
	}
	return false, false
}

// Symbols returns the imported symbols collected by LoadImports.
func (r *Resolver) Symbols() []Symbol {
	if r == nil {
		return nil
	}
	return r.Imported
}

// SortedSymbolNames returns imported symbol names in deterministic order.
func (r *Resolver) SortedSymbolNames() []string {
	if r == nil {
		return nil
	}
	var names []string
	for _, s := range r.Imported {
		names = append(names, s.Name)
	}
	sort.Strings(names)
	return names
}
