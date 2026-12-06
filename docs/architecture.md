# Architecture

makemcp is a single Go binary with no third-party dependencies. The MCP transport is
implemented directly on `net/http`.

## Layout

```
cmd/makemcp/          CLI: flag parsing, serve / check / list / approve
internal/makefile/    Resolve the Makefile, read tags as text, validate arguments, lint recipes
internal/pin/         Hashing, approval store, Git HEAD comparison
internal/sandbox/     Backend interface: none and bubblewrap
internal/runner/      Process-group execution, deadlines, bounded output capture
internal/gateway/     The ordered checks that guard a call; owns the tool set
internal/server/      Streamable HTTP, JSON-RPC, sessions, authentication, elicitation
examples/             A Makefile that `make check` validates in CI
docs/                 Documentation and the specification
```

Dependencies point one way: `server` → `gateway` → (`makefile`, `pin`, `sandbox`, `runner`).
`gateway` knows nothing about HTTP, which keeps it testable without a network.

## Packages

### `makefile`

- `Resolve` turns a directory or file into a `Source` (`Dir`, `File`), both absolute and
  symlink-free. It matches directory entries by exact name so case-insensitive filesystems
  behave like `make`.
- `Load` reads the entry file and its includes **once** and returns a `Parsed` holding the
  file contents and hashes, the tool definitions and a list of `Problem`s. Parsing the same
  bytes that are hashed is what makes pinning sound.
- `parse.go` implements tag blocks, target-line validation and `.PHONY` handling.
  `args.go` implements the argument grammar, validation and JSON Schema generation.
  `lint.go` scans recipes for unsafe use of declared arguments.

### `pin`

`Digest`/`Changed` compare file states, `Store` persists approvals atomically with mode
`0600`, and `VerifyCommitted` compares each file with `git show HEAD:./<path>`.

### `gateway`

Owns the tool set and implements `Call`, which runs the checks of the spec in order and stops
at the first failure:

1. resolve the tool (hidden tools are not resolvable)
2. validate and fill defaults
3. confirm, for `mcp-danger` tools
4. claim a run slot (2 at once, otherwise `busy`)
5. verify the pin against a fresh read of the files
6. wrap the command in the sandbox
7. run with a timeout, capturing bounded output
8. log one line (`caller`, `tool`, `args`, `status`, `duration`)

`Reload` swaps in a new tool set atomically and keeps the old one if loading or pin
verification fails.

### `runner`

Starts the command with `Setpgid`, `/dev/null` as stdin and a `WaitDelay` so a grandchild that
inherited the pipes cannot block the result. On timeout or context cancellation it sends
`SIGTERM` to the group, then `SIGKILL` after 5 seconds. Output goes through a tail buffer that
keeps the last 64 KiB per stream. On non-Unix platforms only a best-effort kill of the direct
child is available.

### `server`

- One endpoint, `/mcp`. `POST` carries JSON-RPC requests, notifications and responses; `GET`
  opens a notification stream (used for `tools/list_changed`); `DELETE` ends a session.
- Authentication and the `Origin` check run before anything is parsed.
- `initialize` creates a session and records whether the client advertised `elicitation`.
- A `tools/call` normally returns plain JSON. When a destructive tool needs confirmation, the
  response switches to `text/event-stream`: the server sends an `elicitation/create` request,
  the client answers with a separate `POST` that is routed to the waiting call by request id,
  and the final result is written to the same stream.
- JSON-RPC batches are not supported (they were removed from the protocol in 2025-06-18).

## Life of a tool call

```
client ──POST /mcp──▶ authorize ─▶ origin check ─▶ session lookup ─▶ tools/call
                                                                        │
                                          gateway.Call ◀────────────────┘
                          resolve → validate → [elicit] → slot → pin → sandbox
                                                                        │
                                                   runner.Run: make -C dir -f file target
                                                   (env = scrubbed env + validated args)
                                                                        │
client ◀── {exit_code, stdout, stderr, duration_ms, truncated, timed_out} ◀┘
```

## Design decisions

- **No dependencies.** The surface needed (JSON-RPC over HTTP, SSE for elicitation) is small,
  and a static binary with an auditable import list suits a tool whose job is to limit what
  an agent can do.
- **Fail closed everywhere.** Unknown input, unenforceable sandbox declarations, Makefile
  errors and pin mismatches all stop execution instead of degrading.
- **Parse text, never run `make` to discover.** Discovery cannot execute Makefile code.
- **Environment, not command line.** Values never touch a command string on the gateway side.
- **Approval state lives outside the project** so the agent cannot rewrite it.

## Known limitations

- Elicitation requires a client that implements it; destructive tools are unavailable
  otherwise.
- No macOS sandbox backend.
- No OAuth, no stdio transport, no resources or prompts.
- List-valued arguments cannot be expressed safely with the current types.
- A short window exists between the pre-run pin check and `make` reading the file.

These correspond to the open questions in [SPEC.md](SPEC.md#10-decisions-open-questions-and-changes-from-v01).
