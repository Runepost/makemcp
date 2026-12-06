# Changelog

All notable changes are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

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
