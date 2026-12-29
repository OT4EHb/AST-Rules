package build

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"astrules/internal/engine"
	"astrules/internal/plugin"
)

const Version = "0.1.0"

// Cache stores transformation results keyed by all inputs that affect them.
type Cache struct {
	Dir string
}

// NewCache enables caching in dir.
func NewCache(dir string) *Cache {
	return &Cache{Dir: dir}
}

// Key computes a deterministic hash of the source, options, rules and plugins.
func (c *Cache) Key(reg *plugin.Registry, opts engine.Options, src string) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "astrules/%s\n", Version)
	fmt.Fprintf(h, "lang=%s strict=%v maxiter=%d\n", opts.Lang, opts.Strict, opts.MaxIter)
	fmt.Fprintf(h, "dsls=%s\n", strings.Join(opts.DSLs, ","))
	fmt.Fprintf(h, "disabled=%s\n", strings.Join(opts.DisabledRules, ","))
	fmt.Fprintf(h, "src=%s\nfile=%s\n", src, opts.SourcePath)

	// Include every plugin file so editing a grammar or contract invalidates cache.
	var ids []string
	for id := range reg.Plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		p := reg.Plugins[id]
		fmt.Fprintf(h, "plugin=%s origin=%s\n", id, p.Source)
		var files []string
		files = append(files, "plugin.json", p.Manifest.Grammar, p.Manifest.Semantics)
		files = append(files, p.RuleFiles...)
		seen := map[string]bool{}
		for _, f := range files {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			data, err := fs.ReadFile(p.FS, pathJoin(p.Dir, f))
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "file=%s len=%d sha=%x\n", f, len(data), sha256.Sum256(data))
		}
	}
	for _, f := range opts.Rules {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "rules=%s len=%d sha=%x\n", f, len(data), sha256.Sum256(data))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (c *Cache) path(key string) string {
	if len(key) < 2 {
		return filepath.Join(c.Dir, key+".out")
	}
	return filepath.Join(c.Dir, key[:2], key+".out")
}

// Load returns a cached result, or ("", false, nil) on a miss.
func (c *Cache) Load(key string) (string, bool, error) {
	data, err := os.ReadFile(c.path(key))
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// Store writes a transformation result to the cache.
func (c *Cache) Store(key, output string) error {
	p := c.path(key)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(output), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func pathJoin(dir, file string) string {
	if dir == "" {
		return file
	}
	return dir + "/" + file
}

// Verify runs an external compiler/checker on the generated output.
// The command may contain a {file} placeholder; otherwise the temporary file
// path is appended as the last argument.
func Verify(cmdline, output, ext string) error {
	if strings.TrimSpace(cmdline) == "" {
		return nil
	}
	tmp, err := os.CreateTemp("", "astrules-verify-*"+ext)
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(output); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	defer os.Remove(name)

	args, err := splitCommand(cmdline)
	if err != nil {
		return err
	}
	replaced := false
	for i, a := range args {
		if a == "{file}" || a == "$FILE" || a == "%FILE%" {
			args[i] = name
			replaced = true
		}
	}
	if !replaced {
		args = append(args, name)
	}
	cmd := exec.Command(args[0], args[1:]...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("verify command failed (%w): %s", err, strings.TrimSpace(string(data)))
	}
	if len(data) > 0 {
		fmt.Fprint(os.Stderr, string(data))
	}
	return nil
}

// splitCommand splits a command line on whitespace, honouring single/double quotes.
func splitCommand(s string) ([]string, error) {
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
		return nil, fmt.Errorf("unterminated quote in --verify-cmd")
	}
	if inToken {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("empty --verify-cmd")
	}
	return args, nil
}
