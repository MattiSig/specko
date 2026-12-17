package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type source struct {
	branch string
	repo   repo
	tree   string // empty for the working tree
	help   string
	model  string
}
type section struct {
	Path    string    `json:"path"`
	Heading string    `json:"heading"`
	Line    int       `json:"line"`
	Text    string    `json:"text"`
	Links   []string  `json:"links,omitempty"`
	Vector  []float64 `json:"vector,omitempty"`
}
type document struct {
	Digest   string
	Sections []section
}
type catalog struct {
	Files    map[string]document
	Revision string
	Model    string
}

func (w workspace) openSource(rev, env, help string) (source, error) {
	app, docs := w.app, w.docs
	if w.ID != "" {
		if err := w.verify(); err != nil {
			return source{}, err
		}
		if help != "" && w.Visibility != "public" {
			return source{}, errors.New("help mode requires a public source")
		}
		if env != "" {
			var err error
			env, err = w.environment(env)
			if err != nil {
				return source{}, err
			}
		}
	}
	s := source{repo: app, help: help, model: os.Getenv("SPECKO_EMBED_MODEL")}
	if rev != "" && env != "" {
		return s, errors.New("choose --rev or --env")
	}
	if help != "" && ((rev == "" && env == "") || !filepath.IsLocal(help) || path.Clean(help) != help || help == "." || strings.Contains(help, "\\") || strings.HasPrefix(help, ".")) {
		return s, errors.New("help mode requires --rev or --env and a relative article directory such as help")
	}
	if isDir(string(docs)) && isDir(filepath.Join(string(docs), ".git")) {
		s.repo = docs
		if env != "" {
			id, err := docs.deployedSnapshot(env)
			s.tree = id
			return s, err
		}
		if rev != "" {
			id, err := w.snapshot(rev)
			s.tree = id
			return s, err
		}
		var err error
		s.branch, err = w.matching()
		if err != nil {
			return s, err
		}
	} else if env != "" {
		return s, errors.New("--env requires a companion repository")
	} else if rev != "" {
		id, err := app.resolve(rev)
		s.tree = id
		return s, err
	} else {
		branch, err := app.git("symbolic-ref", "--short", "-q", "HEAD")
		if err == nil {
			s.branch = branch
		}
	}
	return s, nil
}

func eligible(name, help string) bool {
	if !filepath.IsLocal(name) || !strings.EqualFold(path.Ext(name), ".md") || (help != "" && !strings.HasPrefix(name, help+"/")) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || part == "node_modules" || part == "vendor" {
			return false
		}
	}
	return true
}

// Help mode is deliberately fail-closed. Only unconditional, explicitly
// approved articles with a small flat header are eligible.
func article(data []byte) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if lines[0] != "---" {
		return "", false
	}
	seen := map[string]string{}
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			return strings.Repeat("\n", i+1) + strings.Join(lines[i+1:], "\n"), seen["type"] == "article" && seen["visibility"] == "public" && seen["status"] == "approved"
		}
		k, v, ok := strings.Cut(lines[i], ": ")
		if !ok || v == "" || seen[k] != "" {
			return "", false
		}
		switch k {
		case "type", "status", "visibility", "id", "title":
			seen[k] = v
		default:
			return "", false
		}
	}
	return "", false
}

func (s source) paths() ([]string, error) {
	if s.tree == "" {
		list, err := s.repo.git("ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ":(icase)*.md")
		return strings.Split(list, "\x00"), err
	}
	list, err := s.repo.git("ls-tree", "-rz", s.tree)
	var names []string
	for _, entry := range strings.Split(list, "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		if ok && strings.HasPrefix(meta, "100") {
			names = append(names, name)
		}
	}
	return names, err
}

const maxFile = 4 << 20

