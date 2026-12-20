# packaging Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: Single binary
Releases SHALL provide one `hikae` binary, written in Go, for Linux and macOS on amd64 and arm64, with the pinned kopia embedded and
checked before use. Postgres sources additionally need the Postgres client tools.

#### Scenario: Clean host
- **WHEN** the binary runs on a host without kopia
- **THEN** file and SQLite backups and restores work

### Requirement: Docker sidecar
A sidecar image SHALL include the Postgres client tools, run `hikae daemon` without the Docker socket, and expose its
health status as the container health check.

#### Scenario: Compose stack
- **WHEN** the example compose stack starts with a SQLite volume and a Postgres service
- **THEN** one run backs up and restore-tests both
