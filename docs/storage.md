# External storage and synchronization

## Find your files

Run these commands from the application worktree. The resulting path is an ordinary editable Git checkout.

    specko path
    specko path --source lore
    git -C "$(specko path)" status

Each app worktree gets a random ID in its own Git admin directory, outside the tracked tree. Specko does not add an ignore rule or a nested checkout. Use git clone or git worktree add to create a new workspace. Copying an entire .git directory also copies its identity.

The default location is ~/.specko. To use a different absolute directory, set SPECKO_HOME consistently in your shell, editor and MCP launch settings before initialization.

| Directory | Contents |
| --- | --- |
| workspaces/ID/knowledge | Editable checkout, or one checkout per configured source |
| repositories | Bare Git stores containing fetched objects and retained tips |
| indexes | Disposable plaintext catalogs, parsed Markdown and optional vectors |
| locks | Process coordination files |

## Work with multiple companies

Give each project a unique ID and a separate knowledge remote. Reusing the same source ID or branch name in different projects is fine. A command only reads the current worktree's initialized sources. Live MCP servers stop serving if the project configuration or workspace identity changes. Restart them after configuration changes.

For configured sources, the project, source ID, visibility and remote URL determine the Git pool. Reuse happens across app components in the same project. Standalone companions share by remote. Branches, uncommitted edits, unpublished commits and change associations are local to the checkout. Retrieved documents and vectors are reused by content within the source, model and article scope. Search results come from the selected workspace or pinned snapshot.

**Sharing a Git remote shares its history.** A project name cannot restrict what a Git credential may fetch. Give each company separate Git access and use separate OS accounts where a security boundary is required. Do not mount another company's source into a combined agent session.

## Stay synchronized

- **specko pull** fetches and fast-forwards the current clean branch. No push.
- **specko watch --interval 1m --source lore** pulls immediately and periodically until interrupted. It stops on errors, mismatched branches, dirty work or divergence. Minimum interval is five seconds. Run it in a separate terminal. It never commits or pushes.
- **specko sync** performs the same fetch then pushes a writable branch. Checkpoint first.

Each pull checks the remote. Fetches into the same pool are serialized. New objects become reusable without changing any other workspace's files. Offline editing, checkpointing and search work locally. Retry pull or sync after reconnecting. For conflicting edits use the [review workflow](cli.md).

## Migrate a nested checkout

1. Keep the existing specko.yml and close other tools using the checkout. Back up the entire old .specko directory, including hidden files and uncommitted edits.
2. Run specko migrate from the application root. The command checks Git connectivity and moves the whole directory with a same-filesystem rename. It refuses to overwrite an existing destination, move tracked content or migrate an active merge. If the filesystems differ, leave the original intact and choose SPECKO_HOME on the same filesystem before migrating.
3. Review specko status, specko path and git -C "$(specko path)" status. Repeat with --source for each additional source. The next pull establishes shared storage for future fetches. Old objects remain in place. A previous local exclude rule is left alone.

For a new clone use specko init. Do not run migration on an unrelated directory. When switching layouts, follow [project migration](projects.md).

## Recovery

Record specko path before removing a worktree. Deleting the app does not remove its external checkout. A new clone gets a new identity, even at the same path. Recover uncommitted work by copying reviewed files from the old workspace or fetch local branches from its Git path.

Back up workspaces **and** repositories together. Git alternates contain absolute paths. Restore them to the same location. Do not delete the shared store, prune its retained refs or change the remote of an attached checkout. Use a fresh clone for a different remote. Before exporting a standalone backup, run git -C "$(specko path)" repack -a and verify it independently with its alternates file removed from the backup copy. A Git push alone does not save unstaged edits or local-only branches.

Only indexes can be discarded and rebuilt. Old caches from earlier versions may remain under the OS user cache directory. Protect or remove them separately.
