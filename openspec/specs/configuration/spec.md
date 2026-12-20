# configuration Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: One configuration file
Hikae SHALL read repository, sources, schedule, retention and notifications from one YAML file. Only `repository` and
`sources` SHALL be required; backups SHALL default to daily and restore tests to monthly.

#### Scenario: Minimal file
- **WHEN** the file names only a repository and one source
- **THEN** that source is backed up daily and restore-tested monthly

### Requirement: Invalid configuration is rejected before any work
Unknown keys, duplicate source names, missing paths and contradictory settings SHALL be errors. `hikae check` SHALL
report them without changing anything.

#### Scenario: Misspelled key
- **WHEN** the file contains `retenton`
- **THEN** `hikae check` exits non-zero, names the key and the line, and no backup runs

### Requirement: Secrets are referenced, never inlined
The repository password, database URLs and webhook URLs SHALL come from a file or an environment variable, and S3
credentials from the standard AWS chain. Secrets SHALL NOT appear in logs, status, notifications or process arguments.

#### Scenario: Inline password
- **WHEN** the file contains a literal repository password
- **THEN** the configuration is rejected

#### Scenario: Failed dump
- **WHEN** `pg_dump` fails for a source with a password in its URL
- **THEN** no output of Hikae contains the password
