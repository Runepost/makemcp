# Makefile tags and arguments

makemcp reads the Makefile **as text**. It never runs `make` to discover tags, because
`make -pn` still evaluates `$(shell ...)` and would execute whatever the Makefile contains.

## Tag blocks

Tags are `##` comment lines directly above a target. A target is exposed only if its block
contains an `## mcp:` line.

```make
.PHONY: test

## mcp: Run tests
## mcp-timeout: 600
test:
	go test ./...
```

Rules:

- A block is the run of consecutive `## mcp...` lines immediately above the target line. A
  blank line or an ordinary comment between the tags and the target ends the block, which is
  reported as an error.
- The target line must declare exactly one plain target, `name:`. Multi-target lines
  (`a b:`), pattern rules (`%`), double-colon rules, computed names, target-specific variable
  lines and targets inside `define` or conditional blocks cannot be exposed.
- The tool name is the target name and must match `[a-z][a-z0-9_-]*`.
- The target must be listed in `.PHONY`. Otherwise a file or directory of the same name makes
  `make` print "nothing to be done".
- Tags are read from the entry Makefile only. Tags in included files are ignored.
- `include` and `-include` lines must name a literal path inside the project directory (no
  variables, no wildcards). Every included file becomes part of the pinned set.

## Tags

| Tag | Meaning |
| --- | --- |
| `## mcp: <description>` | Expose the target as a tool. The text is the description the agent sees. |
| `## mcp-arg: <NAME> <type> [constraint] [optional \| default=<value>] [-- <description>]` | Declare one argument. One line per argument. |
| `## mcp-danger: true` | Destructive. Every call needs human confirmation. |
| `## mcp-timeout: <seconds>` | Maximum runtime, 1 to 3600. Default 300. |
| `## mcp-readonly: true` | Run with the project directory read-only. Needs a sandbox backend. |
| `## mcp-network: none` or `host` | `none` runs without network access and needs a sandbox backend. `host` uses the host network. |

Each single-valued tag may appear once per target. `mcp-args:` (the v0.1 list form) was
removed and is reported as an error.

## Arguments

```
## mcp-arg: <NAME> <type> [constraint] [optional | default=<value>] [-- <description>]
```

`NAME` must match `[A-Z][A-Z0-9_]*`. An argument is required unless it is `optional` or has a
`default=`. The description is shown to the agent in the tool schema.

| Type | Constraint | JSON Schema | Notes |
| --- | --- | --- | --- |
| `int` | `min..max` (negatives allowed, e.g. `-5..5`) | `integer` with `minimum`/`maximum` | Safest numeric type. |
| `bool` | none | `boolean` | Delivered as `1` for true and an empty string for false. |
| `enum` | comma-separated values | `enum` | Literal values, no spaces. May start with `-`, so enums are the way to offer fixed flags. |
| `string` | `/regex/` | `string` with `pattern` | A pattern is mandatory. |
| `path` | none | `string` | Relative to the project directory; must stay inside it. |

### Regular expressions

- RE2 syntax: no lookarounds or backreferences, linear-time matching.
- The pattern is matched against the **whole value**. makemcp anchors it, so write no `^` or
  `$`. The schema sent to clients is `^(?:...)$`.
- The pattern ends at the first unescaped `/`. Write a literal slash as `\/`.
- Bound the length inside the pattern, for example `{1,100}`. Values over 1024 bytes are
  always rejected.

### Rules applied to every value

- Values containing NUL, CR, LF or `$` are rejected.
- `string` and `path` values may not start with `-`. Use an `enum` for a fixed list of flags.
- A `path` must be relative, contain no `..` component, and resolve inside the project
  directory after symlinks are followed (checked at call time). The recipe receives it with a
  `./` prefix.
- Defaults are validated against the argument's own constraint at `check` time and again at
  call time.
- Unknown argument names are rejected.

### Reserved names

These cannot be argument names because they change how `make` or the shell behave: names
starting with `MAKE`, `LD_`, `DYLD_`, `MAKEMCP_` or `LC_`, plus `PATH`, `HOME`, `SHELL`,
`IFS`, `ENV`, `BASH_ENV`, `SHELLOPTS`, `PS4`, `CDPATH`, `GLOBIGNORE`, `CURDIR`, `LANG`,
`TMPDIR`, `USER` and `GNUMAKEFLAGS`.

## Using arguments in recipes

Values reach the recipe **only as environment variables**. The executed command is always
`make -C <dir> -f <file> <target>`; nothing is appended to the command line.

Reference arguments as quoted shell variables. In a Makefile `$$` becomes `$` for the shell:

```make
## mcp: Greet someone
## mcp-arg: NAME string /[A-Za-z]{1,30}/ -- Who to greet
## mcp-arg: LOUD bool optional
greet:
	@if [ -n "$$LOUD" ]; then echo "HELLO, $$NAME"; else echo "Hello, $$NAME"; fi
```

Why not `$(NAME)`? Environment values are imported into make variables, and make expands
`$(NAME)` *itself*, textually, before the shell sees the line. That holds everywhere in the
Makefile, not only in recipes: `OUT := $(shell echo $(NAME))` runs the value through a shell
while make reads the file, before any target runs, so a value containing `;` becomes a
command. `makemcp check` reports every make-level use of a declared argument as an error. A quoted shell reference
cannot be broken out of by spaces, quotes, semicolons or backticks in the value.

Optional arguments without a default are simply unset. The `${VAR:+...}` form passes a flag
only when a value is present:

```make
	go test $${FILTER:+-run "$$FILTER"} ./...
```

### What `makemcp check` lints

| Finding | Severity |
| --- | --- |
| Declared argument expanded by make (`$(NAME)`, `${NAME}`, `$(NAME:a=b)`, `$N`) anywhere in the Makefile or an included file: recipes, inline recipes (`target: ; cmd`), `$(shell ...)`, `$(eval ...)`, conditionals, prerequisites and variable assignments | error |
| Declared argument used as an unquoted `$$NAME` | warning |
| `docker` or `podman` in a target tagged `mcp-network: none` or `mcp-readonly: true` | warning |

The lint is not a proof. It catches common mistakes; it cannot see everything a shell can do.

## Generated schema

For the `test` target in the README, the tool's input schema is:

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

Tool annotations are set from the tags: `destructiveHint` from `mcp-danger`, `readOnlyHint`
from `mcp-readonly`, and `openWorldHint` unless the effective network policy is `none`. They
are hints for the client; the gateway enforces the real rules itself.

## Call results

A tool result carries a JSON text object, with `isError: true` when the call failed or the
exit status is non-zero:

```json
{ "exit_code": 0, "stdout": "...", "stderr": "...", "duration_ms": 1840,
  "truncated": false, "timed_out": false }
```

Validation failures are returned as tool results with `isError: true` and a message naming the
argument and the violated constraint, so the model can correct its call. An unknown tool name
is a JSON-RPC `invalid params` error.
