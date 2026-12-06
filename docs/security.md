# Security model

makemcp is built for a single owner who wants an agent to run a fixed, reviewed set of
`make` targets. This document states what it protects and what it does not.

## Threat model

| Scenario | Protected | Not protected |
| --- | --- | --- |
| **Careless agent** misuses tools or edits the Makefile by accident | Argument validation, danger confirmation, pinning. The agent cannot expose `deploy`, loosen a regex or change a recipe without the pin failing. | Nothing material. |
| **Hostile or compromised agent** with write access to the project | The pinned Makefile and its includes cannot change unnoticed, so the agent cannot add tools or weaken schemas. | Anything a recipe executes: scripts, test files, `docker-compose.yml`, `composer.json`. An agent that can edit those can run arbitrary code through any exposed tool. |

For the second scenario, mount the project read-only into makemcp, or let the agent work in
a separate checkout whose changes are reviewed before they reach the project makemcp serves.

makemcp is not a build system, a secrets manager, or a replacement for CI and review.

## Authentication

- A static bearer token from `MAKEMCP_TOKEN`, at least 32 characters
  (`openssl rand -hex 32`). There is deliberately no flag, since flags show up in `ps` and
  shell history.
- Compared in constant time. Accepted in the `Authorization` header only, never in the query
  string.
- Failures return `401` with `WWW-Authenticate: Bearer` and no OAuth discovery hints.
- The token is never logged and never passed to `make`. Logs identify a caller by the first
  8 hex characters of the token's SHA-256.
- Rotate by restarting.

A static token is a deliberate simplification for a single-owner tool. It uses the same
`Authorization: Bearer` header the MCP authorization spec requires, so OAuth can be added
later without changing clients. A client that supports only OAuth cannot connect.

### Transport

- **Origin check.** Requests without an `Origin` header (non-browser clients) are accepted.
  Any other origin gets `403` unless listed with `--allow-origin`. This blocks DNS-rebinding
  attacks from browsers.
- **TLS.** Use `--tls-cert`/`--tls-key`, or terminate TLS in a proxy or tunnel. Without TLS a
  bearer token crosses the network in clear text; makemcp warns when it serves plain HTTP on
  a non-loopback address.
- **Sessions.** `Mcp-Session-Id` values are random 128-bit identifiers. Sessions are held in
  memory, expire after an hour idle and are capped at 256.

## Argument safety

1. Every value is validated against its declared schema before anything runs.
2. Values are delivered only as environment variables. The command line is the fixed argv
   `make -C <dir> -f <file> <target>`; there is no `sh -c` and no string concatenation on the
   gateway side.
3. `$`, NUL, CR and LF are always rejected, and `string`/`path` values cannot start with `-`,
   so a value cannot become an option flag or a make expansion.
4. `path` values must stay inside the project, including after symlink resolution. Dangling
   symlinks are followed to where they point, so a link to a file that does not exist yet
   cannot be used to create it outside the project.
5. Names that alter `make` or the shell (`PATH`, `IFS`, `MAKE*`, `LD_*`, ...) cannot be
   declared as arguments.
6. The child environment drops `MAKEMCP_TOKEN`, `MAKEFILES`, `MAKEFLAGS` and `GNUMAKEFLAGS`.

