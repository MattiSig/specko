package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

type project struct {
	Version    int
	Project    string
	Repository struct{ ID string }
	Knowledge  []mount
}
type mount struct {
	ID, Remote, Visibility      string
	Default, Optional, Readonly bool
}
type workspace struct {
	app, docs          repo
	project, component string
	mount
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func config(app repo) (project, error) {
	var p project
	path := filepath.Join(string(app), "specko.yml")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if !info.Mode().IsRegular() || info.Size() > 65536 {
		return p, errors.New("expected a regular specko.yml up to 64 KiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return p, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return p, errors.New("expected one YAML document")
	}
	if p.Version != 1 || !validID.MatchString(p.Project) || !validID.MatchString(p.Repository.ID) || len(p.Knowledge) == 0 {
		return p, errors.New("expected version 1, project, repository.id and knowledge sources")
	}
	if len(p.Knowledge) == 1 {
		p.Knowledge[0].Default = true
	}
	defaults := 0
	seen := map[string]bool{}
	for i, m := range p.Knowledge {
		if !validID.MatchString(m.ID) || seen[m.ID] || !filepath.IsLocal(m.ID) {
			return p, fmt.Errorf("invalid or duplicate source %q", m.ID)
		}
		seen[m.ID] = true
		if m.Visibility == "" {
			p.Knowledge[i].Visibility = "private"
		} else if m.Visibility != "private" && m.Visibility != "public" {
			return p, errors.New("visibility must be private or public")
		}
		if m.Default {
			if m.Optional || m.Readonly {
				return p, errors.New("default source cannot be optional or read-only")
			}
			defaults++
		}
		r := m.Remote
		if r != "" && !(strings.HasPrefix(r, "https://") || strings.HasPrefix(r, "ssh://") || strings.HasPrefix(r, "git@") || filepath.IsAbs(r)) {
			return p, errors.New("remote must use HTTPS, SSH or an absolute path")
		}
		if strings.ContainsAny(r, "\r\n\x00") || strings.Contains(r, "::") {
			return p, errors.New("invalid remote")
		}
	}
	if defaults != 1 {
		return p, errors.New("choose one default knowledge source")
	}
	return p, nil
}

func (w workspace) key() string {
	if w.ID == "" {
		return ""
	}
	return w.project + "/" + w.component
}

func (w workspace) environment(env string) (string, error) {
	if w.ID == "" {
		return env, nil
	}
	if !validID.MatchString(env) {
		return "", errors.New("invalid environment ID")
	}
	return w.key() + "/" + env, nil
}

func (w workspace) verify() error {
	if !isDir(filepath.Dir(string(w.docs))) || !isDir(string(w.docs)) || !isDir(filepath.Join(string(w.docs), ".git")) {
		return fmt.Errorf("run specko init --source %s", w.ID)
	}
	identity, err := w.docs.git("config", "--local", "--get", "specko.identity")
	if err != nil || identity != w.key()+"/"+w.ID+"/"+w.Visibility {
		return fmt.Errorf("source identity mismatch for %s", w.ID)
	}
	if w.Remote == "" {
		remotes, err := w.docs.git("remote")
		if err != nil || remotes != "" {
			return errors.New("unexpected remote on local-only source")
		}
	}
	if w.Remote != "" {
		for _, args := range [][]string{{"remote", "get-url", "--all", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
			url, err := w.docs.git(args...)
			if err != nil || url != w.Remote {
				return fmt.Errorf("origin mismatch for %s: review specko.yml and local remote", w.ID)
			}
		}
	}
	return nil
}

func (w workspace) fetchBase(name string) error {
	if err := w.docs.sync(name, false); err != nil {
		return err
	}
	if tip, err := w.docs.lookup("refs/heads/" + name); err != nil || tip != "" {
		return err
	}
	base, err := w.docs.lookup("refs/remotes/origin/main")
	if err != nil || base == "" {
		return err
	}
	return w.docs.print("switch", "-c", name, base)
}

func (w workspace) initialize() error {
	if _, err := os.Lstat(string(w.docs)); !os.IsNotExist(err) {
		if err := w.verify(); err != nil {
			return err
		}
		if w.Remote != "" {
			name, err := w.docs.branch()
			if err != nil {
				return err
			}
			if tip, err := w.docs.lookup("refs/heads/" + name); err != nil {
				return err
			} else if tip == "" {
				return w.fetchBase(name)
			}
		}
		return nil
	}
	branch, err := w.app.branch()
	if err != nil {
		return err
	}
	if _, err = w.app.git("init", "-b", branch, string(w.docs)); err != nil {
		return err
	}
	if _, err = w.docs.git("config", "--local", "specko.identity", w.key()+"/"+w.ID+"/"+w.Visibility); err != nil {
		return err
	}
	if w.Remote != "" {
		if _, err = w.docs.git("remote", "add", "origin", w.Remote); err != nil {
			return err
		}
		if err = w.verify(); err != nil {
			return err
		}
		if err = w.fetchBase(branch); err != nil {
			return err
		}
	}
	fmt.Printf("Initialized %s at %s\n", w.ID, w.docs)
	return nil
}

// Reads aggregate sources. Writes and deployments always target one source.
func projectRun(app repo, p project, cmd string, args []string) error {
	old := filepath.Join(string(app), ".specko")
	if cmd != "migrate" {
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			return errors.New("existing .specko detected; run specko migrate before continuing")
		}
	}
	root, err := workspaceRoot(app, cmd == "init" || cmd == "migrate")
	if err != nil {
		return err
	}
	if root == "" && !(p.Version == 0 && retrieval(cmd)) {
		return errors.New("run specko init first")
	}
	if root != "" && cmd != "mcp" {
		unlock, err := lockFile(filepath.Join(filepath.Dir(root), "workspace.lock"))
		if err != nil {
			return err
		}
		defer unlock()
	}
	if cmd == "migrate" {
		if len(args) != 0 {
			return errors.New("usage: specko migrate")
		}
		return migrate(app, p, old, root)
	}
	selected := ""
	for i, arg := range args {
		if arg == "--source" {
			if i+1 >= len(args) || !validID.MatchString(args[i+1]) {
				return errors.New("expected --source ID")
			}
			selected = args[i+1]
			args = append(args[:i], args[i+2:]...)
			break
		}
	}
	if p.Version == 0 {
		if selected != "" {
			return errors.New("--source requires specko.yml")
		}
		w := workspace{app: app, docs: repo(root)}
		if retrieval(cmd) {
			return knowledge([]workspace{w}, cmd, args)
		}
		return w.execute(cmd, args)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) && !isDir(root) {
		return errors.New("unsafe .specko path")
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); !os.IsNotExist(err) {
		return errors.New("single-source checkout detected; preserve it and follow docs/projects.md before changing layouts")
	}
	if cmd == "init" {
		if len(args) != 0 {
			return errors.New("configured init uses specko.yml; choose --source ID to initialize one")
		}
	}
	var work []workspace
	for _, m := range p.Knowledge {
		w := workspace{app: app, docs: repo(filepath.Join(root, m.ID)), project: p.Project, component: p.Repository.ID, mount: m}
		if selected != "" {
			if selected != m.ID {
				continue
			}
		} else {
			if m.Optional {
				if cmd == "init" {
					continue
				}
				if _, err := os.Lstat(string(w.docs)); os.IsNotExist(err) {
					continue
				}
			}
			if !m.Default && cmd != "init" && cmd != "status" && cmd != "switch" && !retrieval(cmd) {
				continue
			}
		}
		if cmd != "init" {
			if err := w.verify(); err != nil {
				return err
			}
		}
		work = append(work, w)
	}
	if len(work) == 0 {
		return fmt.Errorf("unknown source %q", selected)
	}
	if retrieval(cmd) {
		return knowledge(work, cmd, args)
	}
	if cmd == "switch" {
		for _, w := range work {
			if err := w.docs.clean(); err != nil {
				return err
			}
		}
	}
	for _, w := range work {
		if cmd == "init" {
			if err := w.initialize(); err != nil {
				return fmt.Errorf("%s: %w", w.ID, err)
			}
			continue
		}
		if w.Readonly && (cmd == "checkpoint" || cmd == "deploy" || cmd == "publish" || cmd == "change") {
			return errors.New("source is read-only")
		}
		if cmd == "status" {
			fmt.Printf("[%s/%s]\n", w.key(), w.ID)
		}
		if err := w.execute(cmd, args); err != nil {
			return fmt.Errorf("%s: %w", w.ID, err)
		}
	}
	return nil
}

func retrieval(cmd string) bool {
	switch cmd {
	case "index", "search", "context", "read", "related", "mcp":
		return true
	}
	return false
}

func (w workspace) trailer(sha string) string {
	if w.ID == "" {
		return "Specko-Code: " + sha
	}
	return "Specko-Code: " + w.key() + "@" + sha
}

// Source membership is fixed by the operator at startup. Never widen a running
// MCP server when another source appears on disk.
func federate(work []workspace, rev, env, help string) (catalog, string, error) {
	merged := catalog{Files: map[string]document{}}
	var revisions, caches []string
	for _, w := range work {
		s, err := w.openSource(rev, env, help)
		if err != nil {
			return catalog{}, "", err
		}
		idx, cache, err := s.build()
		if err != nil {
			return catalog{}, "", err
		}
		if w.ID == "" {
			return idx, cache, nil
		}
		prefix := w.ID + "/"
		for name, doc := range idx.Files {
			for i := range doc.Sections {
				part := &doc.Sections[i]
				part.Path = prefix + part.Path
				for j, dest := range part.Links {
					part.Links[j] = prefix + dest
				}
			}
			merged.Files[prefix+name] = doc
		}
		merged.Model = idx.Model
		revisions = append(revisions, w.ID+"="+idx.Revision)
		caches = append(caches, cache)
	}
	merged.Revision = strings.Join(revisions, ", ")
	return merged, strings.Join(caches, "\n"), nil
}
