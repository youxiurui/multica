# Project chat execution

By default, the owner of a local Codex device can send the first message
directly in a project whose in-place directory they linked. The server
checks the creator, device owner, resource and session at dispatch and
again while the task runs. The daemon verifies the same directory and
launches Codex in a private process environment. No per-chat permit or
dedicated filesystem is required for this mode. Use a trusted local tree
and trusted host writers. Shared storage cannot prevent a concurrent host
writer from introducing new hard links after the preflight check.

Update the server and daemon together. The Linux x86-64 execution host
needs Bubblewrap with file-descriptor bind support, libcap, Codex and
the parent process's model configuration. The daemon uses the absolute
path in `MULTICA_PROJECT_BWRAP` when configured. Otherwise it checks
`/usr/bin/bwrap` and, if absent, the trusted Codex package's
`vendor/<platform>/codex-resources/bwrap`. The project does not supply
these settings. The owner can preview visible text files in the project.
An explicit `MULTICA_CHAT_PREVIEW_ROOTS` mapping takes precedence.
Outside the project, only individual non-hidden files beneath the project's
parent can be requested for approval. Reading and appending require
separate approvals. The command sandbox never mounts the parent directory.

## Optional signed policy

Setting either permit variable below selects signed authorization. Configure
both on the server and daemon. Missing, invalid, expired or revoked grants
keep access disabled. This policy retains the dedicated mount requirement.

Build with `go build ./cmd/project-permit` from the server directory.
Run the trusted binary outside the project on the Linux execution host, in the
daemon's mount namespace. The administrator needs read access to the server
database through `DATABASE_URL`. Use a read-only database role. Keep credentials,
the signing key and permit storage outside every project and agent sandbox.

Configure the same `MULTICA_PROJECT_PERMIT_PUBLIC_KEY` (standard base64 of the
32 raw Ed25519 public key bytes) for the issuer, server and daemon. Set
`MULTICA_PROJECT_PERMIT_DIR` to an absolute administrator-controlled directory
on each host. Only the administrator may publish files there. Give the server
and daemon read-only access to the signed files. The issuer writes mode 0600.
For separate accounts or hosts, provision a protected read-only copy for each
reader and replace it by atomic rename. The command does not distribute files.

1. Ask the chat creator for the session ID shown in the read-only chat.
   Independently verify the user, device, project and dedicated mount root.
   Use an existing isolated tmpfs or trusted fuse.ext4 volume. Leave ordinary
   shared directories read-only.
   Before authorizing a persistent mount, run `TestMountedProjectVisibility`
   with the intended `MULTICA_TEST_FUSE2FS` binary in a private mount and PID
   namespace on a disposable image. Reject drivers that leave trailing bytes
   when a shorter file replaces a longer one. A mount ID alone cannot verify
   overwrite behavior.
2. Inspect with the intended lifetime (default one hour).

```sh
./project-permit -chat "$CHAT" -device "$DAEMON" -root "$ROOT" -ttl 1h
```

3. Review all displayed identifiers, path, mount identity and lifetime.
   Supply the reviewed digest and read a protected PKCS#8 Ed25519 PEM file
   through standard input. Never paste the key into a shell or chat.

```sh
./project-permit -chat "$CHAT" -device "$DAEMON" -root "$ROOT" -ttl 1h \
  -approve "$REVIEWED_DIGEST" < "$ADMIN_KEY_FILE"
```

4. Publish the resulting `<chat UUID>.jwt` to both readers. This replaces any
   previous grant and includes no external file permissions. The active chat
   refreshes access every ten seconds. The daemon checks the actual mount at
   launch. After expiry or a remount, inspect again before signing.

Remove the grant from both readers to prevent subsequent execution. Stop any
running task separately and verify termination. A device or path change requires
a new binding. Never edit the original chat's database row to retarget it.

## Persistent volume checks

Use an administrator-controlled driver and libraries outside the project.
The tested Debian amd64 combination is `fuse2fs` and `libext2fs2t64`
1.47.4-1+b4 with `libfuse3-4` 3.18.3-1. Scope any private library path to
the driver process. Pin the package digests from a signed distribution index.
The tested 1.47.2 driver leaves stale bytes after truncation. The executor
requires root inode 2 for signed `fuse.ext4` mounts and inode 1 for tmpfs.
These checks do not establish the driver version or prove durability.

Run `TestMountedProjectVisibility` and `TestProjectClaimToolchain` with the
intended driver on disposable images before signing. The latter uses a
temporary database, a loopback model and the opt-in toolchain. Verify repeated
builds, zero-length files and the refusal of stale mount identities.

Read-only recovery mounts are ineligible for execution, even with a matching
mount identity. After a driver crash, revoke the old permit and quarantine
the affected image. Preserve it unmodified. Inspect a copy with `e2fsck -fn`
and, if safe to mount, `-o ro,norecovery,nodev,nosuid`. Verify contents against
a trusted manifest. A clean structural check cannot prove that pending writes
survived. Restore a verified backup into a separate image and check the
restored data before allowing a new mount identity to be signed.

