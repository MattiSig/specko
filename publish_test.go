package main

import (
	"strings"
	"testing"
)

func TestPublicationLifecycle(t *testing.T) {
	f := setup(t)
	f.cli("sync")
	f.reject("publish", "--env", "production")
	first := f.git("-C", f.cli("path"), "rev-parse", "HEAD")
	deploy := func() { f.cli("deploy", "HEAD", "--env", "production") }
	deploy()
	f.cli("deploy", "HEAD", "--env", "staging")
	pin := func() string { return f.git("--git-dir", f.remote, "rev-parse", "specko-env/production") }
	original := pin()
	f.write("correction")
	f.reject("publish", "--env", "production")
	f.cli("checkpoint", "-m", "fix")
	f.reject("publish", "--env", "production")
	f.cli("sync")
	deploy()
	f.assert(pin(), original)
	read := func(env, want string) {
		t.Helper()
		if got := f.cli("read", "spec.md", "--env", env); !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	read("production", "original")
	id := f.git("-C", f.cli("path"), "rev-parse", "HEAD")
	f.reject("publish", "--env", "production", "--snapshot", first)
	f.cli("publish", "--env", "production", "--snapshot", id, "--if-current", original)
	f.reject("publish", "--env", "production", "--if-current", original)
	status := func() string { return f.cli("publication", "--env", "production") }
	before := status()
	f.cli("publish", "--env", "production")
	f.assert(status(), before)
	f.assert(pin(), original)
	read("production", "correction")
	read("staging", "original")
	f.git("commit", "--allow-empty", "-m", "new code")
	f.write("new feature")
	f.cli("checkpoint", "-m", "new release")
	f.cli("sync")
	f.reject("publish", "--env", "production")
	f.reject("deploy", "HEAD", "--env", "production", "--snapshot", first)
	deploy()
	read("production", "new feature")
	f.cli("deploy", f.base, "--env", "production", "--snapshot", first)
	read("production", "original")
}

func TestProjectPublication(t *testing.T) {
	f := projectFixture(t)
	f.write("initial")
	f.cli("checkpoint", "-m", "start")
	f.cli("sync")
	f.cli("deploy", "HEAD", "--env", "production")
	f.write("revised")
	f.cli("checkpoint", "-m", "edit")
	f.cli("sync")
	f.cli("publish", "--env", "production")
	if got := f.cli("read", "lore/spec.md", "--env", "production"); !strings.Contains(got, "revised") {
		t.Fatal(got)
	}
	f.git("--git-dir", f.remote, "rev-parse", "specko-pub/demo/api/production")
}

func TestLocalPublication(t *testing.T) {
	f := setup(t)
	f.git("-C", f.cli("path"), "remote", "remove", "origin")
	f.cli("deploy", "HEAD", "--env", "local")
	for _, body := range []string{"one", "two"} {
		f.write(body)
		f.cli("checkpoint", "-m", body)
		f.reject("publish", "--env", "local", "--snapshot", "")
		f.cli("publish", "--env", "local")
		if got := f.cli("read", "spec.md", "--env", "local"); !strings.Contains(got, body) {
			t.Fatal(got)
		}
	}
}

func TestPublicationRefreshAcrossClones(t *testing.T) {
	f := setup(t)
	f.cli("sync")
	f.cli("deploy", "HEAD", "--env", "production")
	writer := f.app
	reader := f.root + "/reader"
	f.git("clone", writer, reader)
	f.app = reader
	f.cli("init", "--remote", f.remote)
	check := func(want string) {
		t.Helper()
		if got := f.cli("read", "spec.md", "--env", "production"); !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	check("original")
	f.app = writer
	f.write("second version")
	f.cli("checkpoint", "-m", "edit")
	f.cli("sync")
	f.cli("publish", "--env", "production")
	f.app = reader
	check("original")
	f.cli("pull")
	check("second version")
}
