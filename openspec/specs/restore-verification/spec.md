# restore-verification Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: Scheduled restore tests
For every source, Hikae SHALL restore the latest snapshot into a new temporary location on the configured schedule,
reading data from the remote repository with an empty cache. `hikae verify` SHALL run the same test on demand.

#### Scenario: Object missing in storage
- **WHEN** a data object is removed from the bucket and a test runs
- **THEN** the test fails, even though the last backup succeeded

### Requirement: Restored data is checked by type
Files SHALL match the snapshot's file count and sizes, with content hashes verified by the engine. SQLite SHALL open
and pass `PRAGMA integrity_check`. A Postgres dump SHALL load into a new database on the scratch server with no errors.
A source MAY declare queries with a minimum result, which SHALL all be met.

#### Scenario: Empty database restored
- **WHEN** a source requires at least one row in `tasks` and the restored table is empty
- **THEN** the test fails and names the query

### Requirement: A test never touches live data
Restores SHALL go only to a temporary location or a database Hikae created for the test, and both SHALL be removed
afterwards, pass or fail. A scratch server with the same host and port as the source SHALL be rejected.

#### Scenario: Scratch points at production
- **WHEN** the scratch URL names the source server
- **THEN** the configuration is rejected

### Requirement: A test that cannot run is not a pass
Missing disk space, a missing scratch server or an interrupted test SHALL leave the source unverified or failing, with
the reason.

#### Scenario: No scratch server
- **WHEN** a Postgres source has no scratch server
- **THEN** it is reported unverified, never healthy

### Requirement: Restore proof
Each test SHALL record the time, source, snapshot, checks and result, and SHALL store the record in the repository.

#### Scenario: Monthly proof
- **WHEN** the operator runs `hikae status --history`
- **THEN** the past restore tests and their results are listed
