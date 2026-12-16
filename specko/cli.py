"""One independent knowledge repository per application worktree."""
import argparse
import os
from pathlib import Path
import subprocess
import sys


class Error(Exception):
    pass


def git(path, *args, optional=False, data=None):
    result = subprocess.run(
        ["git", "-C", path, *args], input=data, capture_output=True
    )
    if result.returncode:
        if optional and result.returncode == 1:
            return ""
        raise Error(result.stderr.decode(errors="replace").strip()
                    or f"git {args[0]} failed")
    return result.stdout.decode().rstrip("\n")


def resolve(path, ref):
    return git(path, "rev-parse", "--verify", "--end-of-options", ref + "^{commit}")


def branch(path):
    name = git(path, "symbolic-ref", "--short", "-q", "HEAD", optional=True)
    if not name:
        raise Error("Detached HEAD. Switch to a branch first.")
    if name.startswith("specko-env/") or name == "specko-env":
        raise Error("specko-env is reserved for deployment history.")
    return name


def init(app, docs, remote):
    if remote and remote.startswith("-"):
        raise Error("Invalid remote.")
    if docs.exists() or docs.is_symlink() or git(app, "ls-files", "--", ".specko"):
        raise Error("Refusing to overwrite an existing or tracked .specko path.")
    name = branch(app)
    exclude = Path(git(app, "rev-parse", "--path-format=absolute",
                       "--git-path", "info/exclude"))
    exclude.parent.mkdir(parents=True, exist_ok=True)
    if not git(app, "check-ignore", ".specko/", optional=True):
        with exclude.open("a") as out:
            out.write("\n/.specko/\n")
    if not git(app, "check-ignore", ".specko/", optional=True):
        raise Error("Exclude /.specko/ in the application before continuing.")
    git(app, "init", "-b", name, ".specko")
    if remote:
        git(docs, "remote", "add", "origin", remote)
        sync(docs, name, publish=False)
    print(f"Knowledge workspace: {docs} ({name})")


def exists(docs, ref):
    return ref in git(docs, "for-each-ref", "--format=%(refname)", ref).splitlines()


def clean(docs):
    if git(docs, "status", "--porcelain", "--untracked-files=all") or (docs / ".git/MERGE_HEAD").exists():
        raise Error("Uncommitted knowledge edits. Checkpoint or resolve them first.")


def switch(app, docs, base):
    clean(docs)
    name = branch(app)
    if exists(docs, "refs/heads/" + name):
        git(docs, "switch", "--", name)
    elif exists(docs, "refs/remotes/origin/" + name):
        git(docs, "switch", "-c", name, "refs/remotes/origin/" + name)
    elif base:
        git(docs, "switch", "-c", name, resolve(docs, base))
    else:
        raise Error("New knowledge branch. Specify its starting point with --from BRANCH.")
    print(name)


def sync(docs, name, publish=True):
    clean(docs)
    git(docs, "fetch", "--prune", "origin")
    remote = "refs/remotes/origin/" + name
    local = "refs/heads/" + name
    if exists(docs, remote):
        if not exists(docs, local):
            git(docs, "switch", "-C", name, remote)
        else:
            git(docs, "merge", "--ff-only", remote)
    if publish and exists(docs, local):
        git(docs, "push", "origin", local + ":" + local)
        print(f"Synced {name} at {resolve(docs, local)}")


def snapshot(app, docs, revision):
    code = resolve(app, revision)
    # First-parent history avoids treating an unreviewed side branch as canonical.
    match = git(docs, "log", "--first-parent", "-1", "--format=%H",
                "--grep=^Specko-Code: " + code + "$", "HEAD")
    if not match:
        raise Error(f"No exact checkpoint for {code} on this knowledge branch.")
    return match


