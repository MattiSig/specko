package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func contents(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func alternate(t *testing.T, workspace string) string {
	return strings.TrimSpace(contents(t, filepath.Join(workspace, ".git", "objects", "info", "alternates")))
}

func TestExternalLifecycle(t *testing.T) {
	f := setup(t)
	first := f.cli("path")
	if !strings.HasPrefix(first, os.Getenv("SPECKO_HOME")+string(os.PathSeparator)) {
		t.Fatal(first)
	}
	if _, err := os.Stat(filepath.Join(f.app, ".specko")); !os.IsNotExist(err) {
		t.Fatal("nested repo")
	}
	if strings.Contains(contents(t, filepath.Join(f.app, ".git", "info", "exclude")), ".specko") {
		t.Fatal("edited exclude list")
	}
	f.cli("sync")
	f.write("private draft")
	old := f.app
	second := filepath.Join(f.root, "other")
	f.git("clone", old, second)
	f.app = second
	f.cli("init", "--remote", f.remote)
	other := f.cli("path")
	if first == other {
		t.Fatal("shared writable dir")
	}
	f.assert(alternate(t, first), alternate(t, other))
	f.assert(contents(t, filepath.Join(other, "spec.md")), "original")
	f.write("unpublished")
	f.cli("checkpoint", "-m", "local")
	f.cli("pull")
	f.assert(f.git("--git-dir", f.remote, "show", "main:spec.md"), "original")
	f.app = old
	f.reject("pull")
	f.assert(contents(t, filepath.Join(first, "spec.md")), "private draft")
	f.app = second
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	f.assert(contents(t, filepath.Join(first, "spec.md")), "private draft")
	f.git("clone", second, old)
	f.app = old
	f.cli("init", "--remote", f.remote)
	if f.cli("path") == first {
		t.Fatal("reused old draft")
	}
}

func TestMigrateDirtyCheckout(t *testing.T) {
	f := setup(t)
	dst := f.cli("path")
	f.write("staged")
	f.git("-C", dst, "add", "spec.md")
	f.write("modified")
	put(t, filepath.Join(dst, "draft.md"), "untracked")
	old := filepath.Join(f.app, ".specko")
	if err := os.Rename(dst, old); err != nil {
		t.Fatal(err)
	}
	f.reject("init")
	f.cli("migrate")
	f.assert(f.cli("path"), dst)
	f.assert(f.git("-C", dst, "show", ":spec.md"), "staged")
	f.assert(contents(t, filepath.Join(dst, "spec.md")), "modified")
	f.assert(contents(t, filepath.Join(dst, "draft.md")), "untracked")
	f.assert(f.cli("show", "HEAD", "spec.md"), "original")
	f.reject("migrate")
}

func TestMigrateProject(t *testing.T) {
	f := projectFixture(t)
	f.cli("init", "--source", "private")
	first := f.cli("path")
	second := f.cli("path", "--source", "private")
	put(t, filepath.Join(second, "private.md"), "staff")
	old := filepath.Join(f.app, ".specko")
	if err := os.Rename(filepath.Dir(first), old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(first), 0700); err != nil {
		t.Fatal(err)
	}
	f.reject("migrate")
	if err := os.Remove(filepath.Dir(first)); err != nil {
		t.Fatal(err)
	}
	f.cli("migrate")
	f.assert(contents(t, filepath.Join(second, "private.md")), "staff")
	f.assert(f.cli("path"), first)
}

func TestCompanySeparation(t *testing.T) {
	f := projectFixture(t)
	first := f.cli("path")
	put(t, filepath.Join(first, "same.md"), "companyone")
	f.cli("checkpoint", "-m", "one")
	f.cli("sync")
	f.cli("index")
	old := f.app
	f.git("init", "--bare", "-b", "main", filepath.Join(f.root, "second.git"))
	f.git("clone", old, filepath.Join(f.root, "other"))
	f.app = filepath.Join(f.root, "other")
	cfg := strings.Replace(contents(t, filepath.Join(old, "specko.yml")), "project: demo", "project: second", 1)
	cfg = strings.Replace(cfg, "shared.git", "second.git", 1)
	put(t, filepath.Join(f.app, "specko.yml"), cfg)
	f.cli("init")
	second := f.cli("path")
	put(t, filepath.Join(second, "same.md"), "companytwo")
	if alternate(t, first) == alternate(t, second) {
		t.Fatal("shared pool")
	}
	f.assert(f.cli("search", "companyone"), "No matching sections.")
	f.app = old
	f.assert(f.cli("search", "companytwo"), "No matching sections.")
}

func TestSimultaneousAgents(t *testing.T) {
	f := setup(t)
	f.cli("sync")
	exe := f.binary
	agents := []string{filepath.Join(f.root, "one"), filepath.Join(f.root, "two")}
	for _, a := range agents {
		f.git("clone", f.app, a)
	}
	errs := make(chan error, len(agents))
	for _, a := range agents {
		go func() {
			cmd := exec.Command(exe, "init", "--remote", f.remote)
			cmd.Dir = a
			cmd.Env = append(os.Environ(), "SPECKO_TEST_CLI=1")
			errs <- cmd.Run()
		}()
	}
	for range agents {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range agents {
		f.app = a
		f.assert(f.cli("show", "HEAD", "spec.md"), "original")
		f.write(filepath.Base(a))
	}
	for _, a := range agents {
		f.app = a
		f.assert(contents(t, filepath.Join(f.cli("path"), "spec.md")), filepath.Base(a))
	}
}
