package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
)

type releaseEvent struct{ code, snapshot string }
type releaseView struct {
	releaseEvent
	deployment, publication, effective, current string
	remote                                      bool
}

// Both histories retain the knowledge commit as the last parent.
func (r repo) readEvent(event, title string) (releaseEvent, error) {
	var out releaseEvent
	info, err := r.git("log", "-1", "--format=%P%n%B", event)
	if err != nil {
		return out, err
	}
	parents, body, _ := strings.Cut(info, "\n")
	ids := strings.Fields(parents)
	lines := strings.Split(body, "\n")
	if len(ids) < 1 || len(ids) > 2 || len(lines) != 4 || lines[0] != title || lines[1] != "" || !strings.HasPrefix(lines[2], "Code: ") || lines[3] != "Snapshot: "+ids[len(ids)-1] {
		return out, errors.New("invalid release record")
	}
	out.code = strings.TrimPrefix(lines[2], "Code: ")
	out.snapshot = ids[len(ids)-1]
	return out, nil
}

// A rollback to the same code has a different deployment event ID.
func (r repo) releaseView(env string) (releaseView, error) {
	var v releaseView
	if _, err := r.git("check-ref-format", "refs/heads/specko-env/"+env); err != nil {
		return v, errors.New("invalid environment name")
	}
	remotes, err := r.git("remote")
	if err != nil {
		return v, err
	}
	prefix := "refs/heads/"
	v.remote = strings.Contains("\n"+remotes+"\n", "\norigin\n")
	if v.remote {
		prefix = "refs/remotes/origin/"
	}
	v.deployment, err = r.lookup(prefix + "specko-env/" + env)
	if err != nil {
		return v, err
	}
	if v.deployment == "" {
		return v, fmt.Errorf("no deployment for %s in local refs", env)
	}
	v.releaseEvent, err = r.readEvent(v.deployment, "Deploy "+env)
	if err != nil {
		return v, err
	}
	v.current, v.effective = v.deployment, v.snapshot
	v.publication, err = r.lookup(prefix + "specko-pub/" + env)
	if err != nil || v.publication == "" {
		return v, err
	}
	title, err := r.git("log", "-1", "--format=%s", v.publication)
	if err != nil {
		return v, err
	}
	if !strings.HasPrefix(title, "Publish "+env+" for ") {
		return v, errors.New("invalid publication record")
	}
	if title != "Publish "+env+" for "+v.deployment {
		return v, nil
	}
	p, err := r.readEvent(v.publication, title)
	if err != nil {
		return v, err
	}
	if p.code != v.code {
		return v, errors.New("publication code mismatch")
	}
	v.current, v.effective = v.publication, p.snapshot
	return v, nil
}

func (w workspace) publication(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	name := fs.String("env", "", "target environment")
	var expected, approved string
	if cmd == "publish" {
		fs.StringVar(&expected, "if-current", "", "expected effective event ID")
		fs.StringVar(&approved, "snapshot", "", "expected knowledge HEAD")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	emptyGuard := false
	fs.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" {
			emptyGuard = true
		}
	})
	if emptyGuard || *name == "" || fs.NArg() != 0 {
		return errors.New("expected --env NAME")
	}
	env, err := w.environment(*name)
	if err != nil {
		return err
	}
	r := w.docs
	if cmd == "publication" {
		v, err := r.releaseView(env)
		if err != nil {
			return err
		}
		fmt.Printf("%s code=%s deployment=%s original=%s published=%s current=%s\n", env, v.code, v.deployment, v.snapshot, v.effective, v.current)
		return nil
	}
	branch, err := w.matching()
	if err != nil {
		return err
	}
	if err = r.clean(); err != nil {
		return err
	}
	id, err := r.resolve("HEAD")
	if err != nil {
		return err
	}
	if approved != "" && approved != id {
		return errors.New("knowledge HEAD differs from approved snapshot")
	}
	remotes, err := r.git("remote")
	if err != nil {
		return err
	}
	if strings.Contains("\n"+remotes+"\n", "\norigin\n") {
		if err = r.fetch(); err != nil {
			return err
		}
		upstream, err := r.lookup("refs/remotes/origin/" + branch)
		if err != nil {
			return err
		}
		if upstream != id {
			return errors.New("sync this knowledge branch before publishing")
		}
	}
	v, err := r.releaseView(env)
	if err != nil {
		return err
	}
	if expected != "" && expected != v.current {
		return errors.New("release changed since review")
	}
	code, err := w.app.resolve("HEAD")
	if err != nil {
		return err
	}
	if code != v.code {
		return errors.New("check out the deployed application SHA before publishing")
	}
	trailer, err := r.git("log", "-1", "--format=%(trailers:key=Specko-Code)", id)
	if err != nil {
		return err
	}
	if trailer != w.trailer(code) {
		return errors.New("knowledge HEAD needs an exact checkpoint for the deployed application")
	}
	if v.effective == id {
		fmt.Println("already published", id)
		return nil
	}
	ok, err := r.check("merge-base", "--is-ancestor", v.effective, id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("checkpoint must include the current publication history")
	}
	message := fmt.Sprintf("Publish %s for %s\n\nCode: %s\nSnapshot: %s", env, v.deployment, code, id)
	event, err := r.record(v.publication, id, message)
	if err != nil {
		return err
	}
	ref := "refs/heads/specko-pub/" + env
	if v.remote {
		if _, err = r.git("push", "--force-with-lease="+ref+":"+v.publication, "origin", event+":"+ref); err != nil {
			return err
		}
	} else if _, err = r.git("update-ref", ref, event, v.publication); err != nil {
		return err
	}
	fmt.Printf("%s %s -> %s publication=%s\n", env, code, id, event)
	return nil
}
