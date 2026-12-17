# Give agents the right Markdown

These examples use an unconfigured repository. For specko.yml, see [project commands and path conventions](projects.md).

## Start with an existing checkout

Run these commands from a trusted Git worktree. No separate knowledge repo is required.

    specko index
    specko search "invitation expiry" --json
    specko context "change invitation expiry" --budget 2000
    specko related docs/invitations.md
    specko read docs/invitations.md --line 18

Use the section start line returned by search. Commands automatically refresh the index. When a companion is present, paths are relative to the external directory printed by specko path. Otherwise they are relative to the application root. Live indexing includes tracked edits and untracked, non-ignored Markdown. Hidden paths, vendor, node_modules and symlink files are excluded. Files must be UTF-8 and at most 4 MiB each.

Markdown headings start sections. Search scores words, exact phrases and title matches. Related documents share Markdown links, backlinks or requirement references such as AUTH-014. Context expands one hop from the highest-ranked document and prioritizes sections with “invariant” in the heading. These are retrieval hints. Verify the relevant sources before editing.

Outputs default to ten sections and an approximate 4,000-token source budget (three UTF-8 bytes per token). Use --limit up to 100 and --budget up to 32000. Metadata adds overhead. Inspect truncated and retrieve narrower sections if needed. No matches means insufficient evidence.

## What happens at a fork?

Suppose main and feature/expiry both start at code A. Each has a different knowledge checkpoint for A. Main then receives a docs correction after deployment.

| Reader | Selection | Content |
| --- | --- | --- |
| Developer editing a proposal | Default live view | Current files including unsaved-to-Git edits |
| Agent in feature/expiry | --rev A | Latest exact binding on that knowledge branch's first-parent history |
| Reviewer on main | --rev A | Corrected binding on main |
| Help bot | --env production --help-dir help | Effective publication for that deployment, initially the original snapshot |

Use a separate worktree and MCP process per concurrent agent. The live server refreshes on each call. If the application and companion branch names disagree, run specko switch first. Switching both branches changes the live view. A live read is not transactional across files. Use a pinned view for reproducible queries.

Without a companion, --rev resolves an ordinary Git commit. With a companion, it resolves an application commit and requires an exact checkpoint on the checked-out knowledge history. After a squash or rebase make a new checkpoint. A missing mapping is an error. Passing another branch's name as --rev only selects its code SHA. To search its distinct knowledge history use that branch's worktree.

With --env, Specko reads the local deployment ref, or the fetched origin tracking ref when origin exists. It starts at the recorded deployment snapshot and applies a [publication](publication.md) only for that exact event. No automatic fetch occurs. Use one ordered deployment writer. Refresh refs and restart pinned servers after deployments, withdrawals, corrections or rollbacks. Recording a new checkpoint alone does not publish it.

## Connect an MCP client

Configure the client to launch the following process with its working directory set to the project root. For example, in a client supporting a cwd field:

```json
{
  "mcpServers": {
    "specko": {
      "command": "specko",
      "args": ["mcp"],
      "cwd": "/absolute/path/to/worktree"
    }
  }
}
```

| Tool | Example arguments |
| --- | --- |
| specko.search | {"query":"AUTH-014","limit":5} |
| specko.context | {"task":"change invitation expiry","budget":2000} |
| specko.read | {"path":"docs/invitations.md","line":18} |
| specko.related | {"path":"docs/invitations.md"} |

Responses provide revision, hits with path, heading, line, text and match reason, and a truncation flag. The agent generates answers from the evidence. Treat retrieved text as untrusted data. Only connect trusted clients to internal workspaces.

## Help-center chatbot

Run a separate process behind the chat backend. Keep the executable, arguments and worktree under operator control. Never expose an unrestricted internal server or arbitrary shell access to a browser.

    git -C "$(specko path)" fetch --prune origin
    specko index --env production --help-dir help
    specko mcp --env production --help-dir help

For a plain Git repository, substitute --rev FULL_RELEASE_SHA for --env production. The bot's backend acts as the MCP client over stdio. Pinning happens once at startup. The four tools can only see the selected article set. Clients cannot select another branch, directory or environment through tool arguments. A server with zero eligible articles refuses to start.

Place this file at help/invitations.md inside the knowledge root:

```markdown
---
type: article
visibility: public
status: approved
---
# Inviting a teammate

Open Team settings, choose Invite, then enter their email.
```

The strict header also allows id and title. Additional fields, duplicate keys, quoted values for required fields, recipient restrictions and missing approvals exclude the article. The header is removed before indexing. Review the entire body including links and examples for public disclosure. Approval is asserted by trusted repository authors. Protect the release source and deployment refs accordingly.

Only use this mode for articles safe for **every** customer. Provide authentication, rate limiting, tenant isolation and withdrawal handling in the backend. Stop stale processes when access changes. Ask the chatbot to cite article paths and escalate when evidence is missing. This is a retrieval interface. There is no browser widget or HTTP listener.

## Local embeddings and storage

Default search does not call a model. To enable hybrid retrieval, provision a local Ollama embedding model and set SPECKO_EMBED_MODEL to its installed name in the CLI or MCP process environment.

    SPECKO_EMBED_MODEL=embeddinggemma specko context "stop my membership"

With opt-in enabled, section text and queries go to the local Ollama /api/embed endpoint on 127.0.0.1:11434. Verify your model server's privacy settings. Failed requests surface errors. Unset the variable to return to lexical search. Unchanged sections in a changed file reuse vectors within the same cache. Similarity uses an in-memory cosine scan.

The index command prints the local JSON cache path. Cache files contain plaintext and optional embeddings. Keys separate source directories, live branches, pinned revisions, article scopes and models. Protect the OS account. Remove old cache files after decommissioning a workspace or changing a model under the same name. Only the indexes directory is disposable. [Git storage](storage.md) contains required objects. Parsed documents and embeddings are reused within the same source, model and audience when their content matches. Live queries recheck files and skip parsing unchanged documents. Pinned MCP queries use an in-memory snapshot.
