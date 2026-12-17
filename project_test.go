package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func projectFixture(t *testing.T) *fixture {
	f := knowledgeTest(t)
	f.app = f.root
	f.git("init", "--bare", "-b", "main", "private.git")
	f.git("init", "-b", "main", "api")
	f.app = filepath.Join(f.root, "api")
	f.git("commit", "--allow-empty", "-m", "base")
	f.base = f.git("rev-parse", "HEAD")
	configure(f, "api")
	f.cli("init")
	return f
}
func configure(f *fixture, id string) {
	put(f.t, filepath.Join(f.app, "specko.yml"), fmt.Sprintf(`version: 1
project: demo
repository:
  id: %s
knowledge:
  - id: lore
    visibility: public
    default: true
    remote: %q
  - id: private
    optional: true
    remote: %q
`, id, f.remote, filepath.Join(f.root, "private.git")))
}
func TestProjectSources(t *testing.T) {
	f := projectFixture(t)
	f.cli("init")
	f.reject("index", "--source", "private")
	f.cli("init", "--source", "private")
	for _, name := range []string{"private", "lore"} {
		put(t, filepath.Join(f.cli("path", "--source", name), "guide.md"), "shared "+name)
	}
	f.cli("checkpoint", "-m", "public")
	f.cli("sync")
	f.reject("show", "--source", "private")
	f.cli("checkpoint", "-m", "staff", "--source", "private")
	f.cli("sync", "--source", "private")
	f.assert(f.git("--git-dir", f.remote, "show", "main:guide.md"), "shared lore")
	got := f.cli("search", "shared", "--rev", "HEAD")
	for _, name := range []string{"lore/guide.md", "private/guide.md"} {
		if !strings.Contains(got, name) {
			t.Fatal(got)
		}
	}
	if strings.Contains(f.cli("search", "shared", "--source", "lore"), "private") {
		t.Fatal("cross-source disclosure")
	}
	f.reject("read", "private/guide.md", "--source", "lore")
	f.reject("index", "--help-dir", "help", "--rev", "HEAD", "--source", "private")
	f.reject("index", "--source", "../private")
	f.git("-C", f.cli("path", "--source", "private"), "remote", "set-url", "--push", "origin", f.remote)
	f.reject("sync", "--source", "private")
}

func TestComponentPinsAndSharedChange(t *testing.T) {
	f := projectFixture(t)
	first := f.app
	second := filepath.Join(f.root, "web")
	f.git("clone", first, second)
	note := func(body string) {
		put(t, filepath.Join(f.cli("path"), "spec.md"), body)
		f.cli("checkpoint", "-m", body)
		f.cli("sync")
	}
	note("api base")
	f.cli("deploy", "HEAD", "--env", "production")
	f.app = second
	configure(f, "web")
	f.cli("init")
	f.reject("show", "HEAD")
	note("web base")
	f.cli("deploy", "HEAD", "--env", "production")
	pins := f.cli("deployments", "production")
	if !strings.Contains(pins, "demo/api production code="+f.base) || !strings.Contains(pins, "demo/web production code="+f.base) {
		t.Fatal(pins)
	}
	f.app = first
	f.cli("sync")
	f.assert(f.cli("show", "HEAD", "spec.md"), "api base")
	if !strings.Contains(f.cli("read", "lore/spec.md", "--env", "production"), "api base") {
		t.Fatal("sibling moved production")
	}
	f.git("switch", "-c", "api/invites")
	f.cli("change", "create", "invites")
	note("expires after a day")
	f.app = second
	f.git("switch", "-c", "client/expiry")
	f.cli("change", "join", "invites")
	if !strings.Contains(f.cli("search", "expires"), "expires after a day") {
		t.Fatal("missing shared content")
	}
	note("show countdown")
	f.app = first
	f.cli("sync")
	status := f.cli("change", "status")
	if !strings.Contains(status, "demo/web@") || !strings.Contains(status, "demo/api@") {
		t.Fatal(status)
	}
	f.assert(f.cli("show", "HEAD", "spec.md"), "expires after a day")
	f.cli("change", "leave")
	f.git("switch", "main")
	f.cli("switch")
	f.assert(f.cli("show", "HEAD", "spec.md"), "api base")
}

func TestProjectGuards(t *testing.T) {
	f := projectFixture(t)
	file := filepath.Join(f.app, "specko.yml")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../escape", "lore", "-x"} {
		put(t, file, strings.Replace(string(raw), "id: private", "id: "+bad, 1))
		f.reject("init")
	}
	put(t, file, strings.Replace(string(raw), "optional: true", "readonly: true", 1))
	f.cli("init")
	f.reject("checkpoint", "-m", "no", "--source", "private")
	f.reject("deploy", "HEAD", "--env", "production", "--source", "private")
	f.app = filepath.Join(f.root, "app")
	old := f.cli("path")
	configure(f, "legacy")
	f.reject("init")
	f.assert(f.git("-C", old, "show", "HEAD:spec.md"), "original")
}

func TestConfiguredHelpIsolation(t *testing.T) {
	f := projectFixture(t)
	f.cli("init", "--source", "private")
	header := "---\ntype: article\nstatus: approved\nvisibility: public\n---\n"
	for _, source := range []string{"private", "lore"} {
		put(t, filepath.Join(f.cli("path", "--source", source), "help", "billing.md"), header+"Billing "+source)
		f.cli("checkpoint", "-m", "article", "--source", source)
	}
	f.reject("index", "--rev", "HEAD", "--help-dir", "help")
	got := f.cli("search", "Billing", "--rev", "HEAD", "--help-dir", "help", "--source", "lore")
	if strings.Contains(got, "private") || !strings.Contains(got, "Billing lore") {
		t.Fatal(got)
	}
	f.reject("index", "--rev", "HEAD", "--help-dir", "help", "--source", "private")
}
