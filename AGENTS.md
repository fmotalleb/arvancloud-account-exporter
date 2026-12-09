# Repository Guidelines

## Project Structure

This Prometheus exporter is a single Go `main` package at the repository root.
`main.go` handles CLI and HTTP setup, `config.go` loads account settings, and
`exporter.go` serves scrapes. `catalog.go` defines collector sections, `api.go`
handles ArvanCloud requests, and `collection.go` coordinates collection. Product
logic lives in files such as `services.go`, `measurements.go`, and `wallet.go`.
Tests and HTTP fixtures are in `main_test.go`. Example configurations live at
the root, and GitHub Actions workflows live in `.github/workflows/`.

## Build and Development

Use the Go version in `go.mod`. Run `make help` to list targets.

- `make build` builds a local snapshot with GoReleaser and writes it to `dist/`.
- Copy `arvancloud.example.yml` to `arvancloud.yml` and configure an account.
  Run `make run`, then check `curl -fsS http://localhost:9817/metrics`.
- `make lint` runs the configured `golangci-lint` checks and applies fixes.
- `make precommit` runs the build, tests, lint, and vulnerability check.
  Use `SKIP_DOCKER=1 make precommit` to skip Docker-based Markdown linting.
  `make ci` also checks that the working tree is clean.

## Coding Style

Indent Go code with tabs and use the `gofumpt` and `goimports` formatters
configured in `.golangci.yml`. Keep collector IDs dotted (`iaas.quota`) and
metric names in `arvancloud_`-prefixed snake case. Keep collectors opt-in.
Update the README and example YAML when configuration or collector behavior changes.

## Testing

Use Go's `testing` package with `TestBehavior` functions in `*_test.go` files.
Reuse `scrapeFixture` and its fake HTTP transport to test scrape behavior without
live credentials. Run `go test ./...` for a quick check or `make test` for race
detection by default and the `coverage.out` and `coverage.html` reports. CI uploads
coverage to Codecov.

## Commits and Pull Requests

Use a short imperative subject. Recent commits use prefixes such as `ci:`,
`fix:`, and `docs:`. Commit your changes before reporting completion. In pull
requests, summarize the behavior change, list the checks run, and link the issue
when available. Include an example metric or configuration for collector changes.
Keep credentials in a local config or a mounted `api_key_file` and out of Git.