Keep a verified offline backup. Supervise a single foreground driver with
`-f -o nodev,nosuid` per image in the daemon's mount namespace. Stop writers,
unmount normally and wait for driver exit before checking the unmounted
image with `e2fsck -fn`. Keep the project read-only after any failed check
or unclean exit until recovery and content verification. The tested driver
does not provide journaled writes. If crash recovery requires journaling,
keep execution disabled. Kernel ext4 mounts are outside the current allowlist.

## Offline builds

The optional `go-node-v1` profile expects an immutable pnpm distribution with
an executable `bin/pnpm.cjs` and its `dist/pnpm.cjs`. Package shims use the
host's read-only dirname, sed and uname executables. Provision libacl and
librt alongside the other runtime libraries. Budget up to 3 GiB of private
scratch space per concurrent session, in addition to build process memory.
Provide verified Go vendor sources and offline frontend assets separately.
Do not expose a developer's home, credentials or shared package caches.

## Project workbench

Attach the local directory on the lead's runtime before binding the lead.
Use the main chat ID with the same signing procedure. The signed
`lead_binding` changes whenever the lead is replaced or cleared and rebound,
even for the same agent. Review the current device and mount and issue a new
permit before sending messages or running check-ins. A regular chat permit
cannot authorize a main chat. Rebinding does not confirm termination of an
already dispatched process.

## Project Responses transport

With no explicit project route or credential settings, the Linux daemon
checks the OS account's `~/.codex/config.toml` on startup. A local Responses
provider with `env_key = "SUB2API_API_KEY"` uses that existing daemon
environment variable. The top-level `model` supplies the default when the
agent has no model override. No separate project key is needed. The service
must already receive the variable at startup. A shell-only export may be
unavailable to a service. The project process receives a temporary session
credential and cannot select an environment variable or a routing file.

With no account configuration or a built-in OpenAI provider the daemon
uses the official Responses API with the parent's `OPENAI_API_KEY`. Unsafe
files, unsupported custom providers, profiles and missing relay credentials
disable project execution. The daemon does not consult task-specific
`HOME` or `CODEX_HOME` values.

To override the default for every project on a daemon, configure one
route and one dedicated credential source on the device.

- `MULTICA_PROJECT_RESPONSES_URL` accepts an exact HTTP endpoint on
  `127.0.0.1` with an explicit port and path `/v1/responses` or `/responses`.
- On Linux, `MULTICA_PROJECT_CODEX_CONFIG` selects the absolute path to
  `/etc/multica/codex/config.toml` or the daemon account's
  `.codex/config.toml` under its OS home directory. Set this only when
  the administrator trusts the file and controls its writers. The system
  path requires root ownership. The account path also accepts the daemon
  account as owner. Each component must deny group and other writes.
  Symlinks and multiply linked files are rejected.

On Linux with systemd, the administrator can configure the foreground daemon
unit once. Replace the example source path with the protected file holding
the existing relay credential. Keep the source outside project directories.

```ini
[Service]
Environment=MULTICA_PROJECT_CODEX_CONFIG=/etc/multica/codex/config.toml
Environment=MULTICA_PROJECT_RESPONSES_CREDENTIAL=systemd
LoadCredential=multica-project-responses-key:/path/to/protected/relay-key
```

Systemd supplies `CREDENTIALS_DIRECTORY` for the service. Each daemon process
reads only `multica-project-responses-key` under the service directory in
`/run/credentials` or `/run/user/<uid>/credentials`. The credential must be
a private, singly linked regular file, at most 8192 bytes, containing one
printable ASCII bearer value without spaces and an optional final LF.
Restart the unit to pick up a rotated credential. Keep the daemon account
and any other processes with access to the service credentials trusted.

Alternatively, a protected supervisor can inject `MULTICA_PROJECT_RESPONSES_KEY`
at each start. This variable is consumed before launching agents, so a
direct process handoff cannot reuse it. Never combine both sources.
Keep credentials out of task, agent and repository settings. A key matching
the official key is rejected.

Both account discovery and explicit global routing read the top-level
`model_provider` once at startup.
The matching `model_providers` table must select `wire_api = "responses"`,
with a loopback HTTP `base_url` at the port root or `/v1`. The daemon appends
`/responses` and applies the same endpoint checks. Custom headers, inline
credentials and native login files are never imported. Explicit routing
always uses its own credential source and ignores `env_key`.
A provider requiring OpenAI login or two simultaneous routing settings
disables mounted execution. Restart with fresh credentials after a change.

The service must own its loopback listener for the daemon lifetime. Use an
isolated network namespace if other local processes could take over the port.
The service must accept streaming POST requests and return SSE directly.
Redirects are rejected. A partial or invalid configuration disables project
execution. After correcting a missing credential, retry the message in the
same chat. Removing all overrides restores account discovery on Linux.

The configuration applies to every permitted project on that daemon. Use
separate daemon instances for different trust domains. A task-scoped relay
cannot be reused this way. A trusted runtime must provide an independently
authorized listener and credential valid for the daemon lifetime.
