# Development

## Requirements

- Go 1.24 or newer
- GNU `make` (the tests run real targets)
- `git` (the `committed` pin mode is tested against a temporary repository)
- Optional: [golangci-lint](https://golangci-lint.run) v2 for `make lint`

## Common tasks

```bash
make help        # list targets
make build       # bin/makemcp
make test        # unit tests
make race        # tests with the race detector, uncached (what CI runs)
make cover       # coverage summary
make fmt         # gofmt
make lint        # golangci-lint
make dist        # cross-compile linux and darwin, amd64 and arm64 into dist/
make all         # fmt, vet, test, build
```

Run the example end to end:

```bash
export XDG_STATE_HOME=$PWD/.state      # keep the approval out of your real state dir
make build
./bin/makemcp approve examples --yes
MAKEMCP_TOKEN=$(openssl rand -hex 32) ./bin/makemcp examples --bind 127.0.0.1
```

## Conventions

- Standard library only. Adding a dependency needs a good reason.
- Keep `gateway` free of HTTP types and `server` free of execution logic.
- Every rejection path of the spec has a test. When you add a validation rule, add the
  failing case first.
- Tests that need `make` or `git` skip themselves when the tool is missing.
- Comments explain *why*; exported identifiers have doc comments.
- Run `gofmt` and `go vet` before committing; CI enforces both.

## Project layout

See [architecture.md](architecture.md).

## Releasing

The `VERSION` file is the single source of truth (`X.Y.Z`). It is stamped into the binary and
shown by `makemcp version` and in the MCP `serverInfo`. Builds of anything other than the
commit tagged `v<VERSION>` are marked `X.Y.Z-dev+<commit>`.

1. Write the release notes under `## [Unreleased]` in `CHANGELOG.md` as you work.
2. Bump the version: `make bump-patch`, `make bump-minor`, `make bump-major` or
   `make set-version V=1.2.3`. This updates `VERSION` and turns `Unreleased` into a dated
   section.
3. `make release` checks that you are on `main` with a clean tree, runs the race tests,
   commits `VERSION` and `CHANGELOG.md` if they changed, and creates the annotated tag
   `v<VERSION>`.
4. Publish: `git push origin main v<VERSION>`.

The **Release** workflow (`.github/workflows/release.yml`) then verifies the tag matches
`VERSION`, runs the tests, builds `tar.gz` archives for linux and darwin on amd64 and arm64
plus `checksums.txt`, smoke-tests the linux/amd64 binary and creates the GitHub release with
the changelog section as its notes. Run the workflow manually to get the archives as a
build artifact without publishing.

Build the same archives locally with `make dist` (output in `dist/`).

### SHA-256 repository

This repository uses the SHA-256 git object format. `actions/checkout` cannot check out such
a repository ("mismatched algorithms: client sha1; server sha256"), so the workflows check out
with plain git (`git init --object-format=sha256` plus `git fetch`). Keep that step if you
add jobs, or recreate the repository with the default SHA-1 format to use the standard action.

## Specification

The behaviour is defined by [SPEC.md](SPEC.md). If the implementation and the spec disagree,
fix one of them in the same change.