func (s source) build() (catalog, string, error) {
	idx := catalog{Files: map[string]document{}, Revision: s.tree, Model: s.model}
	if s.tree == "" {
		idx.Revision = "working tree"
		if s.branch != "" {
			idx.Revision += " (" + s.branch + ")"
		}
	}
	fail := func(err error) (catalog, string, error) { return catalog{}, "", err }
	dir, err := os.UserCacheDir()
	if err != nil {
		return fail(err)
	}
	dir = filepath.Join(dir, "specko")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return fail(err)
	}
	key := fmt.Sprintf("%x.json", sha256.Sum256([]byte("v2\x00"+string(s.repo)+"\x00"+s.branch+"\x00"+s.tree+"\x00"+s.help+"\x00"+s.model)))
	cache := filepath.Join(dir, key)
	var old catalog
	if data, err := os.ReadFile(cache); err == nil {
		if json.Unmarshal(data, &old) != nil {
			old = catalog{}
		}
	}
	names, err := s.paths()
	if err != nil {
		return fail(err)
	}
	root, err := os.OpenRoot(string(s.repo))
	if err != nil {
		return fail(err)
	}
	defer root.Close()
	changed := old.Files == nil
	for _, name := range names {
		if !eligible(name, s.help) {
			continue
		}
		var data []byte
		if s.tree != "" {
			obj := s.tree + ":" + name
			size, err := s.repo.git("cat-file", "-s", obj)
			if err != nil {
				return fail(err)
			}
			var n int
			if _, err = fmt.Sscan(size, &n); err != nil || n > maxFile {
				return fail(fmt.Errorf("oversized Markdown: %s", name))
			}
			data, err = s.repo.command("cat-file", "blob", obj).Output()
			if err != nil {
				return fail(err)
			}
		} else {
			stat, err := root.Lstat(name)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return fail(err)
			}
			if !stat.Mode().IsRegular() {
				continue
			}
			f, err := root.Open(name)
			if err != nil {
				return fail(err)
			}
			data, err = io.ReadAll(io.LimitReader(f, maxFile+1))
			f.Close()
			if err != nil {
				return fail(err)
			}
		}
		if len(data) > maxFile || !utf8.Valid(data) {
			return fail(fmt.Errorf("expected UTF-8 Markdown up to 4 MiB: %s", name))
		}
		if s.help != "" {
			body, ok := article(data)
			if !ok {
				continue
			}
			data = []byte(body)
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(data))
		prev := old.Files[name]
		if prev.Digest == hash {
			idx.Files[name] = prev
			continue
		}
		changed = true
		parts := splitMarkdown(name, data)
		if s.model != "" {
			reused := map[string][]float64{}
			for _, part := range prev.Sections {
				reused[part.Text] = part.Vector
			}
			for i, part := range parts {
				vec := reused[part.Text]
				if len(vec) == 0 {
					vec, err = embed(s.model, part.Text)
					if err != nil {
						return fail(err)
					}
				}
				parts[i].Vector = vec
			}
		}
		idx.Files[name] = document{hash, parts}
	}
	if s.tree == "" && s.branch != "" {
		current, err := s.repo.git("symbolic-ref", "--short", "-q", "HEAD")
		if s.branch != "HEAD" && (err != nil || current != s.branch) {
			return fail(errors.New("branch changed while indexing: retry"))
		}
	}
	if changed || len(idx.Files) != len(old.Files) {
		f, err := os.CreateTemp(dir, "index-*")
		if err != nil {
			return fail(err)
		}
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(idx)
		if err = errors.Join(err, f.Close()); err != nil {
			return fail(err)
		}
		if err = os.Rename(f.Name(), cache); err != nil {
			return fail(err)
		}
	}
	return idx, cache, nil
}

var requirement = regexp.MustCompile(`\b[A-Z][A-Z0-9]*-[0-9]+\b`)

func splitMarkdown(name string, data []byte) []section {
	tree := goldmark.DefaultParser().Parse(text.NewReader(data))
	var result []section
	var heading string
	var links []string
	start, line := 0, 1
	flush := func(end int) {
		raw := string(data[start:end])
		offset := strings.Count(raw[:len(raw)-len(strings.TrimLeft(raw, " \t\n\r"))], "\n")
		if body := strings.TrimSpace(raw); body != "" {
			result = append(result, section{Path: name, Heading: heading, Line: line + offset, Text: body, Links: links})
		}
		line += bytes.Count(data[start:end], []byte("\n"))
		start = end
		links = nil
	}
	ast.Walk(tree, func(node ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Heading:
			if n.Parent() == tree && n.Lines().Len() > 0 {
				off := n.Lines().At(0).Start
				flush(bytes.LastIndexByte(data[:off], '\n') + 1)
				heading = string(n.Lines().Value(data))
			}
		case *ast.Link:
			dest, _, _ := strings.Cut(string(n.Destination), "#")
			if dest != "" && !strings.Contains(dest, ":") {
				links = append(links, path.Join(path.Dir(name), dest))
			}
		}
		return ast.WalkContinue, nil
	})
	flush(len(data))
	return result
}
