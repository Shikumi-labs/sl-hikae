# backup-sources Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: Files and directories
Hikae SHALL back up a file or directory, with optional exclude patterns. A path that cannot be read SHALL fail the
source; it SHALL NOT produce a partial backup reported as good.

#### Scenario: Unreadable file
- **WHEN** one file in a source cannot be read
- **THEN** the source is reported failing and names the file

### Requirement: Consistent SQLite snapshots
Hikae SHALL copy a SQLite database with the online backup API and SHALL run `PRAGMA integrity_check` on the copy
before upload. It SHALL NOT upload the live database file.

#### Scenario: Backup during writes
- **WHEN** a WAL-mode database is backed up while another process writes to it
- **THEN** the restored database passes the integrity check

#### Scenario: Corrupt database
- **WHEN** the copy fails the integrity check
- **THEN** the source fails and the previous good snapshot stays the latest

### Requirement: Postgres dumps
Hikae SHALL back up a Postgres database with `pg_dump` and the server's global objects. A dump that exits non-zero
SHALL NOT be stored as a successful snapshot.

#### Scenario: Server unreachable
- **WHEN** the server cannot be reached
- **THEN** the source fails and other sources are still backed up

### Requirement: Docker volumes
Hikae SHALL back up a named volume from its mount in the sidecar or its mountpoint on a Linux host, without needing
the Docker socket. A SQLite database that is its own source SHALL be excluded, with its `-wal` and `-shm` files, from
a volume source that contains it.

#### Scenario: Volume not mounted
- **WHEN** a volume source's path does not exist
- **THEN** the source fails and no empty snapshot is stored

### Requirement: Hooks
A source MAY declare a command to run before and after capture. A failed pre-command SHALL fail the source. The
post-command SHALL run even when capture fails.

#### Scenario: Capture fails after quiescing
- **WHEN** the pre-command succeeds and capture fails
- **THEN** the post-command still runs

### Requirement: No plaintext left behind
Staging copies and dumps SHALL be readable only by the Hikae user and removed after each run, including failed runs.

#### Scenario: Interrupted run
- **WHEN** a run is killed during a dump and Hikae starts again
- **THEN** the leftover staging file is removed
