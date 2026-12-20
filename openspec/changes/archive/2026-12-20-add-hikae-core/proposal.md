## Why
Small teams run backup jobs and assume they work. Backups fail silently, database files copied raw are corrupt, and
the first restore happens during an incident. The first intended users are dev-team-mcp, Kioku and Shirube.

Mature tools already solve encryption, deduplication and upload. What we did not find is one small tool that snapshots
SQLite, Postgres and Docker volumes, then proves each one restores. See `design.md` for the comparison: the gap is
real but narrow.

## What Changes
- A Go binary, `hikae`, that drives a pinned kopia to store client-side encrypted, incremental backups in S3-compatible
  storage.
- Sources: files and directories, SQLite (online backup), Postgres (`pg_dump`), Docker volumes.
- One YAML file for sources, schedule, retention, Object Lock and notifications.
- Scheduled restore tests from the remote repository into a temporary location, including opening each database.
- A health status (healthy, unverified, stale, failing) with a record of each restore test.
- Restore commands and a recovery kit that work on a new machine.
- A Docker sidecar image.

## Capabilities

### New Capabilities
- `configuration`: the single configuration file and how secrets are referenced.
- `backup-sources`: consistent capture of each source type.
- `encrypted-repository`: kopia repository, encryption, incremental upload, retention and Object Lock.
- `restore-verification`: scheduled restore tests and their records.
- `health-and-alerts`: health status, scheduling and notifications.
- `restore-and-recovery`: restoring data, including onto a new machine.
- `packaging`: the binary and the sidecar image.

### Modified Capabilities
None.

## Out of Scope
- New cryptography or a new storage engine.
- A web UI, a central server or multi-host management.
- MySQL, MongoDB, FalkorDB and other databases; point-in-time recovery.
- More than one repository per configuration file; destinations other than S3-compatible storage.
- Windows.
- Creating buckets or IAM resources.
- Migrating dev-team-mcp. That is a change in its own repository.

## Impact
New repository content only. dev-team-mcp has an unbuilt change, `add-encrypted-s3-backup`, that overlaps with this
one and makes different security choices (see `design.md`). That change goes ahead for now; dev-team-mcp moves to Hikae only once Hikae is proven.
