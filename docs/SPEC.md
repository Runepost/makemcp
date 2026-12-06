# makemcp Specification v0.2

Dec 6, 2026 · @Chris luttikhuis

## 1. Overview

**makemcp** is a small gateway binary that serves selected `make` targets of one Makefile as MCP (Model Context Protocol) tools over HTTP. The Makefile declares its own agent-facing interface through `##` tags. The gateway parses those tags, generates tool schemas, validates every call, and runs the target. One makemcp process serves exactly one Makefile; to expose several projects, run several instances on different ports.

**Goals**

- **Project-owned interface.** The Makefile decides which targets the agent may call and with which arguments.
- **One convention for humans and agents.** Humans run the same `make` targets the agent uses.
- **Least exposure.** Untagged targets (deploy, prod) are invisible to the agent.
- **Safe by construction.** Every argument is validated against a declared schema before anything runs, and values reach the target only as environment variables, never as part of a command string.
- **Fail closed.** Unknown or missing arguments, constraint violations, pin mismatches, unenforceable sandbox declarations and unauthenticated requests are all rejected.

**Non-goals**

- Not a build system. It wraps `make`.
- Not a secrets or credential manager.
- Not a substitute for CI, code review or approval workflows.
- Not a defence against a hostile agent that can write to the project. Section 7 states what is and is not protected.

## 2. Running makemcp

makemcp needs one path, plus optional port and bind address. There is no config file.

```
MAKEMCP_TOKEN=<secret> makemcp <dir|makefile> [--port 5858] [--bind 0.0.0.0]
                                              [--pin hash|committed|working]
                                              [--tls-cert F --tls-key F] [--allow-origin URL]...
                                              [--sandbox auto|bwrap|none] [--log F]

makemcp check   <dir|makefile>    # validate tags, schemas, recipes; exit 1 on errors
makemcp list    <dir|makefile>    # print the tools that would be exposed
makemcp approve <dir|makefile>    # record the Makefile hash for --pin hash
```

| Option | Default | Meaning |
| --- | --- | --- |
| `<dir\|makefile>` | required | A directory or one Makefile. See path rules below. |
| `--port` | `5858` | TCP port. |
| `--bind` | `0.0.0.0` | Interface address. A non-loopback address requires `MAKEMCP_TOKEN` (section 3). |
| `--pin` | `hash` | How the approved Makefile is sourced (section 7). |
| `--sandbox` | `auto` | Enforcement backend for network and read-only tags (section 8). |
| `--log` | stderr | Run log destination. |

**Path rules**

- **Directory:** makemcp uses the first existing file among `GNUmakefile`, `makefile`, `Makefile`, the same order `make` uses. None found is a startup error.
- **File:** makemcp uses that file, and the working directory is the file's parent directory. This allows names such as `ci.mk`.
- The path is resolved to an absolute, symlink-free path at startup. It is the project directory for the lifetime of the process, and the anchor for the `path` argument type.
- makemcp always invokes `make -C <dir> -f <file> <target>`, never bare `make`, so a stray `GNUmakefile` cannot replace the approved file.

**Environment given to `make`**

The child inherits makemcp's environment except `MAKEMCP_TOKEN`, `MAKEFILES`, `MAKEFLAGS` and `GNUMAKEFLAGS`, which are removed. Declared arguments are then added (section 5).

## 3. Authentication and transport

