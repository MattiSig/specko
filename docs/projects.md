# Multi-repository projects

Use one stable project ID and a distinct repository ID per app. In the example below, use api in one checkout and web in another. Keep the same source ID and remote wherever knowledge is shared.

```yaml
version: 1
project: shop
repository:
  id: api
knowledge:
  - id: product
    remote: https://git.example.org/shop/product.git
    visibility: public
    default: true
  - id: staff
    remote: git@git.example.org:shop/staff.git
    visibility: private
    optional: true
```

Review specko.yml before running init in any clone. Only use trusted remotes. Each source is an ordinary repository at the external path printed by specko path --source ID. Use HTTPS, SSH or an absolute path to a separate bare Git repository. Omit remote for local-only storage. Keep credentials outside config. IDs are lowercase letters and digits with optional hyphens and underscores, up to 63 characters. Choose one required writable default. Visibility defaults to private. Configure readonly: true for a reference source. Only Git server permissions enforce access outside the CLI.

## Onboard

    specko init
    specko init --source staff
    specko status
    specko search "returns"
    specko read product/specs/returns.md
    specko context "refund fees" --source staff

Init creates required sources. Optional sources require explicit initialization. On a new feature branch init uses the matching remote branch if present, otherwise origin/main if available. Repeating init preserves existing work. Sync independently to refresh a source. Start with a checkpoint on main for an empty remote.

| Operation | Default scope |
| --- | --- |
| status, switch | All initialized sources |
| index, search, read, related, context, mcp | All initialized sources with prefixed paths |
| path, checkpoint, show, diff, pull, watch, sync, deploy, deployments, publish, publication, change | Default source only |

Use --source ID to narrow any command. For show, paths are relative to the selected source. For retrieval, paths include the source ID even when narrowed. Pinned searches require an exact binding or deployment in **every selected source**. Select a single source when another has no matching record. A read-only sync fetches and fast-forwards without pushing.

## Share a change across different application branches

In the API checkout, start from a clean main companion, then:

    git switch -c api/returns
    specko change create refunds
    # Implement and commit the API change, edit "$(specko path --source product)/specs/returns.md"
    specko checkpoint -m "Describe refund calculation"
    specko sync

In the web checkout:

    git switch -c ui/credit
    specko change join refunds
    specko change status
    # Commit the web change and edit the relevant knowledge
    specko checkpoint -m "Explain the refund preview"
    specko sync

The shared identity is a Git branch named specko-change/shop/refunds. The local association lives in the selected companion's Git config for the current app branch. Each checkpoint records Specko-Code: shop/api@SHA or shop/web@SHA in that source. This includes the component name and SHA in the remote's history. Use a private source for private bindings. Sync before editing, inspect change status and reconcile divergent histories with Git. Unrelated sources follow their own app branch via specko switch --source staff --from main.

To integrate, switch the application back to main, run specko switch, then review and merge the shared knowledge branch at the directory printed by specko path --source product. Coordinate one knowledge merge, then sync and checkpoint each final application SHA separately. Use change leave on the original feature branch to detach its association and select or create that branch locally. No remote branches are deleted. There is no automatic PR or merge handling.

## Releases and agents

    specko deploy "$DEPLOYED_SHA" --env production
    specko deployments production
    specko mcp --source product --env production --help-dir help

A deployment changes only specko-env/PROJECT/REPOSITORY/ENV in the selected source. The listing reads last-fetched pins in that source. Fetch first for current shared state. Roll back by recording a previously checkpointed SHA after the app rolls back. Updates across remotes are independent, with no distributed transaction.

Use one MCP process per worktree. Only trusted maintainers should use the combined view. For public chat select a **single public source** and pin a revision or deployment. Keep Git permissions, OS accounts and caches separate across companies. Visibility labels alone provide no tenant security.

## Migration and recovery

For existing nested repositories, keep the same specko.yml during [migration](storage.md). To convert from a single source to a configured project, preserve the original checkout and use a fresh application clone. Initialize the new project from the separately backed-up knowledge remote. Existing unqualified bindings stay in the old history. Review and checkpoint required revisions under the new component ID.

If a switch fails partway, inspect specko status and retry the affected source explicitly. For a changed remote or source identity, preserve the old checkout and verify the replacement before reinitializing. Never remove the only copy of unsynced work.
