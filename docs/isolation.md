# Run a task inside SmolVM

[Settings](settings.md) · [Documentation](README.md)

**Linux pilot, off by default.** Each enabled task starts one Linux microVM when the first agent or Bash tab opens. All its terminals share a guest user, a private disk, an independent Git checkout and the same grants. A terminal in one task cannot opt into another task's broker. Scratchpad, the assistant, background services, workspace terminals and ordinary tasks still run on the server.

Use this pilot for a **trusted local Kamacu server and a disposable Git worktree**. Anyone who controls Kamacu or the server account can change settings, start host terminals or access the private disk. Keep the server on loopback or behind a trusted access boundary. The feature limits the filesystem and credentials available to guest programs. It does not isolate different users of the server or protect against an already compromised host.

## Start with offline Bash

1. On a Linux x86-64 server, install the standard [SmolVM](https://github.com/smol-machines/smolvm) 1.42.0 distribution, including its matching guest root filesystem. The account running Kamacu must have read/write access to `/dev/kvm`. Use a host that supports KVM API 12, `openat2`, `pidfd_open`, Landlock, seccomp and `renameat2`. The pilot expects Bash and Git under `/usr/bin`, a conventional x86-64 Linux library layout and private local storage. Verify downloads and keep the OS and guest tools patched.
2. Open **Settings → Isolation → Check SmolVM and KVM**. This checks the platform, KVM API and CLI version. The first boot checks the actual monitor, guest user, mount and network state. Unsupported hosts, including macOS, return an error for enabled tasks. Kamacu never retries an isolated launch on the host.
3. Select a workspace and project. Choose **On** for the test project. The project overrides the workspace, which overrides **Isolate task sessions by default**. Use **Inherit** to remove an override. A parent switch changes the default only. **Off** at a child scope is explicit.
4. Save the project's file rules before starting. Leave connections and development tools off for the first check. Use a Kamacu-managed Git task with an initial commit. Close any host terminals and detached tmux sessions first. Shared folders, imported checkouts, host tmux and custom agent commands are outside this pilot.
5. Open Bash and run `id -u`, `pwd` and `git status`. Expect UID 1002, `/storage/workspace` and a private Git working tree. Open a second Bash tab and check that both see the same files. In the first tab, run `printf 'draft\n' > vm-check.txt`.
6. Open **VM running → Review VM changes → vm-check.txt**. Check the content and select **Apply this file**. **Host diff** now shows the worktree change. Commit, fetch, sign, push or publish from your normal trusted host workflow after review.

Existing terminals keep their original execution environment. Close them before changing mode. A task cannot mix host and VM terminals. Each machine has two virtual CPUs, 2 GiB of RAM, a 4 GiB storage disk and a 2 GiB overlay. Allow additional host space for filtered snapshots, tools and package files. Multiple active tasks multiply these costs.

## Control the filesystem

- For sensitive repositories turn on **Only include listed paths** and add explicit **Read** or **Edit** rules. An empty list creates a blank guest checkout. The default with this switch off includes eligible tracked files.
- **Edit** gives the VM a private copy and allows a human to approve export of that file. **Read** includes the file and blocks export. Guest processes can modify their local copies. **Exclude** omits the file and blocks export, including all descendants. The closest matching rule wins among read and edit rules. Paths are relative to the project root and case-sensitive. Use **Read-only by default** to allow exports only from selected subtrees.
- On first launch Kamacu copies regular files tracked by the Git index, including current local edits. It leaves out untracked files, Git history, symlinks, submodules, common credential/configuration paths and dependency directories. It refuses to copy a tracked file replaced by a link, a hard-linked file, an unresolved index conflict or a checkout from a different repository. Limits are 30,000 files, 512 MiB per snapshot and 32 MiB per file.
- The exclusions cover names such as `.env*`, `.ssh`, `.aws`, `.git`, `.claude`, `.codex`, `.npmrc`, `*.pem`, `*.key` and Terraform state. **There is no secret scanner.** A token committed in `src/defaults.ts` or pasted into a prompt can be read by every program in the task and sent to a permitted provider. Exclude sensitive paths before launch.
- A second project must opt into **Offer as a read-only reference**. Select it in the consuming project. Its own exclusions apply, and its filtered project checkout, including tracked local edits, appears at `/opt/input/reference`. Its credentials and Git history stay out. This is a fixed snapshot. No VM can export to the reference.
- Kamacu mounts only dedicated copies of tools and inputs as read-only volumes. The host checkout, host home directory, control database, monitor sockets, credential files, SSH and GPG agents and Docker daemon stay outside those volumes. The guest has no general network route. Treat code, tool output and suggestions produced inside the VM as untrusted.

### Review, stop and recover

Review is per file. Kamacu checks the checkout and HEAD, content digests, executable bits, path permissions and the exact proposed bytes before applying a change. Each review grants one approval for up to five minutes. A newer edit on either side invalidates the approval. Refresh the list and review again. If the host diverged from the original baseline, preserve the draft separately and reconcile it manually. A fresh review cannot override the conflict.

The pilot handles additions, modifications and deletions of UTF-8 text up to 1 MiB per file. It rejects unsafe control characters, special files, links and new ignored paths. Remove unsupported entries in the guest if they prevent listing. Review executable files, build scripts and configuration carefully. Applying them can change what later runs on the host. A guest commit never updates the host branch.

Closing the last tab normally stops the VM after about one minute. A pending review can keep it alive until the approval expires. **Stop and retain disk** stops it immediately once all tabs are closed. **Review saved changes offline** opens the same saved disk with no live credentials or interactive sessions, even if a credentials file is missing. Stop offline review to open a terminal again.

**Discard disk** permanently removes the private checkout, caches, unapplied work and conversations. Worktree cleanup, task deletion and project deletion are blocked while a disk exists. Review before changing the project, engine, workspace, file rules, development tools or grants. Changes to the effective selection can make the old disk unavailable until the original selection is restored. Revoking a grant stops future requests. It cannot retract files already copied or data already sent.


## Add a model connection

Select the project in **Settings → Isolation**. Under **Host connections**, copy the filename shown for that project. Its random suffix binds the grant to the current project generation. A replacement project cannot inherit an old key simply by receiving the same numeric ID.

On the **server**, use a private file alongside the actual database. With the default database, the directory is `~/.kamacu/kamacu.db.isolation/connections`. Replace the filename below with the one displayed in Settings. Create this only for a project that needs a connection.

```sh
umask 077
root="$HOME/.kamacu/kamacu.db.isolation"
mkdir -p "$root/connections"
chmod 700 "$root" "$root/connections"
file="$root/connections/REPLACE-WITH-DISPLAYED-FILENAME.json"
touch "$file"
chmod 600 "$file"
```

Edit the file locally with a trusted editor. It must be an ordinary single-link file owned by the account running Kamacu. The server reads this file in plaintext. Keep it outside repositories, shared directories and backups that lack equivalent protection. Never paste a real token into the task, guest terminal, chat or browser settings. This pilot uses a file instead of an OS credential store.

For a Codex task the minimal example is

```json
{
  "engine": "codex",
  "model": "gpt-5.4",
  "apiKey": "REPLACE-LOCALLY"
}
```

Choose a model your API account permits. Enable **Agent model** and save project access. The server uses the configured engine and exact model. A mismatch prevents launch. Account login, sign-in refresh and API billing are independent of any host CLI subscription. Use a dedicated, limited API project, spending controls at the provider and a revocable key. Every process in the task can call the granted model, including programs started by the project itself. The broker limits request rate, concurrency, sizes and output tokens. It does **not** enforce a dollar budget.

| Engine value | Staged Linux installation | Broker endpoint | Conversation |
| --- | --- | --- | --- |
| `claude` | Native Claude Code executable on the server PATH | Anthropic Messages and token counting | Private session ID, `--bare` mode |
| `codex` | Native Codex with its bundled Bubblewrap helper, including the supported npm layout | OpenAI Responses | Resume opens the task's private conversation picker |
| `pi` | Managed Pi release and Node.js | OpenAI Chat Completions | Private session ID and provider configuration |
| `opencode` | Native OpenCode binary or supported npm native dependency | OpenAI Chat Completions | Open the session picker inside OpenCode |

[Google Antigravity](agent-integration.md#google-antigravity) requires a host session. An isolated task using Antigravity will refuse to launch the agent and keep its isolation policy.

The agent itself runs in the VM. Kamacu copies the selected executable and its dependencies at first boot. Updates require a new disk. It creates a separate home and uses a guest-local model endpoint with a placeholder credential. The host chooses the actual destination, rebuilds request headers and attaches the API key. Model input can leave the task. The guest has no general HTTP proxy.

Host subscription profiles, CLI extra arguments, host-defined model overrides, the task's regular model selection, Kamacu context folders, user plugins, automatic terminal monitoring and credential-bearing MCP integrations are excluded. Sign in to provider websites on the host as usual to manage separate API credentials. Sharing a host CLI home or forwarding the agent executable to the host would defeat the boundary. The pilot has no subscription or remote-agent fallback.

## Permit a small set of host operations

The `gh` and `aws` names inside the VM both link to a Kamacu client. Its binary name chooses a local parser. The host receives one structured operation and independently checks the task, grant, resource, role and expiry. It never accepts arbitrary shell commands or CLI option lists.

Additional optional fields in the same JSON file can look like this. Keep only the sections you use. Enable their corresponding switches in **Host connections** and save. This example alone supports Bash with the two CLI grants. Merge the model fields above to start an agent as well.

```json
{
  "github": {
    "repository": "example/demo",
    "number": 42,
    "head": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "token": "REPLACE-LOCALLY"
  },
  "aws": {
    "profile": "dev-readonly",
    "region": "eu-west-1",
    "account": "111111111111",
    "arn": "arn:aws:sts::111111111111:assumed-role/ExampleReadOnly/",
    "bucket": "example-bucket",
    "prefix": "public/"
  }
}
```

| Allowed guest command | Host action |
| --- | --- |
| `gh pr view 42 --json number,state,headRefOid` | Read the pinned repository and PR using a scoped GitHub token. Refuse a changed head. |
| `gh pr checks 42 --json name,state` | Fetch check runs and commit statuses for that approved head. Return at most 100 results. Exit 8 means pending. |
| `aws sts get-caller-identity --profile staging` | Run the trusted host AWS CLI using the configured profile. Check the expected account and assumed-role prefix. |
| `aws s3api list-objects-v2 --profile staging --bucket example-bucket --prefix public/` | Recheck identity, require the exact bucket, expected owner and prefix, then return up to 20 names and sizes. |

`staging` is the guest alias. The real profile lives on the server. Configure an actual non-production role with minimal IAM permissions and a trusted credential source. A name alone cannot establish that an account is safe. To grant identity only, omit both `bucket` and `prefix`. GitHub needs read access to the selected PR and, for checks, to check runs and commit statuses. Head updates require a new explicit selection. Do not rely on the returned checks as a merge authorization.

There is no general `gh api`, token export, AWS credential vending, guest Git push/fetch, authenticated curl, database tunnel, SSH forwarding, Docker socket, Kubernetes, cloud admin, Terraform, password-manager, signing or external MCP grant. Use separate host review for privileged operations.

The normal connection lease is one hour per VM start. A server restart retains the existing deadline. Expiry disables provider operations while leaving the checkout accessible. To renew, close all tabs, stop the VM and reopen it. Removing or changing the connection file prevents new requests using the previous values. Stop the VM to end current work before rotating credentials. Revoking the grant in Settings also cancels active bridges.


## Use tools and packages offline

**Development tools** controls optional copies of the installed Go distribution, Node.js with npm, and system Python 3 with uv if installed. Pi also requires Node. The task has independent writable caches. The Go toolchain uses `GOTOOLCHAIN=local` and disables cgo. Python excludes host site packages. No JDK or Gradle installation is copied.

For public packages, **Pinned packages** allows the server to download files before first boot. Each item needs a relative destination, a fixed HTTPS URL and a SHA-256 digest from a trusted source. Supply your own values for the illustrative fields below.

```json
{
  "packages": [
    {
      "name": "npm/example-1.0.0.tgz",
      "url": "https://registry.npmjs.org/example/-/example-1.0.0.tgz",
      "sha256": "REPLACE_WITH_64_LOWERCASE_HEX_DIGITS"
    }
  ]
}
```

| Destination below `/opt/input/packages` | Permitted source | Use in the VM |
| --- | --- | --- |
| `go/` | `proxy.golang.org` | Use the Go proxy layout including module info, zip and mod files. Supply the project's checksums. |
| `npm/` | `registry.npmjs.org` | Install a local tarball with `npm install --offline --ignore-scripts /opt/input/packages/npm/example-1.0.0.tgz`. |
| `wheels/` | `files.pythonhosted.org` | Use the offline wheel directory. Include a pinned `pip-*.whl` for the `pip` launcher. |
| `gradle/` | `repo.maven.apache.org`, `downloads.gradle.org` | Staged files only. A compatible runtime and build configuration are still required. |

The server rejects redirects, authentication, query strings, mismatched hashes, files above 64 MiB, more than 512 entries or a total above 512 MiB. It neither resolves dependency graphs nor runs installer scripts. Include all needed transitive dependencies. A hash pins the downloaded bytes, so it is important to choose trustworthy artifacts.

## Technical boundary and validation

- Kamacu serializes launches and lifecycle operations by task. It records a random machine ID, task generation, checkout, policy fingerprint and possible live process in SQLite. It reconciles the private SmolVM inventory on recovery. A stopped task retains its disk.
- SmolVM boots the guest through Linux KVM. Kamacu sets `SMOLVM_LANDLOCK=enforce` and `SMOLVM_SECCOMP=enforce`. It checks the inventory and monitor boot path, pins the process using a pidfd and checks `NoNewPrivs` and seccomp filter mode via `/proc`. These checks do not independently attest the content of the runtime's filters. The host, installed SmolVM distribution, matching root filesystem and selected tool installations are trusted.
- The linked clients use bounded length-prefixed messages on a forwarded Unix socket. A separate model socket carries restricted HTTP requests from a guest loopback relay. The host validates `SO_PEERCRED` against the pinned monitor, rechecks the live grant and task identity, allows four concurrent connections and rate-limits new requests. A PID, filename or task ID sent by guest code cannot grant authority.
- Staging and export use `openat2` with `RESOLVE_BENEATH`, `RESOLVE_NO_SYMLINKS`, `RESOLVE_NO_MAGICLINKS` and `RESOLVE_NO_XDEV`. Exports use directory descriptors, an exclusive temporary file and `renameat2` with no-replace or exchange. The server verifies the displaced file before retiring it. A raced host edit can therefore stop export. Review one file at a time, especially around host-side changes.
- For Codex, the bundled Bubblewrap helper runs inside the guest. Host Bubblewrap and a host CLI home are never shared. Check the security status of your particular Codex bundle before relying on its inner sandbox. The guest VM provides the host boundary.

### Run the checks

Ordinary `go test ./...` covers policy resolution, failed launches, cleanup guards, file paths, broker inputs and package pinning. For opt-in integration checks, build a matching Linux helper from the same checkout and use a local test machine with KVM. The tests create and discard their own disposable SmolVM state.

```sh
make build
go test ./internal/isolation -count=1 -timeout=10m -v \
  -args -smolvm-test-binary "$PWD/bin/kamacu"
```

Use `-race` before `-args` on hosts with a cgo compiler. Inspect the skipped tests for missing local agents and developer tools. Agent tests use the installed clients, real guest tool calls and an in-memory model transport. GitHub responses are simulated. The AWS test places a fixture executable first on PATH. The checks use no live provider account.

Before a wider rollout, use a small synthetic project with a separately approved, low-budget model account. Confirm interactive startup, a read, an edit, a resume, token expiry, account revocation and billing. Repeat read-only GitHub and AWS calls with dedicated test accounts. Keep production credentials and private repositories out of those checks. Requalify every runtime, client or platform change.
