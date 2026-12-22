# Contributing to celexp

Thank you for your interest in contributing!

## Development

### Prerequisites

- Go 1.27.5+
- [scafctl](https://github.com/oakwood-commons/scafctl)
- `golangci-lint` (v2.15.0+)

### Building

~~~bash
scafctl run action build
~~~

### Testing

~~~bash
scafctl run action test
~~~

### Full CI Pipeline

~~~bash
scafctl run action ci
~~~

### Linting

~~~bash
scafctl run action lint
~~~

### Formatting

~~~bash
scafctl run action fmt
scafctl run action format-check
~~~

### Validating `actions.yaml`

~~~bash
scafctl validate -f actions.yaml
~~~

## Commits

Use [conventional commits](https://www.conventionalcommits.org/en/v1.0.0/#specification).
All commits must be signed (`-S`) and include DCO sign-off (`-s`).

~~~bash
git commit -s -S -m "feat: add new feature"
~~~

### Commit Types

- `feat`: New feature
- `fix`: Bug fix
- `docs`: Documentation changes
- `test`: Adding or updating tests
- `refactor`: Code refactoring
- `perf`: Performance improvements
- `chore`: Maintenance tasks
- `ci`: CI/CD changes

## Pull Requests

1. Fork the repository
2. Create a feature branch from `main`
3. Make your changes
4. Ensure all checks pass: `scafctl run action ci`
5. Submit a pull request

## Response Times

- **Issue triage**: 1-2 weeks
- **Pull request review**: 2 weeks
- **Security reports**: 48 hours

## Benchmarks

When adding performance-sensitive code, include benchmarks:

~~~go
func BenchmarkMyFunction(b *testing.B) {
    for b.Loop() {
        MyFunction()
    }
    b.ReportAllocs()
}
~~~

Run benchmarks with:

~~~bash
scafctl run action bench
~~~

## Coordination with scafctl

This package is used by [scafctl](https://github.com/oakwood-commons/scafctl) as its CEL expression engine.
Breaking changes to the public API should be coordinated with the scafctl repository.

## License

By contributing, you agree that your contributions will be licensed under the
Apache License 2.0.
