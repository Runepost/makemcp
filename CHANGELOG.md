# Changelog

All notable changes are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Security

- `check` now reports a declared argument expanded by make anywhere in the Makefile or an
  included file, including `$(shell ...)`, conditionals, prerequisites and inline recipes.
  Such an expansion turned argument values into make or shell code.
- `path` arguments that go through a dangling symlink are resolved to its target, so they
  can no longer point outside the project.
- `GNUMAKEFLAGS` is a reserved argument name.

### Fixed

- Background processes left by a target no longer survive the run, and no longer turn a
  successful run into `exit_code: -1`.
- Shutdown stops running targets and waits for them, and closes notification streams and
  pending confirmations instead of waiting on them.
- Confirmation replies are matched on the decoded request id, so any valid JSON encoding of
  it is accepted.

### Changed

- `docs/security.md` explains who can approve a Makefile in `hash` and `committed` mode.

## [0.2.0] - 2026-12-06

### Added

- First implementation of the v0.2 specification: Makefile tag parser,
  argument validation, Streamable HTTP transport with bearer-token
  authentication, `check`, `list` and `approve` commands, pinning
  (`hash`, `committed`, `working`), bubblewrap sandbox backend and MCP
  elicitation for destructive targets.
- Release tooling: `VERSION` file, `make bump-*` and `make release`,
  `make dist` archives for linux and macOS (amd64, arm64) with checksums, and
  a tag-triggered Release workflow.
