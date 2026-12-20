# Hosted GitHub App

The optional `specko-app` MCP service gives a hosted agent GitHub access for one Specko project/component without a machine-wide Git login. It does not replace the ordinary `specko` CLI, install hooks, host a web editor, or register itself on GitHub.

For the optional server-side merge workflow, follow [Specko Sync](sync.md) as well. The instructions below cover MCP alone.

## Register and install

1. In GitHub, create a **private GitHub App**. Turn off webhooks if you are not using them elsewhere. Grant repository **Contents: read and write** if this server should write in both repositories; use **read-only** if it should only read. Do not grant unrelated permissions.
2. Install it on **only the selected application and Lore repositories** under the same owner. Do not make a private Lore repository public. Record the app's client ID (or app ID), the installation ID and the numeric repository IDs. Save the private key in the server's secret store or in a restricted file outside both Git worktrees.
3. Create and review the write branches through normal GitHub controls before enabling writes. Prefer a review branch in each repo and use repository rules for protected targets. Pushing a commit can run GitHub Actions or a deployment if that repo is configured to react to the chosen branch.

See [GitHub's installation token documentation](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-an-installation-access-token-for-a-github-app). The service requests fresh short-lived tokens per operation, with read permission limited to the required repositories and write permission limited to one destination. Removing repository access or uninstalling the app blocks later operations.

## Configure and run

Build with Go 1.25 or newer:

```sh
go build -o specko-app ./cmd/specko-app
```

Save an operator-controlled JSON configuration outside the repositories. The values below are examples; existing Specko project and component IDs must match their checkpoint trailers and release refs:

```json
{
  "app_id": "Iv1.example",
  "installation_id": 12345,
  "project": "team",
  "component": "web",
  "application": {
    "name": "example/web",
    "id": 1001,
    "read_branch": "main",
    "write_branch": "specko-review",
    "write_prefixes": ["cmd/", "internal/", "docs/"],
    "write_paths": ["README.md", "go.mod", "go.sum"]
  },
  "lore": {
    "name": "example/lore",
    "id": 1002,
    "read_branch": "main",
    "write_branch": "specko-review",
    "write_prefixes": ["specs/", "runbooks/"]
  }
}
```

- Use `write_prefixes` for directories and `write_paths` for exact files, including files in the repository root. Omit a repository's write settings to make it read-only. Using the read branch for writes requires `"allow_write_to_read_branch": true` explicitly. The server never writes Specko deployment or publication refs.
- Set `SPECKO_APP_READ_TOKEN` to a strong random bearer secret. If writes are enabled, give authorized writers a separate strong `SPECKO_APP_WRITE_TOKEN`. Use a secret manager, at least 32 characters per token, and distinct values. The reader cannot discover or call write tools. Give neither token nor the GitHub App key to an untrusted client.
- Run `./specko-app -config /secure/config.json -key /secure/github-app.pem`. By default it listens on loopback. For hosted access, terminate TLS in a trusted proxy on the same host, or configure the server with `-listen`, `-tls-cert` and `-tls-key`. Configure a Streamable HTTP MCP client to use `/mcp` over HTTPS with the appropriate Authorization bearer header. A trusted proxy must not strip that header or cache MCP traffic. `/healthz` indicates that the process is up, not that GitHub has granted access.
- Each instance is a trust boundary for **one** installation and application/Lore pair. Run separate instances with isolated bearer secrets when permissions, components or audiences differ. Do not copy private Lore into a public application repository. The app does not infer a user's GitHub permissions or grant machine access.

## Workflow

1. Use `repository_head` to inspect the configured application or Lore branch. Use `for_write: true` to get the head you plan to update.
2. Use `read_application` with an exact code SHA, or `read_lore` with exactly one of an application SHA or a Specko environment. Lore lookups use the configured branch's first-parent checkpoints or the deployment's effective publication. They never substitute the latest text for a missing binding. Reads support small UTF-8 text files, not raw dumps or arbitrary repositories.
3. Review the intended files and call `write_application` with the exact write-branch head in `expected_head`, a one-line message, and the changed text files. Then call `checkpoint_lore` with the returned app commit and the Lore branch's own expected head. A checkpoint may contain no file changes. Ordinary review and merge are separate. Get a fresh head and review again if either write conflicts; never blindly retry an ambiguous response.
4. App and Lore calls each make one normal, fast-forward commit to their own configured branch. They are **not** a cross-repository transaction. A successful app commit is not rolled back if the Lore checkpoint fails. Reading a reviewed snapshot from the read branch requires that the exact checkpoint be preserved in its first-parent history. When merging a Lore review branch, fast-forward if possible or record a fresh checkpoint on the read branch.
5. The MCP adapter does not publish knowledge, update release pins, dispatch app deployments, or request PR approval. A normal push can trigger configured repository automation. Keep credentials, live records and unreviewed private material out of committed text. This beta bounds history scans and batch sizes; use the local CLI if an older checkpoint falls outside the hosted search limit.

## Verify

```sh
go test ./...
go vet ./...
```

Tests use a local GitHub fixture and a real MCP client. For a live smoke test, use two disposable repositories and review branches. Read a checkpoint and an environment pin, then make an application edit and a Lore checkpoint. Verify that a read token cannot write, that a stale expected head leaves the branch unchanged, and that removing installation access blocks the next call. Do not test writes against production branches.
