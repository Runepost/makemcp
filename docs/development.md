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

1. Update `CHANGELOG.md`: move `Unreleased` entries under the new version heading.
2. Tag the release: `git tag -a v0.2.0 -m "v0.2.0" && git push origin v0.2.0`.
3. Build binaries with `make dist`; `VERSION` is taken from `git describe`, or pass
   `VERSION=v0.2.0`. The version appears in `makemcp version` and in the MCP
   `serverInfo`.

## Specification

The behaviour is defined by [SPEC.md](SPEC.md). If the implementation and the spec disagree,
fix one of them in the same change.