makemcp serves MCP over **Streamable HTTP** at `/mcp`, the current HTTP transport; the older HTTP+SSE transport is [deprecated](https://auth0.com/blog/mcp-streamable-http/). Every request is authenticated with a static bearer token read from an environment variable.

**Token rules**

- The token comes from `MAKEMCP_TOKEN`. There is no command-line flag for it, because flags are visible in `ps` and shell history.
- Clients send `Authorization: Bearer <token>` on every request. The gateway compares it in constant time.
- Missing or wrong tokens get `401` with `WWW-Authenticate: Bearer`. The response carries no `resource_metadata`, so clients are not pointed at OAuth discovery.
- The token is accepted in the header only, never in the query string.
- The token must be at least 32 characters. Generate one with `openssl rand -hex 32`. A shorter token is a startup error.
- The token is never logged and never passed to `make` (section 2). Logs identify a caller by the first 8 hex characters of the token's SHA-256.
- Rotation means restarting the gateway.

**Startup rules**

| Bind address | `MAKEMCP_TOKEN` | Result |
| --- | --- | --- |
| Non-loopback (including the default `0.0.0.0`) | set | Starts. Warns if TLS is off. |
| Non-loopback | unset | Refuses to start. |
| Loopback (`127.0.0.1`, `::1`) | set | Starts; the token is enforced. |
| Loopback | unset | Starts with a warning; no authentication. |

**Transport hardening**

- **Origin check.** The MCP Streamable HTTP spec [requires servers to validate the `Origin` header](https://modelcontextprotocol.io/specification/draft/basic/transports/streamable-http) to stop DNS-rebinding attacks. makemcp accepts requests with no `Origin` (non-browser clients) and rejects any other origin with `403` unless it is listed with `--allow-origin`.
- **TLS.** With `--tls-cert` and `--tls-key` makemcp serves HTTPS. Without them a bearer token crosses the network in clear text, so on a non-loopback address put the gateway behind a TLS-terminating proxy or tunnel.

**Why a static token and not OAuth**

The MCP authorization spec is [optional for HTTP transports and built on OAuth 2.1](https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization), with token validation, audience binding and an authorization server. A static token is a deliberate simplification for a single-owner tool. It uses the same `Authorization: Bearer` header that spec requires clients to send, so OAuth can be added later without changing clients that already send the header.

**Client compatibility**

Most agent clients let you set a fixed `Authorization` header on a remote HTTP server. Support varies, and several clients have documented quirks; check the current docs of your client.

| Client | How to send the token | Notes |
| --- | --- | --- |
| Claude Code | `claude mcp add --transport http <name> <url> --header "Authorization: Bearer $TOKEN"` | If the header is rejected it reports failure rather than falling back to OAuth ([Zuplo](https://zuplo.com/learn/mcp/errors/configured-headers-ignored-when-oauth-discovery-present)). A reported bug has it ignore the header when the server also advertises OAuth ([issue](https://github.com/anthropics/claude-code/issues/59467)); makemcp advertises none. |
| Claude Desktop, Cowork, custom connectors | A "Request headers" field in the custom connector dialog, in beta and rolled out per customer ([Zuplo](https://zuplo.com/learn/mcp/errors/configured-headers-ignored-when-oauth-discovery-present)) | Claude.ai connectors were OAuth-only at one point ([issue](https://github.com/anthropics/claude-ai-mcp/issues/10)); verify your plan has the field. |
| Claude Desktop (stdio-only setups) | Bridge with [`mcp-remote`](https://github.com/geelen/mcp-remote) and `--header "Authorization: Bearer ${AUTH_TOKEN}"` | Also used by Cursor and Windsurf setups that only speak stdio. |
| Cursor | `headers` in `.cursor/mcp.json` | Staff-confirmed bug: configured headers are ignored when the server advertises OAuth discovery ([Zuplo](https://zuplo.com/learn/mcp/errors/configured-headers-ignored-when-oauth-discovery-present)). |
| VS Code | `headers` in the MCP config, with `${input:...}` prompts for the secret | Negotiates Streamable HTTP, falling back to SSE. |
| SDKs (Claude Agent SDK, Vercel AI SDK, LangChain) | `headers` option on the HTTP transport ([examples](https://zuplo.com/learn/mcp/authentication/api-key)) | Use `type: "http"`, not `sse`. |

A client that supports only OAuth cannot connect to makemcp in v0.2.

## 4. Tagging convention

Tags are `##` comment lines directly above a target. A target is exposed only if it has an `## mcp:` line. Tags are read as text from the approved Makefile; makemcp never runs `make` to discover them, because `make -pn` still evaluates `$(shell ...)` and would execute whatever the Makefile contains.

**Parsing rules**

- A tag block is the run of consecutive `## mcp...` lines immediately above the target line. A blank line or an ordinary comment between them ends the block.
- The target line must declare exactly one plain target: `name:`. Multi-target lines (`a b:`), pattern rules (`%`), double-colon rules, computed names, and targets inside `define` or conditional blocks cannot be exposed. `check` reports each as an error.
- The tool name is the target name and must match `[a-z][a-z0-9_-]*`.
- The target must be listed in `.PHONY`. Otherwise a file or directory with the same name makes `make` report "nothing to be done". `check` errors on this.
- Tags are read from the entry Makefile only. Tags in included files are ignored.
- `include` and `-include` lines must name a literal path inside the project directory. Variables, wildcards and paths outside the project are errors. Every included file is part of the pinned set (section 7).

**Tags**

| Tag | Meaning |
| --- | --- |
| `## mcp: <description>` | Expose the target as a tool. The text is the tool description shown to the agent. |
| `## mcp-arg: <NAME> <type> [constraint] [optional \| default=<value>] [-- <description>]` | Declare one argument. One line per argument. See section 5. |
| `## mcp-danger: true` | Destructive. The call needs human confirmation (section 6). |
| `## mcp-timeout: <seconds>` | Maximum runtime. Default 300, hard maximum 3600. |
| `## mcp-readonly: true` | Run with the project directory read-only. Needs a sandbox (section 8). |
| `## mcp-network: none` \| host | none runs without network access and needs a sandbox (section 8). host uses the host network. Destination allowlists are not supported in v0.2. |

The legacy `## mcp-args:` list from v0.1 is removed.

**Example**

```make
.PHONY: test rollback

## mcp: Run tests, optionally filtered
## mcp-arg: FILTER string /[A-Za-z0-9_][A-Za-z0-9_:.\/-]{0,99}/ optional -- Test name filter
## mcp-arg: SUITE enum unit,integration default=unit -- Which test suite to run
## mcp-timeout: 600
test:
	docker compose run --rm app vendor/bin/phpunit --testsuite "$$SUITE" $${FILTER:+--filter "$$FILTER"}

## mcp: Roll back migrations
## mcp-arg: STEPS int 1..5 default=1 -- Number of migrations to roll back
## mcp-danger: true
rollback:
	docker compose run --rm app php artisan migrate:rollback --step="$$STEPS"
```

The recipes read arguments as shell variables (`"$$NAME"`, which make passes to the shell as `"$NAME"`), not as make variables (`$(NAME)`). That is the delivery model described in section 5. The `FILTER` pattern cannot start with `-`, so it cannot become an option flag.

## 5. Arguments

**Declaration**

```
## mcp-arg: <NAME> <type> [constraint] [optional | default=<value>] [-- <description>]
```

`NAME` must match `[A-Z][A-Z0-9_]*`. An argument is required unless it is marked `optional` or has a `default=`. The optional `-- description` is shown to the agent in the schema.

| Type | Constraint | JSON Schema | Rules |
| --- | --- | --- | --- |
| `int` | `min..max`, negatives allowed (`-5..5`) | `integer`, `minimum`, `maximum` | Safest numeric option. |
| `bool` | none | `boolean` | Delivered as `1` for true and an empty string for false, because make and shell tests treat any non-empty string, including `false`, as true. |
| `enum` | comma-separated values | `enum` | Fixed set. Values are literal; no spaces. |
| `string` | `/regex/` | `string`, `pattern` | A pattern is mandatory. No unbounded free text. |
| `path` | none | `string` | Relative to the project directory. Must stay inside it. |

**Regex rules**

- The dialect is RE2 syntax: no lookarounds, no backreferences, linear-time matching.
- The pattern is matched against the whole value. makemcp anchors it itself, so authors write no `^` or `$`. The schema sent to the client wraps it as `^(?:...)$`.
- The regex ends at the last `/` before the next field. A literal `/` inside it is written `\/`.
- Length is bounded in the pattern, for example `{1,100}`. makemcp also rejects any value longer than 1024 bytes.

**Rules applied to every value, whatever the declared constraint**

- Values containing NUL, CR, LF or `$` are rejected.
- `string` and `path` values may not start with `-`. Use an `enum` for a fixed list of flags.
- A `path` value must be relative. It is rejected if it is absolute, contains `..`, or resolves outside the project directory after symlinks are followed. The check runs at call time. The value passed to the target is prefixed with `./`.
- Defaults are validated against the argument's own constraint at `check` time and again at call time.
- Unknown argument names are rejected.

**Reserved names**

The following cannot be used as argument names, because they change how `make` or the shell behave: names starting with `MAKE`, `LD_`, `DYLD_` or `MAKEMCP_`, and `PATH`, `HOME`, `SHELL`, `IFS`, `ENV`, `BASH_ENV`, `SHELLOPTS`, `PS4`, `CDPATH`, `GLOBIGNORE`, `CURDIR`, `LANG`, `TMPDIR`, `USER`, and any name starting with `LC_`. `check` rejects them.

**Delivery to the target**

Values reach the recipe only as environment variables. They are not placed on the `make` command line. The execution argv is fixed: `["make", "-C", <dir>, "-f", <file>, <target>]`. Recipes must reference arguments through the shell, quoted: `"$$NAME"`.

The reasons:

- A command-line variable such as `NAME=$(shell id)` is expanded by make itself before the recipe runs. Environment values are imported into make variables too, so rejecting `$` in every value (above) is still required.
- A quoted shell reference cannot be broken out of by spaces, quotes, semicolons or backticks in the value.

`check` flags recipes that use a declared argument as `$(NAME)` or as an unquoted `$$NAME`. The check is a lint, not a proof.

**Generated schema**

For the `test` target in section 4, the tool's input schema is:

```json
{
  "type": "object",
  "properties": {
    "FILTER": { "type": "string", "pattern": "^(?:[A-Za-z0-9_][A-Za-z0-9_:.\\/-]{0,99})$", "description": "Test name filter" },
    "SUITE":  { "type": "string", "enum": ["unit", "integration"], "default": "unit", "description": "Which test suite to run" }
  },
  "required": [],
  "additionalProperties": false
}
```

## 6. Execution

For each `tools/call`, the gateway runs these steps in order and stops at the first failure.

1. **Authenticate.** Check the bearer token and the `Origin` header (section 3).
2. **Resolve.** The tool name must be a discovered target.
3. **Validate.** Reject unknown arguments, missing required arguments, and any value that breaks its type, constraint or the universal rules (section 5). Then fill in defaults for omitted optional arguments.
4. **Confirm.** If the target has `mcp-danger: true`, ask a human (below).
5. **Verify the pin.** Recompute the hash of the approved files, or compare them with `HEAD` in `committed` mode (section 7). On a mismatch, refuse the call.
6. **Sandbox.** Apply `mcp-network` and `mcp-readonly` through the sandbox backend (section 8).
7. **Run.** Start `make -C <dir> -f <file> <target>` with the scrubbed environment plus the argument variables. No `sh -c` and no string concatenation is involved on the gateway side. The child gets `/dev/null` as stdin and its own process group.
8. **Time out.** At the deadline, send SIGTERM to the process group, then SIGKILL after 5 seconds.
9. **Return.** Send exit status, stdout, stderr and duration (section 9). Each stream is capped at 64 KiB; when it is longer, the tail is kept and `truncated` is set.
10. **Log.** Write one line per call: time, caller fingerprint, tool, argument names and values, exit status, duration.

**Confirming danger-tagged tools**

Confirmation never comes from a tool argument, because the agent could fill it in itself. makemcp uses MCP elicitation, which asks the human through the client's own UI. If the client does not support elicitation, or the human declines or does not answer, the call is refused. The gateway has no switch to turn confirmation off.

**Concurrency**

At most 2 runs execute at once. A third call is rejected with `busy` rather than queued.

**Limits of the model**

- The recipe is a shell script. Validation protects the values, not the recipe. A recipe that expands a value unquoted, or hands it to a tool that treats it as an option, can still misbehave. `check` lints for the common cases.
- Killing `make` on timeout does not stop containers that `docker compose` started through the Docker daemon. Recipes that start containers should bound their own runtime.

## 7. Trust and pinning

A tag controls exposure, not behavior. A tagged recipe can run anything, so the Makefile is trusted code, and makemcp must know that the Makefile it runs is the one a human approved.

**Threat model**

| Scenario | What makemcp protects | What it does not protect |
| --- | --- | --- |
| **Careless agent.** The agent misuses tools or edits the Makefile by accident. | Validation, danger confirmation, and pinning. The agent cannot expose `deploy`, loosen a regex, or change a recipe without the pin failing. | Nothing material. |
| **Hostile or compromised agent with write access to the project.** | The pinned Makefile and its includes cannot change unnoticed, so the agent cannot add tools or weaken schemas. | Anything a recipe executes: scripts, test files, `docker-compose.yml`, `composer.json`. An agent that can edit those can run arbitrary code through any exposed tool. |

For the second scenario, deploy makemcp with the project mounted read-only, or with the agent working in a separate checkout whose changes are reviewed before they reach the project makemcp serves.

**Pin modes (`--pin`)**

| Mode | How the Makefile is sourced | Notes |
| --- | --- | --- |
| `hash` (default) | SHA-256 over the entry file and every included file, compared with the approval recorded by `makemcp approve`. | The approval file lives outside the project, under `$XDG_STATE_HOME/makemcp/`, and must not be writable by the agent. `approve` shows the tool list and what changed since the last approval, and asks for confirmation. |
| `committed` | The entry file and includes must be identical to Git `HEAD`. | Any local modification, tracked or untracked within the pinned set, makes makemcp refuse. This is needed because `make` runs the working-tree file. |
| `working` | No pinning. | For development only. makemcp refuses this mode on a non-loopback bind address. |

**What the pin covers**

- Target tags and `mcp-arg` declarations.
- Recipes.
- Every file named by an `include` line (section 4).

**When it is checked**

At startup, and again immediately before every execution. Mismatch means the tool call fails and the log records which file changed. A small window remains between the check and the start of `make`; closing it needs the read-only mount described above.

**State outside the project**

The approval record is the only persistent state makemcp keeps, and it is stored outside the project directory so that the agent cannot rewrite it.

## 8. Sandbox, network and timeouts

`mcp-network` and `mcp-readonly` are declarations. makemcp enforces them only through a sandbox backend; without one, it cannot honour them, and it fails closed.

**Backends (`--sandbox`)**

| Value | Behavior |
| --- | --- |
| `auto` (default) | Use `bwrap` (bubblewrap) on Linux when installed. On other platforms there is no backend. |
| `bwrap` | Require bubblewrap. Network `none` uses an unshared network namespace; read-only uses a read-only bind of the project directory. Startup fails if bubblewrap is missing. |
| `none` | No sandbox. |

**Fail-closed rule**

A target that declares `mcp-network: none` or `mcp-readonly: true` is exposed only if the active backend can enforce it. Otherwise the tool is hidden, and `check` and `list` say why. The flag `--allow-unenforced` exposes such tools anyway and logs a warning on every call.

**Default network policy**

A target with no `mcp-network` tag gets the instance default, set with `--default-network host|none`. The default is `host`, the host network, because most real targets need it (image pulls, package installs). With `--default-network none`, every untagged target runs without network unless it declares `## mcp-network: host`.

**Docker caveat**

A recipe that calls `docker` or `podman` hands the work to a daemon outside the sandbox. A network namespace or read-only mount around `make` does not restrict the container, and access to the Docker socket is effectively root on the host. `check` warns when a target with these tags calls `docker` or `podman`. Restrict such containers in their own configuration (`network_mode: none`, `read_only: true`).

**Timeouts**

Every target has a timeout: `mcp-timeout` if declared (maximum 3600 seconds), otherwise 300. On expiry makemcp signals the whole process group. A timed-out call returns `timed_out: true` with any output captured so far.

## 9. MCP surface and errors

**Tools**

- One tool per exposed target, named after the target.
- The description comes from `## mcp:`. The input schema is generated from `mcp-arg` declarations (section 5).
- Annotations are set from the tags: `destructiveHint` from `mcp-danger`, `readOnlyHint` from `mcp-readonly`, `openWorldHint` unless the target declares `mcp-network: none`. These are hints for the client; the gateway enforces the real rules itself.
- The tool set is fixed at startup. After a new `makemcp approve`, send SIGHUP to reload; the gateway then sends `notifications/tools/list_changed`.
- Resources and prompts: none in v0.2.

**Result of a call**

A tool result holds a JSON text object and sets `isError: true` when the call failed or the exit status is non-zero:

```json
{ "exit_code": 0, "stdout": "...", "stderr": "...", "duration_ms": 1840,
  "truncated": false, "timed_out": false }
```

Validation failures are returned as tool results with `isError: true`, not as protocol errors, so the model can read the message and correct its call.

**Errors**

| Condition | Result |
| --- | --- |
| Missing or wrong token | HTTP `401`, `WWW-Authenticate: Bearer`. |
| Origin not allowed | HTTP `403`. |
| Unknown tool | JSON-RPC error (invalid params). |
| Unknown argument | `isError`; the message names the argument. |
| Missing required argument | `isError`; the message names the argument. |
| Type, pattern, range or enum failure | `isError`; the message shows the violated constraint. |
| Forbidden character or leading `-` | `isError`; names the argument and the rule. |
| Path outside the project | `isError`. |
| Danger tool, no confirmation | `isError`: not confirmed, or client cannot ask. |
| Pin mismatch | `isError`; names the changed file. |
| Too many concurrent runs | `isError`: `busy`. |
| Timeout | Process group killed; result has `timed_out: true` and partial output. |
| Non-zero exit | `isError`, with exit status and captured output. |

## 10. Decisions, open questions and changes from v0.1

**Open questions**

1. **Default bind address.** v0.2 keeps `0.0.0.0` as requested and makes a token mandatory off loopback. The alternative is a default of `127.0.0.1`, which is safe without a token.
2. **Implementation language.** Proposed: Go, for a single static binary, process-group control and sandbox launching. Python or TypeScript remain options for a prototype.
3. **Stdio transport.** Clients that only speak stdio need a bridge such as `mcp-remote`. A built-in `--stdio` mode would remove that dependency; it would also drop network authentication.
4. **OAuth.** A client that supports only OAuth cannot connect. Add an OAuth resource-server mode if such clients matter.
5. **Default pin mode.** `hash` works without Git but needs an explicit `approve` step; `committed` needs Git but approves through the normal commit workflow.
6. **macOS sandbox.** No backend ships in v0.2, so `mcp-network: none` and `mcp-readonly` tools are hidden there unless `--allow-unenforced` is set.
7. **List-valued arguments.** A target that takes several files cannot be expressed safely with the current types.

**Decisions in v0.2**

- One makemcp process serves one Makefile; several projects mean several processes.
- Make is the only runner.
- Authentication is a static bearer token from `MAKEMCP_TOKEN`.

**Changes from v0.1**

| Area | v0.1 | v0.2 |
| --- | --- | --- |
| Configuration | `makemcp.toml` with a `projects` map | None. One path argument plus flags. |
| Runners | `make`, `just` or `task` | `make` only. |
| Transport and auth | Unspecified | Streamable HTTP; bearer token from the environment; Origin check; optional TLS. |
| Passing values | Make command-line variables | Environment variables read through the shell. |
| Discovery | Parse tags, or run `make -pn` | Parse as text only. |
| Legacy `mcp-args` | Allowed | Removed. |
| Argument safety | Left to each pattern | Universal rules, RE2 full-match, reserved names, per-argument descriptions. |
| Pinning | Three options, config-driven | `--pin`, default `hash`; `committed` requires a clean tree; `working` loopback only. |
| Danger confirmation | Open question | MCP elicitation; no off switch. |
| Network and read-only | Declared tags | Enforced by a sandbox backend; hidden if unenforceable. |
| Timeout | Optional | Default 300 seconds, maximum 3600. |
| Entry file | Unspecified | Directory or file; always `-C <dir> -f <file>`. |