def deploy(app, docs, args):
    code = resolve(app, args.revision)
    checkpoint = snapshot(app, docs, code)
    ref = "refs/heads/specko-env/" + args.env
    git(docs, "check-ref-format", ref)
    publish = "origin" in git(docs, "remote").splitlines()
    local = resolve(docs, ref) if exists(docs, ref) else ""
    previous = local
    if publish:
        git(docs, "fetch", "--prune", "origin")
        upstream = "refs/remotes/origin/" + branch(docs)
        if not exists(docs, upstream) or resolve(docs, upstream) != resolve(docs, "HEAD"):
            raise Error("Sync this knowledge branch before recording a shared deployment.")
        remote = "refs/remotes/origin/specko-env/" + args.env
        if exists(docs, remote):
            if local:
                git(docs, "merge-base", "--is-ancestor", local, remote)
            previous = resolve(docs, remote)
    parents = ["-p", previous] if previous else []
    tree = git(docs, "rev-parse", checkpoint + "^{tree}")
    message = f"Deploy {args.env}\n\nCode: {code}\nSnapshot: {checkpoint}\n"
    if previous and git(docs, "log", "-1", "--format=%B", previous) == message.strip():
        event = previous
    else:
        event = git(docs, "commit-tree", tree, *parents, "-p", checkpoint,
                    data=message.encode())
    if publish:
        git(docs, "push", "origin", event + ":" + ref)
    git(docs, "update-ref", ref, event, local)
    print(f"{args.env} {code} -> {checkpoint}")


def run(args):
    if args.command == "crawl":
        from .mascot import crawl
        return crawl()
    if any(key in os.environ for key in (
        "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
        "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE",
    )):
        raise Error("Unset Git repository overrides before running Specko.")
    app = Path(git(".", "rev-parse", "--show-toplevel"))
    docs = app / ".specko"
    if args.command == "init":
        return init(app, docs, args.remote)
    if docs.is_symlink() or not (docs / ".git").is_dir():
        raise Error("Run specko init from the application first.")
    if args.command == "status":
        print("Code:", git(app, "status", "--short", "--branch").splitlines()[0])
        print("Knowledge:", git(docs, "status", "--short", "--branch"))
        return
    if args.command == "diff":
        old = snapshot(app, docs, args.before)
        new = snapshot(app, docs, args.after)
        subprocess.run(["git", "-C", docs, "diff", old, new, "--"], check=True)
        return
    if args.command == "show":
        target = snapshot(app, docs, args.revision)
        if args.path:
            sys.stdout.buffer.write(subprocess.check_output(
                ["git", "-C", docs, "cat-file", "blob", target + ":" + args.path]))
        else:
            print(git(docs, "ls-tree", "-r", "--name-only", target))
        return
    if args.command == "deploy":
        branch(docs)
        return deploy(app, docs, args)
    if args.command == "switch":
        return switch(app, docs, args.base)
    name = branch(app)
    if name != branch(docs):
        raise Error("Branch mismatch. Run specko switch or return to the original branch.")
    if args.command == "sync":
        return sync(docs, name)
    code = resolve(app, "HEAD")
    if (docs / ".git/MERGE_HEAD").exists():
        raise Error("Finish the knowledge merge with Git before checkpointing.")
    if any(line.startswith("Specko-Code:") for line in args.message.splitlines()):
        raise Error("Specko-Code is reserved for the application SHA.")
    git(docs, "add", "-A")
    print(git(docs, "commit", "--allow-empty", "-m", args.message,
              "-m", "Specko-Code: " + code))


def main():
    parser = argparse.ArgumentParser(prog="specko", description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    init_cmd = commands.add_parser("init", help="create or fetch a companion repository")
    init_cmd.add_argument("--remote", help="URL or absolute path to a separate Git remote")
    commands.add_parser("status", help="inspect application and knowledge branches")
    commands.add_parser("crawl", help="watch Specko cross the terminal")
    commands.add_parser("sync", help="fetch and fast-forward, then push this branch")
    switch_cmd = commands.add_parser("switch", help="follow the application branch")
    switch_cmd.add_argument("--from", dest="base", help="knowledge branch for a new branch")
    checkpoint = commands.add_parser("checkpoint", help="bind all knowledge edits to HEAD")
    checkpoint.add_argument("-m", "--message", required=True)
    diff = commands.add_parser("diff", help="compare two checkpointed application revisions")
    diff.add_argument("before")
    diff.add_argument("after", nargs="?", default="HEAD")
    show = commands.add_parser("show", help="list or read files at an application revision")
    show.add_argument("revision", nargs="?", default="HEAD")
    show.add_argument("path", nargs="?")
    release = commands.add_parser("deploy", help="record the deployed application revision")
    release.add_argument("revision")
    release.add_argument("--env", required=True)
    try:
        run(parser.parse_args())
    except (Error, OSError, subprocess.CalledProcessError, UnicodeError) as exc:
        parser.exit(1, f"specko: {exc}\n")
