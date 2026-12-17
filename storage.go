package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

func home() (string, error) {
	dir := os.Getenv("SPECKO_HOME")
	if dir == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(user, ".specko")
	}
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n") {
		return "", errors.New("SPECKO_HOME must be an absolute directory")
	}
	return filepath.Clean(dir), nil
}

func digest(key string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(key))) }

func lockFile(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	lock := flock.New(path)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("Specko workspace is busy")
	}
	return func() { _ = lock.Unlock() }, nil
}

// Use a random ID in the worktree-specific Git admin directory. Moving a clone
// preserves the ID. A new clone reusing its path cannot inherit the old drafts.
func workspaceRoot(app repo, create bool) (string, error) {
	dir, err := home()
	if err != nil {
		return "", err
	}
	admin, err := app.git("rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	marker := filepath.Join(admin, "specko-id")
	if rel, err := filepath.Rel(string(app), dir); err == nil && filepath.IsLocal(rel) {
		return "", errors.New("SPECKO_HOME must be outside the application")
	}
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		if rel, err := filepath.Rel(string(app), real); err == nil && filepath.IsLocal(rel) {
			return "", errors.New("storage resolves inside the application")
		}
		unlock, err := lockFile(filepath.Join(dir, "locks", digest(admin)))
		if err != nil {
			return "", err
		}
		defer unlock()
		if _, err := os.Lstat(marker); os.IsNotExist(err) {
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				return "", err
			}
			f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return "", err
			}
			_, err = f.WriteString(hex.EncodeToString(id[:]))
			if err = errors.Join(err, f.Close()); err != nil {
				return "", err
			}
		}
	}
	data, err := os.ReadFile(marker)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err := hex.DecodeString(string(data)); err != nil || len(data) != 32 {
		return "", errors.New("invalid specko-id in Git metadata")
	}
	parent := filepath.Join(dir, "workspaces", string(data))
	if create {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return "", err
		}
	}
	return filepath.Join(parent, "knowledge"), nil
}

// Move the whole directory on one filesystem. Preserve untracked files, the
// Git index, dirty worktrees and local refs. Never delete or overwrite a copy.
func migrate(app repo, p project, old, dest string) error {
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("destination already exists; refusing to overwrite")
	}
	if !isDir(old) {
		return errors.New("expected a local .specko directory")
	}
	tracked, err := app.git("ls-files", "--", ".specko")
	if err != nil {
		return err
	}
	if tracked != "" {
		return errors.New("refusing to move tracked .specko files")
	}
	check := func(r repo) error {
		if !isDir(string(r)) || !isDir(filepath.Join(string(r), ".git")) {
			return errors.New("expected a standalone Git checkout")
		}
		if err := r.idle(); err != nil {
			return err
		}
		if _, err := r.git("fsck", "--connectivity-only"); err != nil {
			return err
		}
		if ok, err := r.check("config", "--local", "--get", "core.worktree"); err != nil || ok {
			return errors.New("custom core.worktree requires manual migration")
		}
		remotes, err := r.git("remote")
		if err != nil {
			return err
		}
		for _, remote := range strings.Fields(remotes) {
			url, err := r.git("remote", "get-url", remote)
			if err != nil {
				return err
			}
			if !filepath.IsAbs(url) && !strings.Contains(url, ":") {
				return errors.New("convert relative Git remotes to absolute paths before migrating")
			}
		}
		return nil
	}
	if p.Version == 0 {
		if err := check(repo(old)); err != nil {
			return err
		}
	} else {
		allowed := map[string]bool{}
		for _, m := range p.Knowledge {
			allowed[m.ID] = true
			w := workspace{app: app, docs: repo(filepath.Join(old, m.ID)), project: p.Project, component: p.Repository.ID, mount: m}
			if _, err := os.Lstat(string(w.docs)); m.Optional && os.IsNotExist(err) {
				continue
			}
			if err := w.verify(); err != nil {
				return err
			}
			if err := check(w.docs); err != nil {
				return err
			}
		}
		entries, err := os.ReadDir(old)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !allowed[e.Name()] {
				return fmt.Errorf("unrecognized entry in old workspace: %s", e.Name())
			}
		}
	}
	if err := os.Rename(old, dest); err != nil {
		return fmt.Errorf("cannot move workspace, original retained: %w", err)
	}
	fmt.Println("Moved knowledge to", dest)
	return nil
}

// Share only fetched Git objects. Private commits, refs, index and working
// files remain in the individual checkout. Retain every fetched tip so a
// remote force push or branch deletion cannot orphan a workspace's objects.
func (r repo) fetch() error {
	remote, err := r.git("remote", "get-url", "origin")
	if err != nil {
		return err
	}
	dir, err := home()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(remote) && !strings.Contains(remote, ":") {
		remote = filepath.Join(string(r), remote)
	}
	scope, err := r.scope()
	if err != nil {
		return err
	}
	key := digest(scope + "\x00" + remote)
	pool := repo(filepath.Join(dir, "repositories", key+".git"))
	unlock, err := lockFile(filepath.Join(dir, "locks", key))
	if err != nil {
		return err
	}
	defer unlock()
	if !isDir(string(pool)) {
		if _, err := r.git("init", "--bare", string(pool)); err != nil {
			return err
		}
	}
	if _, err := pool.git("-c", "gc.auto=0", "fetch", "--atomic", "--no-tags", "--prune", "--", remote, "+refs/heads/*:refs/heads/*"); err != nil {
		return err
	}
	ids, err := pool.git("for-each-ref", "--format=%(objectname)", "refs/heads/")
	if err != nil {
		return err
	}
	var refs strings.Builder
	seen := map[string]bool{}
	for _, id := range strings.Fields(ids) {
		if !seen[id] {
			fmt.Fprintf(&refs, "update refs/specko/keep/%s %s\n", id, id)
			seen[id] = true
		}
	}
	update := pool.command("update-ref", "--stdin")
	update.Stdin = strings.NewReader(refs.String())
	if err := update.Run(); err != nil {
		return err
	}
	alt := filepath.Join(string(r), ".git", "objects", "info", "alternates")
	objects := filepath.ToSlash(filepath.Join(string(pool), "objects")) + "\n"
	data, err := os.ReadFile(alt)
	if os.IsNotExist(err) {
		if err = os.MkdirAll(filepath.Dir(alt), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(alt, []byte(objects), 0600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if string(data) != objects {
		return errors.New("object store changed; refusing to mix remotes")
	}
	_, err = r.git("fetch", "--atomic", "--no-tags", "--prune", string(pool), "+refs/heads/*:refs/remotes/origin/*")
	return err
}

// Components share a pool only within a project, source and visibility scope.
func (r repo) scope() (string, error) {
	ok, err := r.check("config", "--local", "--get", "specko.identity")
	if !ok {
		return "standalone", err
	}
	value, err := r.git("config", "--local", "--get", "specko.identity")
	if err != nil {
		return "", err
	}
	fields := strings.Split(value, "/")
	if len(fields) != 4 {
		return "", errors.New("invalid knowledge identity")
	}
	return fields[0] + "/" + fields[2] + "/" + fields[3], nil
}
