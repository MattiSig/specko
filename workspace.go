package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func initWorkspace(app, docs repo, remote string) error {
	if strings.HasPrefix(remote, "-") {
		return errors.New("invalid remote")
	}
	name, err := app.branch()
	if err != nil {
		return err
	}
	tracked, err := app.git("ls-files", "--", ".specko")
	if err != nil {
		return err
	}
	if _, err := os.Lstat(string(docs)); !os.IsNotExist(err) || tracked != "" {
		return errors.New("refusing to overwrite an existing or tracked .specko path")
	}
	if err := app.exclude(); err != nil {
		return err
	}
	if _, err := app.git("init", "-b", name, ".specko"); err != nil {
		return err
	}
	if remote != "" {
		if _, err := docs.git("remote", "add", "origin", remote); err != nil {
			return err
		}
		if err := docs.sync(name, false); err != nil {
			return err
		}
	}
	fmt.Printf("Knowledge workspace: %s (%s)\n", docs, name)
	return nil
}

func (app repo) exclude() error {
	ignored, err := app.check("check-ignore", "-q", ".specko/")
	if err != nil || ignored {
		return err
	}
	path, err := app.git("rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString("\n/.specko/\n")
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	ignored, err = app.check("check-ignore", "-q", ".specko/")
	if err != nil {
		return err
	}
	if !ignored {
		return errors.New("exclude /.specko/ in the application first")
	}
	return nil
}

func (r repo) idle() error {
	for _, file := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		_, err := os.Lstat(filepath.Join(string(r), ".git", file))
		if err == nil {
			return errors.New("finish the Git operation in .specko first")
		}
		if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (r repo) clean() error {
	if err := r.idle(); err != nil {
		return err
	}
	status, err := r.git("status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("checkpoint or resolve uncommitted knowledge edits first")
	}
	return nil
}

func (w workspace) follow(base string) error {
	docs := w.docs
	if err := docs.clean(); err != nil {
		return err
	}
	name, err := w.target()
	if err != nil {
		return err
	}
	local, err := docs.lookup("refs/heads/" + name)
	if err != nil {
		return err
	}
	if local != "" {
		return docs.print("switch", "--", name)
	}
	start, err := docs.lookup("refs/remotes/origin/" + name)
	if err != nil {
		return err
	}
	if start == "" {
		if base == "" {
			return errors.New("new knowledge branch: specify --from BRANCH")
		}
		start, err = docs.resolve(base)
		if err != nil {
			return err
		}
	}
	return docs.print("switch", "-c", name, start)
}

func (r repo) sync(name string, publish bool) error {
	if err := r.clean(); err != nil {
		return err
	}
	if _, err := r.git("fetch", "--prune", "origin"); err != nil {
		return err
	}
	ref := "refs/heads/" + name
	local, err := r.lookup(ref)
	if err != nil {
		return err
	}
	upstream, err := r.lookup("refs/remotes/origin/" + name)
	if err != nil {
		return err
	}
	if upstream != "" {
		if local == "" {
			_, err = r.git("switch", "-c", name, upstream)
		} else {
			_, err = r.git("merge", "--ff-only", upstream)
		}
		if err != nil {
			return err
		}
	}
	if !publish {
		return nil
	}
	tip, err := r.resolve(ref)
	if err != nil {
		return errors.New("create a checkpoint before syncing an empty branch")
	}
	if _, err := r.git("push", "origin", ref+":"+ref); err != nil {
		return err
	}
	fmt.Printf("Synced %s at %s\n", name, tip)
	return nil
}

func (w workspace) checkpoint(message string) error {
	app, docs := w.app, w.docs
	if _, err := w.matching(); err != nil {
		return err
	}
	if err := docs.idle(); err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" || strings.Contains("\n"+message, "\nSpecko-Code:") {
		return errors.New("provide a nonempty message without a Specko-Code trailer")
	}
	code, err := app.resolve("HEAD")
	if err != nil {
		return err
	}
	if _, err := docs.git("add", "-A"); err != nil {
		return err
	}
	return docs.print("commit", "--allow-empty", "-m", message, "-m", w.trailer(code))
}

// Search only reviewed first-parent history. Never guess an ancestor binding.
func (w workspace) snapshot(rev string) (string, error) {
	app, docs := w.app, w.docs
	code, err := app.resolve(rev)
	if err != nil {
		return "", err
	}
	id, err := docs.git("log", "--first-parent", "-1", "--format=%H", "--grep=^"+w.trailer(code)+"$", "HEAD")
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("No exact checkpoint for %s on this knowledge branch", code)
	}
	return id, nil
}
