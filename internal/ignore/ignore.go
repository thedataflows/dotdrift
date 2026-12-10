// Package ignore implements gitignore-compatible .ignore file matching.
package ignore

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// FileName is the per-directory ignore file dotdrift reads.
const FileName = ".ignore"

// IsIgnoreFile reports whether a directory entry name is an ignore file.
func IsIgnoreFile(name string) bool {
	return name == FileName
}

type rule struct {
	negate   bool
	dirOnly  bool
	anchored bool
	re       *regexp.Regexp
}

// Matcher evaluates cascading .ignore files from a root directory downward
// using gitignore semantics. Loaded .ignore files are cached per directory.
type Matcher struct {
	root  string
	cache map[string][]rule // slash-separated dir rel to root -> parsed rules
}

// New creates a Matcher rooted at root.
func New(root string) *Matcher {
	clean := ""
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			clean = filepath.Clean(abs)
		} else {
			clean = filepath.Clean(root)
		}
	}
	return &Matcher{root: clean, cache: make(map[string][]rule)}
}

// Match reports whether p (a path under the matcher root) is ignored.
// Following gitignore rules, a path under an ignored parent directory cannot
// be re-included by a child negation rule.
func (m *Matcher) Match(p string, isDir bool) bool {
	if m == nil || m.root == "" || p == "" {
		return false
	}
	abs := p
	if !filepath.IsAbs(abs) {
		if a, err := filepath.Abs(abs); err == nil {
			abs = a
		}
	}
	rel, err := filepath.Rel(m.root, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	relSlash := filepath.ToSlash(rel)
	parts := strings.Split(relSlash, "/")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], "/")
		if m.matchExact(parent, true) {
			return true
		}
	}
	return m.matchExact(relSlash, isDir)
}

func (m *Matcher) matchExact(relSlash string, isDir bool) bool {
	parts := strings.Split(relSlash, "/")
	ignored := false
	for depth := 0; depth < len(parts); depth++ {
		dirRel := strings.Join(parts[:depth], "/")
		rules := m.rulesForDir(dirRel)
		if len(rules) == 0 {
			continue
		}
		subRel := strings.Join(parts[depth:], "/")
		base := parts[len(parts)-1]
		for _, r := range rules {
			if r.dirOnly && !isDir {
				continue
			}
			target := base
			if r.anchored {
				target = subRel
			}
			if r.re.MatchString(target) {
				ignored = !r.negate
			}
		}
	}
	return ignored
}

func (m *Matcher) rulesForDir(dirRel string) []rule {
	if rules, ok := m.cache[dirRel]; ok {
		return rules
	}
	dir := m.root
	if dirRel != "" {
		dir = filepath.Join(m.root, filepath.FromSlash(dirRel))
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		m.cache[dirRel] = nil
		return nil
	}
	rules := parseIgnore(string(data))
	m.cache[dirRel] = rules
	return rules
}

// CollectExcludes walks dir under root and returns sorted slash-separated
// relative paths to exclude: every .ignore file and every path ignored by
// .ignore rules from root down into dir. Ignored directories emit both
// "<dir>" and "<dir>/**" so downstream directory copiers/linkers skip them.
func CollectExcludes(root, dir string) ([]string, error) {
	if root == "" {
		root = dir
	}
	m := New(root)
	var excludes []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if IsIgnoreFile(d.Name()) {
			excludes = append(excludes, relSlash)
			return nil
		}
		if m.Match(p, d.IsDir()) {
			excludes = append(excludes, relSlash)
			if d.IsDir() {
				excludes = append(excludes, relSlash+"/**")
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(excludes)
	return excludes, nil
}

// IsExcluded reports whether a slash-separated relative path matches any
// entry returned by CollectExcludes.
func IsExcluded(relSlash string, excludes []string) bool {
	for _, ex := range excludes {
		if strings.HasSuffix(ex, "/**") {
			prefix := strings.TrimSuffix(ex, "/**")
			if relSlash == prefix || strings.HasPrefix(relSlash, prefix+"/") {
				return true
			}
			continue
		}
		if relSlash == ex || strings.HasPrefix(relSlash, ex+"/") {
			return true
		}
	}
	return false
}

func parseIgnore(content string) []rule {
	var rules []rule
	for _, raw := range strings.Split(content, "\n") {
		if r, ok := parseLine(raw); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

func parseLine(raw string) (rule, bool) {
	line := strings.TrimSuffix(raw, "\r")
	if line == "" || strings.HasPrefix(line, "#") {
		return rule{}, false
	}
	line = trimTrailingUnescapedSpaces(line)
	if line == "" {
		return rule{}, false
	}
	var r rule
	if strings.HasPrefix(line, "!") {
		r.negate = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") && !strings.HasSuffix(line, "\\/") {
		r.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if line == "" {
		return rule{}, false
	}
	if strings.Contains(line, "/") {
		r.anchored = true
		line = strings.TrimPrefix(line, "/")
	}
	re, err := compileGlob(line)
	if err != nil {
		return rule{}, false
	}
	r.re = re
	return r, true
}

func trimTrailingUnescapedSpaces(s string) string {
	for len(s) > 0 && s[len(s)-1] == ' ' {
		bs := 0
		for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

func compileGlob(pat string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pat); {
		switch {
		case pat[i] == '\\' && i+1 < len(pat):
			b.WriteString(regexp.QuoteMeta(string(pat[i+1])))
			i += 2
		case pat[i:] == "**":
			b.WriteString(".*")
			i += 2
		case i == 0 && strings.HasPrefix(pat[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case strings.HasPrefix(pat[i:], "/**/"):
			b.WriteString("(?:/|/.*/)")
			i += 4
		case pat[i:] == "/**":
			b.WriteString("/.*")
			i += 3
		case strings.HasPrefix(pat[i:], "**"):
			b.WriteString(".*")
			i += 2
		case pat[i] == '*':
			b.WriteString("[^/]*")
			i++
		case pat[i] == '?':
			b.WriteString("[^/]")
			i++
		case pat[i] == '[':
			class, next, ok := parseCharClass(pat, i)
			if ok {
				b.WriteString(class)
				i = next
			} else {
				b.WriteString("\\[")
				i++
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(pat[i])))
			i++
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func parseCharClass(pat string, start int) (string, int, bool) {
	i := start + 1
	if i >= len(pat) {
		return "", start, false
	}
	neg := false
	if pat[i] == '!' || pat[i] == '^' {
		neg = true
		i++
	}
	if i >= len(pat) {
		return "", start, false
	}
	bodyStart := i
	if pat[i] == ']' {
		i++
	}
	for i < len(pat) && pat[i] != ']' {
		if pat[i] == '\\' && i+1 < len(pat) {
			i += 2
			continue
		}
		i++
	}
	if i >= len(pat) {
		return "", start, false
	}
	var b strings.Builder
	b.WriteByte('[')
	if neg {
		b.WriteByte('^')
		b.WriteByte('/')
	}
	b.WriteString(pat[bodyStart:i])
	b.WriteByte(']')
	return b.String(), i + 1, true
}
