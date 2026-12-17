package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Use the test executable as the CLI in a separate process, including exit codes.
func TestMain(m *testing.M) {
	if os.Getenv("SPECKO_TEST_CLI") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

type fixture struct {
	t                               *testing.T
	root, app, remote, binary, base string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	t.Setenv("SPECKO_HOME", filepath.Join(root, "storage"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, app: root, remote: filepath.Join(root, "shared.git"), binary: exe}
	f.git("init", "--bare", "-b", "main", f.remote)
	f.git("init", "-b", "main", "app")
	f.app = filepath.Join(root, "app")
	f.git("commit", "--allow-empty", "-m", "base")
	f.base = f.git("rev-parse", "HEAD")
	f.cli("init", "--remote", f.remote)
	f.write("original")
	f.cli("checkpoint", "-m", "first")
	return f
}

func (f *fixture) call(fail bool, command string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command(command, args...)
	cmd.Dir = f.app
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") && !strings.HasPrefix(e, "SPECKO_TEST_CLI=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "SPECKO_TEST_CLI=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Tester", "GIT_COMMITTER_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_EMAIL=test@example.org")
	out, err := cmd.CombinedOutput()
	if (err != nil) != fail {
		f.t.Fatalf("%s %v: %v\n%s", command, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) git(args ...string) string    { f.t.Helper(); return f.call(false, "git", args...) }
func (f *fixture) cli(args ...string) string    { f.t.Helper(); return f.call(false, f.binary, args...) }
func (f *fixture) reject(args ...string) string { f.t.Helper(); return f.call(true, f.binary, args...) }
func (f *fixture) write(text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.cli("path"), "spec.md"), []byte(text), 0644); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) assert(got, want string) {
	f.t.Helper()
	if got != want {
		f.t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCorrectionAndMissingCheckpoint(t *testing.T) {
	f := setup(t)
	f.reject("init")
	f.write("correction")
	f.cli("checkpoint", "-m", "edit wording")
	f.assert(f.cli("show", "HEAD", "spec.md"), "correction")
	f.assert(f.git("rev-parse", "HEAD"), f.base)
	f.assert(f.git("status", "--porcelain"), "")
	f.git("commit", "--allow-empty", "-m", "new code")
	if !strings.Contains(f.reject("show"), "No exact") {
		t.Fatal("expected missing checkpoint")
	}
}

func TestDirtySwitch(t *testing.T) {
	f := setup(t)
	f.git("switch", "-c", "feature/demo")
	f.reject("checkpoint", "-m", "wrong")
	f.cli("switch", "--from", "main")
	f.write("draft")
	f.git("switch", "main")
	f.reject("switch")
	f.git("switch", "feature/demo")
	f.cli("checkpoint", "-m", "draft")
	f.assert(f.cli("show", "HEAD", "spec.md"), "draft")
	f.git("switch", "main")
	f.cli("switch")
	f.assert(f.cli("show", "HEAD", "spec.md"), "original")
}

func TestTwoWriters(t *testing.T) {
	f := setup(t)
	f.cli("sync")
	first, second := f.app, filepath.Join(f.root, "second")
	f.git("clone", first, second)
	f.app = second
	f.cli("init", "--remote", f.remote)
	f.assert(f.cli("show"), "spec.md")
	update := func(text string) {
		f.write(text)
		f.cli("checkpoint", "-m", text)
	}
	f.app = first
	update("updated")
	f.cli("sync")
	f.app = second
	f.cli("sync")
	f.assert(f.cli("show", "HEAD", "spec.md"), "updated")
	update("second")
	f.app = first
	update("first")
	f.cli("sync")
	f.app = second
	f.reject("sync")
	f.assert(f.cli("show", "HEAD", "spec.md"), "second")
	f.assert(f.git("--git-dir", f.remote, "show", "main:spec.md"), "first")
}

func TestDeployRepeatAndRollback(t *testing.T) {
	f := setup(t)
	deploy := func(rev string) string {
		f.cli("deploy", rev, "--env", "production")
		return f.git("--git-dir", f.remote, "rev-parse", "specko-env/production")
	}
	f.reject("deploy", "HEAD", "--env", "production")
	f.cli("sync")
	first := deploy(f.base)
	f.assert(deploy(f.base), first)
	f.git("commit", "--allow-empty", "-m", "new code")
	f.reject("deploy", "HEAD", "--env", "production")
	f.write("new")
	f.cli("checkpoint", "-m", "new")
	if !strings.Contains(f.cli("diff", f.base), "+new") {
		t.Fatal("missing change")
	}
	f.cli("sync")
	second := deploy("HEAD")
	rollback := deploy(f.base)
	f.assert(f.git("-C", f.cli("path"), "rev-parse", rollback+"^"), second)
	f.assert(f.git("-C", f.cli("path"), "show", rollback+":spec.md"), "original")
}

func TestLocalWorktree(t *testing.T) {
	f := setup(t)
	first := f.app
	second := filepath.Join(f.root, "other")
	f.git("worktree", "add", "-b", "local", second)
	f.app = second
	f.cli("init")
	f.write("local")
	f.cli("checkpoint", "-m", "local")
	f.cli("deploy", "HEAD", "--env", "staging")
	f.assert(f.git("status", "--porcelain"), "")
	f.app = first
	f.assert(f.cli("show", "HEAD", "spec.md"), "original")
}

func TestFeatureIntegration(t *testing.T) {
	f := setup(t)
	f.cli("sync")
	f.git("switch", "-c", "expiry")
	f.cli("switch", "--from", "main")
	f.git("commit", "--allow-empty", "-m", "implement")
	f.write("24 hours")
	f.cli("checkpoint", "-m", "expiry")
	f.cli("sync")
	f.git("switch", "main")
	f.cli("switch")
	f.git("merge", "--no-ff", "-m", "integrate", "expiry")
	f.git("-C", f.cli("path"), "merge", "--no-ff", "-m", "review", "expiry")
	f.reject("show")
	f.cli("checkpoint", "-m", "integrated")
	f.assert(f.cli("show", "HEAD", "spec.md"), "24 hours")
	f.cli("sync")
}

func TestUnresolvedMerge(t *testing.T) {
	f := setup(t)
	f.git("-C", f.cli("path"), "switch", "-c", "other")
	f.write("other")
	f.git("-C", f.cli("path"), "commit", "-am", "other")
	f.git("-C", f.cli("path"), "switch", "main")
	f.write("local")
	f.cli("checkpoint", "-m", "local")
	f.call(true, "git", "-C", f.cli("path"), "merge", "other")
	f.reject("checkpoint", "-m", "unresolved")
	if f.git("-C", f.cli("path"), "ls-files", "-u") == "" {
		t.Fatal("lost conflict")
	}
}

func TestCrawl(t *testing.T) {
	for i := 0; i < 12; i++ {
		if frame(i) != frame(i+12) || frame(i) == frame(i+1) {
			t.Fatalf("bad animation at frame %d", i)
		}
		if strings.Count(render(frame(i), 0, 80), "\r\n") != 7 {
			t.Fatal("expected eight rows")
		}
	}
}
