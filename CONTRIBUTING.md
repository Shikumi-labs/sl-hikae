# Contributing

## Setup

You need Go (the version in `go.mod`) and network access to GitHub. The pinned Kopia executables are not stored in Git.
Generate them once in a fresh checkout; the command downloads each release archive and checks its SHA-256 before it
writes `internal/kopia/assets/*.gz`:

```sh
go generate ./internal/kopia
go build -o hikae ./cmd/hikae
```

Without the generated assets the code does not compile (`cannot embed directory assets`).

Some tests start Docker containers (two Postgres servers). They skip themselves when Docker is not available.

## Tests

CI runs these three on every pull request and on pushes to `main`, plus `golangci-lint` v2.16.0:

```sh
go generate ./internal/kopia
go test ./...
go vet ./...
```

The full test run takes a few minutes: most packages start real Kopia processes and a local S3 server (`minis3`).
Run `gofmt -l .` before you push; it must print nothing.

Rules from `openspec/config.yaml` that apply to code too:

- A source is never reported healthy without a passed restore test.
- Secrets never appear in the configuration file, logs, notifications, status output or process arguments.
- Do not write cryptography or a storage engine. Kopia does that.

## OpenSpec flow

Behaviour changes go through OpenSpec, in `openspec/changes/<id>/`:

1. Write `proposal.md` (with an explicit out-of-scope list), `design.md`, one `specs/<capability>/spec.md` per
   capability (each requirement needs a `#### Scenario:` with WHEN and THEN) and `tasks.md`.
   Every behaviour task in `tasks.md` ends with a test that proves its scenario.
2. Check the change: `openspec validate <id>`. List changes with `openspec list`.
3. Implement task by task. Tick a task in `tasks.md` only when its scenarios are proven by tests.
4. When every task is done, run `openspec archive <id> -y`. It moves the requirements into `openspec/specs/`.
   Read what it wrote: a change that replaces behaviour must say so with `MODIFIED` or `REMOVED` requirements.

Write all OpenSpec artifacts in English. The current change is `openspec/changes/add-hikae-core`.

## Layout

| Folder | Holds |
| --- | --- |
| `cmd/hikae` | The `hikae` program (sets the version, calls `internal/cli`) |
| `cmd/embed-kopia` | The tool behind `go generate`: downloads and checksums the pinned Kopia |
| `internal/cli` | Command line parsing and commands |
| `internal/config` | YAML loading, strict validation, defaults |
| `internal/repository` | `init`, recovery kit, opening the Kopia repository, Object Lock |
| `internal/kopia` | The embedded Kopia binary and the runner that executes it |
| `internal/source` | Capture of files, SQLite and Postgres, and the Postgres restore test |
| `internal/staging` | Private temporary directories and their removal |
| `internal/engine` | `run`, `daemon` and `verify`, notifications |
| `internal/verification` | Restore tests for files and SQLite |
| `internal/health` | Stored health state, status evaluation, restore records |
| `internal/app` | `restore` |
| `internal/runlock` | The lock that stops two runs on one state directory |
| `internal/redact` | Removal of secrets from diagnostics |
| `examples` | The local Compose stack |
| `openspec` | Specifications and changes |

## Adding a command

1. Add a `case` in `Run` in `internal/cli/cli.go` and a line in the `usage` text.
2. Write the handler in `internal/cli` (see `restore.go` for a full example). Return 2 for a usage error, 1 for a failure.
3. Test it in `internal/cli/cli_test.go`.
4. Describe it in [docs/tools.md](docs/tools.md).

## Adding a setting

1. Add the field with its `yaml` tag to the structs in `internal/config/config.go`.
2. Add the key to `allowedKeys`, or the file is rejected as an unknown key.
3. Add its default in `applyDefaults` and its rules in `validateConfig` or the validator it belongs to.
4. Test it in `internal/config/config_test.go`.
5. Document it in [docs/configuration.md](docs/configuration.md).

A setting that holds a secret takes a file or an environment variable name, never the value.

## Adding an adapter (a source type)

1. Add the type to `validateSource` in `internal/config/config.go`.
2. Write the capture in `internal/source`. Stage data in a private directory from `internal/staging`, snapshot it with
   `--description=<source name>`, and remove it afterwards, also when capture fails.
3. Call it from the `switch` in `engine.Run` (`internal/engine/run.go`).
4. Add the restore test: a case in `verification.RestoreLatest`, or in `verifySource` in the engine if it needs its own
   path as Postgres does. A type that cannot be tested must report `unverified`, never healthy.
5. Test capture and restore against real Kopia, and document the type in
   [docs/configuration.md](docs/configuration.md).
