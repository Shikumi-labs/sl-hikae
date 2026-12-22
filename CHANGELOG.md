# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.0] - 2026-12-21

### Added
- Go command-line tool with strict validation of the configuration file.
- Pinned Kopia binaries are embedded in Hikae and verified before use.
- Encrypted Kopia repositories on S3, with optional S3 Object Lock retention.
- Backups of file sources, with hooks that run around the capture.
- Consistent SQLite backups.
- Postgres backups that capture dumps and globals.
- Backups can be run on demand or on a schedule, with health alerts.
- Restore of file and SQLite snapshots, with verification of the restored data.
- Restore of Postgres snapshots into scratch databases.
- Restore of snapshots using the credentials from a recovery kit.
- Reports on source health and restore history.
- Packaged Hikae binaries, a sidecar and a Dockerfile.

### Fixed
- SQLite volume exclusions are now anchored, so they only match the intended paths.
- Restores to read-only targets and unavailable scratch database URLs are handled.

[Unreleased]: https://github.com/Shikumi-labs/sl-hikae/compare/1.0.0...HEAD
[1.0.0]: https://github.com/Shikumi-labs/sl-hikae/releases/tag/1.0.0
