# Contributing

## Getting Started

```bash
git clone https://github.com/thedavidweng/zenodo-cli.git
cd zenodo-cli
mise install  # install tools pinned in mise.toml
go build ./cmd/zenodo
go test ./...
```

Requires Go 1.26.4 or later.

## Development

```bash
# Run all gates: fmt, build, test, lint, workflow lint, conventions
mise run gate

# Individual tasks
mise run build
mise run test
mise run lint
mise run fmt
```

## Project Structure

```
cmd/zenodo/           Entry point
internal/
  cli/                Cobra commands
  zenodo/             Zenodo InvenioRDM API client
  config/             Configuration
  model/              Domain types
  output/             Rendering
  testutil/           Test helpers
docs/                 Documentation
```

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for detailed architecture.

## Code Style

- Standard Go formatting (`gofumpt`)
- Table-driven tests
- No CGO dependencies
- Errors wrapped with `fmt.Errorf("context: %w", err)`
- Tokens never printed in any output mode

## Testing

```bash
# All tests
go test ./...

# Specific package
go test ./internal/cli/

# With race detection
go test -race ./...

# With coverage
go test -coverprofile=coverage.out ./...
```

The fake Zenodo server (`internal/testutil/`) provides a complete mock for integration tests without hitting the real API.

## Pull Requests

1. Fork the repository
2. Create a feature branch
3. Write tests for new functionality
4. Ensure `mise run gate` passes
5. Submit a pull request

## License

By contributing, you agree that your contributions will be licensed under the [Apache License 2.0](LICENSE).
