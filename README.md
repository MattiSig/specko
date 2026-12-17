# 🦎 Specko

Keep specs, decisions and runbooks in step with your code. Fix a paragraph without pushing another application commit.

Specko is a local-first CLI. It keeps independent Git history in `.specko/` inside each application worktree. A checkpoint records the application commit that the documents describe. Work offline or share with a team using a separate Git remote. No account, daemon or hosted service required.

**Early preview** · Go 1.25+ to build · Git 2.31+ · Apache-2.0

## Install

Install the Go CLI with Git on your PATH.

```sh
go install github.com/MattiSig/specko@latest
```

Add your Go bin directory to PATH if needed. To build directly from a checkout, run `go build -o specko .`. The binary bundles the Go MCP SDK and Goldmark and uses the installed Git CLI. The optional animation uses stty for terminal size when available.

**Upgrading from the Python preview?** Reuse your existing .specko directory. Skip init and run `specko status` and `specko show HEAD` on a checkpointed commit. Check which executable is on PATH if both versions are installed.

## Explore Specko itself

This checkout tracks [specko.yml](specko.yml). It points at [Specko Lore](https://github.com/MattiSig/specko-lore), the public specs, decisions and roadmap. From the root of a fresh CLI clone:

    go build -o specko .
    ./specko init
    ./specko index
    ./specko context "How does Specko handle multiple repositories?"
    ./specko read lore/specs/projects.md

See [multi-repository projects](docs/projects.md) for private sources, shared changes and independent deployment pins. Contributors need only read access to explore. Review your target remote before syncing.

## Search an existing repo

Run in a Git checkout with Markdown and no specko.yml. No migration or model key required.

    specko index
    specko search "deployment"
    specko context "resolve a knowledge conflict" --budget 2000
    specko mcp

The last command starts a read-only stdio server for a trusted agent. Use a **separate restricted process** for customer-facing chat, such as `specko mcp --env production --help-dir help`. It serves approved public articles from the recorded deployment. See [retrieval and chatbot setup](docs/retrieval.md) for branch selection, cache privacy, local embeddings and MCP configuration.

## Start a single-source companion without specko.yml

The remaining examples use the original single-source layout. From an application repository with a commit and a configured Git identity, run these commands on your main branch.

```sh
specko init
mkdir -p .specko/specs
echo '# Invitations' > .specko/specs/invitations.md
specko status
specko checkpoint -m "Describe invitations"
specko show HEAD specs/invitations.md
git status --short
```

Specko adds a local exclusion to Git's info/exclude when needed. It leaves tracked files alone. Every checkpoint captures **all non-ignored changes** in the companion, including deletions. Review them first. Keep secrets and customer conversations out of it.

## Follow a feature

```sh
git switch -c feature/expiry
specko switch --from main
# Implement the feature and commit your application changes first.
echo 'Invitations expire after 24 hours.' >> .specko/specs/invitations.md
specko checkpoint -m "Specify expiry"
specko diff main HEAD
```

Use `specko switch` after switching back to an existing application branch. If you have unfinished edits, go back to the original branch and checkpoint them first. The CLI installs no hooks. Checkpoint explicitly after a rebase, squash or merge. For unchanged docs, an empty checkpoint links the new code SHA to the same content.

## Share through Git

On a machine with Git, create a separate bare repository. Use a private remote for internal docs, even when your application is public.

```sh
git init --bare -b main "$HOME/knowledge.git"
# From the application root, on main with the matching knowledge branch
git -C .specko remote add origin "$HOME/knowledge.git"
specko sync
```

In another application clone on the same machine, start on main and run `specko init --remote "$HOME/knowledge.git"`. Across machines use your trusted SSH URL instead of that path. Your Git server controls access. Sync each branch you want to share.

## Record a rollout

After a successful deployment, from a synced knowledge branch, run:

```sh
specko deploy "$DEPLOYED_SHA" --env production
git -C .specko log --first-parent --oneline specko-env/production
```

Use the exact deployed application SHA. No tag needed. This records the rollout and pushes its knowledge history if origin exists. It never deploys the application. The same command with an older SHA records a rollback. Use a single ordered deployment writer per environment.

Read the [CLI contract and recovery guide](docs/cli.md) before a team pilot. Try `specko crawl` in a true-color terminal for the mascot.

## Contributing

Run `go test ./...` and `go vet ./...` from this checkout. The tests use temporary repositories and a local bare remote. Keep the core usable with plain Git and no network service.
