package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Each environment is a separate branch of immutable deployment records.
// The event tree contains the deployed files, even when rolling back.
func (w workspace) deploy(rev, env, pinned string) error {
	app, docs := w.app, w.docs
	env, err := w.environment(env)
	if err != nil {
		return err
	}
	name, err := docs.branch()
	if err != nil {
		return err
	}
	code, err := app.resolve(rev)
	if err != nil {
		return err
	}
	var id string
	if pinned == "" {
		id, err = w.snapshot(code)
	} else {
		checkpoints, lookupErr := docs.git("log", "--first-parent", "--format=%H", "--grep=^"+w.trailer(code)+"$", "HEAD")
		if lookupErr != nil {
			return lookupErr
		}
		if !slices.Contains(strings.Fields(checkpoints), pinned) {
			return errors.New("snapshot must be a full checkpoint SHA for this code on the current branch")
		}
		id = pinned
	}
	if err != nil {
		return err
	}
	ref := "refs/heads/specko-env/" + env
	if _, err := docs.git("check-ref-format", ref); err != nil {
		return errors.New("invalid environment name")
	}
	local, err := docs.lookup(ref)
	if err != nil {
		return err
	}
	remotes, err := docs.git("remote")
	if err != nil {
		return err
	}
	publish := strings.Contains("\n"+remotes+"\n", "\norigin\n")
	previous := local
	if publish {
		previous, err = docs.deploymentBase(name, env, local)
		if err != nil {
			return err
		}
	}
	// Retrying a rollout must never publish a later editorial checkpoint.
	if previous != "" {
		prior, err := docs.readEvent(previous, "Deploy "+env)
		if err != nil {
			return err
		}
		if prior.code == code {
			if pinned != "" && pinned != prior.snapshot {
				return errors.New("already deployed with a different snapshot, use publish for corrections")
			}
			fmt.Printf("%s %s -> %s (already deployed)\n", env, code, prior.snapshot)
			return nil
		}
	}
	message := fmt.Sprintf("Deploy %s\n\nCode: %s\nSnapshot: %s", env, code, id)
	event, err := docs.record(previous, id, message)
	if err != nil {
		return err
	}
	if publish {
		if _, err := docs.git("push", "origin", event+":"+ref); err != nil {
			return err
		}
	}
	if _, err := docs.git("update-ref", ref, event, local); err != nil {
		return err
	}
	fmt.Printf("%s %s -> %s\n", env, code, id)
	return nil
}

func (r repo) deploymentBase(name, env, local string) (string, error) {
	if err := r.fetch(); err != nil {
		return "", err
	}
	upstream, err := r.lookup("refs/remotes/origin/" + name)
	if err != nil {
		return "", err
	}
	tip, err := r.resolve("HEAD")
	if err != nil {
		return "", err
	}
	if upstream != tip {
		return "", errors.New("sync this knowledge branch before recording a shared deployment")
	}
	remote, err := r.lookup("refs/remotes/origin/specko-env/" + env)
	if err != nil || local == "" {
		return remote, err
	}
	if remote == "" {
		return local, nil
	}
	ok, err := r.check("merge-base", "--is-ancestor", local, remote)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("local and remote deployment histories diverged")
	}
	return remote, nil
}

func (r repo) record(previous, id, message string) (string, error) {
	args := []string{"commit-tree", id + "^{tree}"}
	if previous != "" {
		last, err := r.git("log", "-1", "--format=%B", previous)
		if err != nil {
			return "", err
		}
		if last == message {
			return previous, nil
		}
		args = append(args, "-p", previous)
	}
	return r.git(append(args, "-p", id, "-m", message)...)
}

// Inspect the last fetched environment pins without mutating refs.
func (w workspace) deployments(env string) error {
	if w.ID == "" || !validID.MatchString(env) {
		return errors.New("deployments requires a project and an environment ID")
	}
	prefix := "refs/heads/specko-env/"
	if w.Remote != "" {
		prefix = "refs/remotes/origin/specko-env/"
	}
	prefix += w.project + "/"
	refs, err := w.docs.git("for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(refs) {
		key := strings.TrimPrefix(ref, prefix)
		component, suffix, ok := strings.Cut(key, "/")
		if !ok || suffix != env {
			continue
		}
		snapshot, err := w.docs.releaseView(w.project + "/" + key)
		if err != nil {
			return err
		}

		fmt.Printf("%s/%s %s code=%s snapshot=%s published=%s\n", w.project, component, env, snapshot.code, snapshot.snapshot, snapshot.effective)
	}
	return nil
}
