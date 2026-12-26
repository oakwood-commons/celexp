# AGENTS.md

Agent guide for `oakwood-commons/celexp`, a standalone, dependency-light Go library for compiling and evaluating Common Expression Language (CEL) expressions with a compiled-program cache, restricted environments, lazy maps/conditions, and extension function namespaces.

## Commands

Repository tasks live in root `actions.yaml`. Run them with `scafctl run action <name>`:

~~~bash
scafctl run action build            # Compile all packages (go build ./...)
scafctl run action test             # Run unit tests with -race, -shuffle=on, -count=1
scafctl run action test-cover       # Run tests with atomic coverage into cover/cover.out
scafctl run action format-check     # Fail if any Go file needs gofmt -s
scafctl run action fmt              # Format Go files with gofmt -s and golangci-lint fmt
scafctl run action lint             # Run golangci-lint run ./...
scafctl run action lint-fix         # Run golangci-lint run --fix ./...
scafctl run action vet              # Run go vet ./...
scafctl run action vulncheck        # Run govulncheck ./...
scafctl run action coverage-report  # Print function-level coverage summary
scafctl run action coverage-check   # Enforce >= 70% total test coverage
scafctl run action coverage-html    # Generate HTML coverage report in cover/coverage.html
scafctl run action bench            # Run benchmarks with memory allocation stats
scafctl run action bench-save       # Save benchmark results to bench/latest.txt
scafctl run action bench-compare    # Compare bench/latest.txt against bench/baseline.txt
scafctl run action test-embedder    # Run standalone examples/embedder consumer smoke test
scafctl run action mod-tidy         # Download and tidy Go module dependencies
scafctl run action clean            # Remove dist/, cover/, bench/, coverage.out
scafctl run action ci               # Full local gate: format-check, lint, test, build
~~~

Validate `actions.yaml` after editing it:

~~~bash
scafctl validate -f actions.yaml
~~~

## Package Layout

- `celexp.go`, `cache.go`, `condition.go`, `lazymap.go`, `context.go`, `data.go`, `validation.go`, `refs.go`, `refs_position.go`, `equality.go`, `helpers.go`, `appconfig.go`, `logging.go`: Root `celexp` package (`Expression`, `Condition`, `LazyMap`, `ExtFunction`, `ProgramCache`, compile/evaluate/validate, and logger seam).
- `bootstrap/`: Convenience `Default()` wiring that registers the `env` and cache factories.
- `conversion/`: Go <-> CEL value conversion helpers.
- `detail/`: Extension function detail and documentation builders.
- `env/`: CEL environment construction (`New`, `NewWithSink`, `NewRestricted`, `SafePredicate`), factory registration, and the `debug.Sink` seam.
- `ext/`: Extension registry (`All`, `BuiltIn`, `Custom`, `Namespaces`, `Select`, `SelectOptions`) and namespace subpackages (`arrays`, `debug`, `filepath`, `guid`, `host`, `map`, `marshalling`, `math`, `out`, `regex`, `sort`, `strings`, `time`, `url`).
- `internal/`: Internal helpers (`arrays`, `compare`, `dnslabel`, `pathnorm`) not part of the public API.
- `examples/embedder/`: Standalone Go module verifying external consumption with zero dependency on downstream CLIs.
- `actions.yaml`: Root scafctl Solution defining local and CI tasks.
- `.github/workflows/ci.yaml`: Calls `oakwood-commons/.github/.github/workflows/go-ci.yml@v1` (`CI / DCO`, `CI / Lint`, `CI / Test`) and uploads PR coverage to Codecov for same-repo pull requests.
- `.github/workflows/benchmark.yml`: Pull-request benchmark comparison workflow.
- `.github/workflows/release.yml`: Calls `oakwood-commons/.github/.github/workflows/go-lib-release.yml@v1` for tagged `v*` releases (requiring a `v<N>.<N>.<N>` tag with optional dot-separated prerelease identifiers reachable from `main`, `go test -race`, and `govulncheck`).

## Key Invariants

- **Zero downstream CLI/application dependencies**: Keep `celexp` dependency-light (`cel-go`, `go-logr`, `google/uuid`, `golang.org/x/text`, `gopkg.in/yaml.v3`, and CEL protobufs). `go list -deps ./...` must never pull in `scafctl` or any downstream consumer module; `examples/embedder` verifies this boundary.
- **Injection seams and factory indirection**: Application concerns (`logr.Logger`, `debug.Sink`, config directory provider) are injected rather than imported. Root `celexp` must not import `env`; `env` registers itself via `SetEnvFactory` and `SetCacheFactory` (wired by `bootstrap.Default()`).
- **Stable CEL API and sandbox boundaries**: CEL-visible function names (`ExtFunction.Name`) and allowlist namespaces (`ExtFunction.Namespace`) are stable public API. `env.NewRestricted` must fail closed on unknown namespaces, and `Condition` / `LazyMap` must fail closed without resolving unread lazy entries on `has(...)`, `in`, or `size(...)`.
- **Concurrency and panic-free evaluation**: `ProgramCache`, environment construction, and `LazyMap` evaluation must remain safe for concurrent use (`-race`-clean). CEL extension functions return `types.NewErr(...)` rather than panicking.
- **Formatting, lint, and vulnerability hygiene**: Keep all Go code `gofmt -s` clean, pass `golangci-lint` (`.golangci.yml`), `go mod tidy` with zero diff, and `govulncheck ./...` with zero reachable vulnerabilities.
- **Testing**: Write table-driven tests using `testify`, keep tests `-race`-clean, and maintain 70%+ coverage on new or changed code.

## Commits and PRs

- Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/).
- Every commit must include both DCO sign-off (`-s`) and a cryptographic signature (`-S`): `git commit -s -S`.
- Keep all code, comments, docs, and examples strictly public open-source content.
- Required pull request checks are `CI / DCO`, `CI / Lint`, and `CI / Test`.
- Follow `REVIEW.md` for code review criteria.
