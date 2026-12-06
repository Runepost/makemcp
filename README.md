# makemcp

makemcp is a small gateway that serves selected `make` targets of **one Makefile** as
[MCP](https://modelcontextprotocol.io) tools over HTTP. The Makefile declares its own
agent-facing interface with `##` comment tags. makemcp parses the tags, generates tool
schemas, validates every call and runs the target.

- **Project-owned interface.** The Makefile decides which targets an agent may call and with which arguments.
- **Least exposure.** Targets without an `## mcp:` tag are invisible to the agent.
- **Safe by construction.** Arguments are validated against a declared schema and reach the
  recipe only as environment variables, never as part of a command string.
- **Fail closed.** Unknown arguments, constraint violations, a changed Makefile, limits that
  cannot be enforced and unauthenticated requests are all rejected.
- **One binary.** Standard library only, no config file.

## Install

Requires GNU `make` at runtime.

**Prebuilt binaries.** Each [GitHub release](https://github.com/Runepost/makemcp/releases)
has `tar.gz` archives for Linux and macOS on amd64 and arm64, with a `checksums.txt`:

```bash
tar -xzf makemcp_<version>_<os>_<arch>.tar.gz
sudo install makemcp_<version>_<os>_<arch>/makemcp /usr/local/bin/
makemcp version
```

**From source** (Go 1.24 or newer):

```bash
go install github.com/runepost/makemcp/cmd/makemcp@latest
```

Or build from a checkout:

```bash
make build        # writes bin/makemcp
```

Supported platforms are Linux and macOS. The network and read-only sandbox needs Linux with
[bubblewrap](https://github.com/containers/bubblewrap) (see [Sandboxing](#sandboxing)).

## Quick start

**1. Tag the targets you want to expose** in your Makefile:

```make
.PHONY: test rollback

## mcp: Run tests, optionally filtered
## mcp-arg: FILTER string /[A-Za-z0-9_][A-Za-z0-9_:.\/-]{0,99}/ optional -- Test name filter
## mcp-arg: SUITE enum unit,integration default=unit -- Which test suite to run
## mcp-timeout: 600
test:
	./scripts/test --suite "$$SUITE" $${FILTER:+--filter "$$FILTER"}

## mcp: Roll back migrations
## mcp-arg: STEPS int 1..5 default=1 -- Number of migrations to roll back
## mcp-danger: true
rollback:
	./scripts/rollback --steps "$$STEPS"
```

Recipes read arguments as quoted **shell** variables (`"$$NAME"`), not as make variables
(`$(NAME)`). See [docs/makefile-tags.md](docs/makefile-tags.md).

**2. Validate and review what would be exposed:**

```bash
makemcp check .
makemcp list .
```

**3. Approve the Makefile.** The default `--pin hash` mode only serves a Makefile a human
has approved:

```bash
makemcp approve .
```

**4. Start the gateway** with a secret token:

```bash
export MAKEMCP_TOKEN=$(openssl rand -hex 32)
makemcp . --bind 127.0.0.1 --port 5858
```

The MCP endpoint is `http://127.0.0.1:5858/mcp`.

**5. Connect a client.** For Claude Code:

```bash
claude mcp add --transport http myproject http://127.0.0.1:5858/mcp \
  --header "Authorization: Bearer $MAKEMCP_TOKEN"
```

Other clients are covered in [docs/clients.md](docs/clients.md).

## Commands

```
MAKEMCP_TOKEN=<secret> makemcp <dir|makefile> [options]    serve
makemcp check   <dir|makefile>                             validate tags, schemas and recipes; exit 1 on errors
makemcp list    <dir|makefile> [--json]                    print the tools that would be exposed
makemcp approve <dir|makefile> [--yes]                     record the Makefile hash for --pin hash
makemcp version
```

`<dir|makefile>` is a directory (makemcp uses `GNUmakefile`, `makefile` or `Makefile`, in that
order) or a single file such as `ci.mk`. makemcp always runs
`make -C <dir> -f <file> <target>`.

### Options

| Option | Default | Meaning |
| --- | --- | --- |
| `--port` | `5858` | TCP port. |
| `--bind` | `0.0.0.0` | Interface address. A non-loopback address requires `MAKEMCP_TOKEN`. |
| `--pin` | `hash` | `hash`, `committed` or `working`. See [Pinning](#pinning). |
| `--sandbox` | `auto` | `auto`, `bwrap` or `none`. See [Sandboxing](#sandboxing). |
| `--default-network` | `host` | Network policy for targets without `mcp-network`: `host` or `none`. |
| `--allow-unenforced` | off | Expose tools whose sandbox limits cannot be enforced, and log a warning per call. |
| `--tls-cert`, `--tls-key` | off | Serve HTTPS. |
| `--allow-origin URL` | none | Accept this `Origin` header. Repeatable. |
| `--log F` | stderr | Run log destination. |

### Environment

| Variable | Meaning |
| --- | --- |
| `MAKEMCP_TOKEN` | Bearer token, at least 32 characters. Required on non-loopback binds. Never passed to `make`. |
| `XDG_STATE_HOME` | Where approvals are stored (`$XDG_STATE_HOME/makemcp/approvals.json`, default `~/.local/state`). |

## Authentication

Every request must carry `Authorization: Bearer <token>`. The token comes only from the
`MAKEMCP_TOKEN` environment variable, so it never appears in `ps` output or shell history.

| Bind address | `MAKEMCP_TOKEN` | Result |
| --- | --- | --- |
| Non-loopback (including the default `0.0.0.0`) | set | Starts. Warns if TLS is off. |
| Non-loopback | unset | Refuses to start. |
| Loopback | set | Starts; token enforced. |
| Loopback | unset | Starts with a warning; no authentication. |

A bearer token crosses the network in clear text without TLS. On a non-loopback address use
`--tls-cert`/`--tls-key` or a TLS-terminating proxy. Rotating the token means restarting.

## Pinning

A tag controls *exposure*, not behaviour, so the Makefile is trusted code. makemcp checks at
startup and before every run that the Makefile (and every file it `include`s) is the one a
human approved.

| `--pin` | Behaviour |
| --- | --- |
| `hash` (default) | Compares SHA-256 hashes with the record made by `makemcp approve`, stored outside the project. |
| `committed` | Requires the files to be identical to Git `HEAD`. |
| `working` | No pinning. Development only; refused on non-loopback binds. |

After editing the Makefile, run `makemcp approve` again, then send `SIGHUP` to the running
process to reload. Connected clients receive `notifications/tools/list_changed`.

```bash
kill -HUP $(pgrep makemcp)
```

## Sandboxing

`mcp-network: none` and `mcp-readonly: true` are enforced through a sandbox backend. With
`--sandbox auto`, makemcp uses `bwrap` on Linux when it is installed. When no backend can
enforce a declaration, **the tool is hidden** (`check` and `list` say why) unless you pass
`--allow-unenforced`. On macOS no backend ships, so such tools are hidden by default.

## Dangerous targets

A target tagged `## mcp-danger: true` needs human confirmation on every call. makemcp asks
through MCP elicitation, so the prompt appears in the client's own UI. A client without
elicitation support cannot call these tools, and there is no switch to turn this off.

## Limits worth knowing

- Validation protects argument *values*, not the recipe. A recipe that expands a value
  unquoted can still misbehave; `makemcp check` lints for the common cases.
- A recipe that calls `docker` or `podman` hands work to a daemon outside the sandbox.
- At most 2 runs execute at once; further calls are rejected with `busy`.
- Processes a target leaves running in the background are stopped when `make` exits.
- Each output stream is capped at 64 KiB (the tail is kept) and every target has a timeout
  (default 300 s, maximum 3600 s).

The full threat model is in [docs/security.md](docs/security.md).

## Documentation

| Document | Contents |
| --- | --- |
| [docs/makefile-tags.md](docs/makefile-tags.md) | Tag and argument reference, with examples. |
| [docs/security.md](docs/security.md) | Threat model, authentication, pinning, sandbox, deployment advice. |
| [docs/clients.md](docs/clients.md) | Connecting Claude Code, Claude Desktop, Cursor, VS Code and SDKs. |
| [docs/architecture.md](docs/architecture.md) | Code layout and the life of a tool call. |
| [docs/development.md](docs/development.md) | Building, testing and releasing. |
| [docs/SPEC.md](docs/SPEC.md) | The v0.2 specification this implementation follows. |

## Contributing

See [docs/development.md](docs/development.md). Run `make all` before sending changes.

## License

makemcp is released under the [MIT License](LICENSE).