Validation protects values, not the recipe. See
[makefile-tags.md](makefile-tags.md#using-arguments-in-recipes) for how to write recipes that
keep the guarantee.

## Pinning

`--pin` decides how makemcp knows the Makefile it runs is the one a human approved. The
pinned set is the entry file plus every file reachable through `include`/`-include`
(an optional include that does not exist is pinned as absent, so creating it later is a
change).

| Mode | Source of truth | Notes |
| --- | --- | --- |
| `hash` | `makemcp approve` records SHA-256 hashes in `$XDG_STATE_HOME/makemcp/approvals.json` (mode `0600`). | The record lives outside the project and must not be writable by the agent. `approve` shows the tool list and what changed, and asks for confirmation (`--yes` skips the prompt for scripts). |
| `committed` | Git `HEAD`. | Any local modification, or an untracked file in the pinned set, makes makemcp refuse. Approval happens through your normal commit workflow, so **whoever can commit can approve**: see below. |
| `working` | Nothing. | Development only. Refused on non-loopback binds. |

The pin is checked at startup and immediately before every execution; a mismatch fails the
call and names the changed file. The tag set is read from the same bytes that were hashed, so
there is no gap between "what was approved" and "what was parsed". A small window remains
between the pre-run check and `make` reading the file; closing it needs the read-only mount
described above.

### Who can approve

A pin only helps if the agent cannot approve its own changes:

- In `hash` mode, anyone who can write `$XDG_STATE_HOME/makemcp/approvals.json`, or run
  `makemcp approve --yes` as that user, can approve. If the agent runs as the same OS user
  as makemcp, it can do both. Run makemcp, and keep its state directory, under a user the
  agent cannot act as.
- In `committed` mode, `HEAD` is trusted when makemcp starts and on every `SIGHUP`. A change
  committed while makemcp runs is still refused, because each call compares the files with
  what was loaded. But an agent that can `git commit` in the served repository gets its
  Makefile served after the next restart or reload. Use `committed` only when the agent
  cannot commit there, for example when it works in a separate checkout.

If the Makefile changes, calls fail until you run `makemcp approve` (or commit) and send
`SIGHUP`. A failed reload keeps the previous tool set.

## Sandbox

`mcp-network: none` and `mcp-readonly: true` are declarations; they are enforced only by a
sandbox backend, and makemcp fails closed:

- `--sandbox auto` uses bubblewrap on Linux when installed. Network `none` unshares the
  network namespace; read-only bind-mounts the project directory read-only.
- A tool whose limits cannot be enforced is hidden and uncallable. `check` and `list` say why.
  `--allow-unenforced` exposes it anyway and logs a warning on every call.
- `--default-network none` applies `none` to every target without an `mcp-network` tag.
- macOS has no backend in this release.

**Docker and Podman.** A recipe that runs `docker` hands the work to a daemon outside the
sandbox, and access to the Docker socket is effectively root. Restrict such containers in
their own configuration (`network_mode: none`, `read_only: true`). Killing `make` on timeout
does not stop containers; bound their runtime separately.

## Dangerous targets

`## mcp-danger: true` makes makemcp ask a human through MCP elicitation before every run.
Confirmation never comes from a tool argument, because the agent could fill it in. If the
client lacks elicitation, or the human declines, cancels or does not answer within two
minutes, the call is refused. There is no option to disable this.

## Resource limits

- When `make` exits, processes it left running in its process group (for example
  `server &`) get `SIGTERM`, then `SIGKILL` a second later, and stderr notes it. Leftovers
  cannot outlive the timeout or the concurrency limit. A process that starts its own
  session or process group (`setsid`, daemons, containers) is out of reach.
- On `SIGINT`/`SIGTERM`, makemcp stops accepting connections, gives running calls 10
  seconds, then stops the rest (SIGTERM, SIGKILL after 5 seconds) and waits for them before
  exiting.

- 2 concurrent runs; a third is rejected as `busy`.
- 64 KiB per output stream (the tail is kept, `truncated` is set).
- Timeout per target: 300 s by default, 3600 s at most. On expiry the whole process group
  receives `SIGTERM`, then `SIGKILL` after 5 seconds. A client that disconnects mid-call also
  terminates its run.
- Request bodies are limited to 1 MiB.

## Deployment checklist

- [ ] Bind to `127.0.0.1` unless remote access is needed.
- [ ] Remote access: set `MAKEMCP_TOKEN` and use TLS (built in or a proxy).
- [ ] Keep the approval file (`$XDG_STATE_HOME/makemcp/`) unwritable by the agent's user.
- [ ] Run `makemcp check` in CI so tag mistakes are caught before they reach production.
- [ ] Review `makemcp approve` output (new tools, changed files) before confirming.
- [ ] Mount the project read-only, or serve a reviewed checkout, if the agent can write files.
- [ ] Give recipes only the credentials they need; the child inherits makemcp's environment.
