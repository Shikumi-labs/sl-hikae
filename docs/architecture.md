Checked against commit 457e1e2.

# Architecture

The code wins over this page: if they disagree, the code is right.

## What it is

Hikae is a Go program that drives a pinned Kopia to keep encrypted, incremental backups of small self-hosted stacks in
S3-compatible storage. Its added value is capturing SQLite, Postgres and volumes consistently, and proving each backup by
restoring it from the remote repository. It does not implement encryption or storage itself.

## The pieces

| Piece | Role |
| --- | --- |
| `internal/cli` | Parses commands and flags, picks the state directory, wires signals, and returns exit codes. |
| `internal/config` | Loads the YAML with strict key checking, applies defaults, and validates rules across fields. |
| `internal/kopia` | Holds the embedded Kopia executables, extracts the one for the platform after a SHA-256 check, and runs it with an isolated environment. |
| `internal/repository` | Creates the repository (`init`), shows the recovery kit, opens or connects to it, and keeps S3 keys out of Kopia's saved configuration. |
| `internal/source` | Captures files, directories and volumes (one Kopia snapshot each), SQLite (online backup API) and Postgres (`pg_dump`, `pg_dumpall --globals-only`). Also runs the Postgres restore test. |
| `internal/staging` | Creates private directories for plaintext copies and removes them. |
| `internal/verification` | Restore-tests files, volumes and SQLite from an empty cache. |
| `internal/engine` | Orchestrates `run`, `daemon` and `verify`, records results, and sends notifications. |
| `internal/health` | Stores per-source state and the restore history, and computes the four statuses. |
| `internal/app` | Implements `restore`, including recovery on a new machine. |
| `internal/runlock` | An exclusive lock file in the state directory. |
| `internal/redact` | Removes the repository password and URL credentials from diagnostics. |

Kopia runs as a subprocess of the `hikae` binary. Hikae uses its command line, not its Go packages.

## Access

There is no server and no authentication: whoever can run the binary as the state directory's owner has full access.
Storage credentials come from the AWS credential chain, and the repository password from a file, an environment variable
or the state directory. See [../SECURITY.md](../SECURITY.md).

## Main flows

**Run.** `Run` rejects a scratch URL that names its source server, takes the lock, removes leftovers of interrupted
tests, and requires the recovery kit to be confirmed. It opens the repository, then captures each source; a failure
in one is recorded and the rest continue. For each source that backed up, it runs a restore test if one is due. It then
saves `health.json`, snapshots that file into the repository under the description `hikae-restore-history`, sends
notifications for status changes, and pings if every backup succeeded.

**Restore test.** The latest snapshot of the source is restored with an empty temporary Kopia cache into a temporary
directory, so only data read back from storage can pass.
- Files and volumes must match the snapshot's file count, byte size and symlink count.
- SQLite must pass `PRAGMA integrity_check` and the configured queries.
- Postgres is loaded with `pg_restore` into a temporary database on the scratch server, then queried, then dropped.
- A source with no usable scratch server is `unverified`, never healthy.

**Init and recovery.** `init` creates the repository, sets retention and Object Lock settings, prints the recovery kit
and records the confirmation. `restore` connects to the repository, which also works from an empty state directory
given the password, and installs the snapshot into an empty target without overwriting.

## Data and state

- **Remote:** the Kopia repository in S3: encrypted snapshots, one description per source, and the restore history.
- **State directory (local):** the Kopia config, cache and logs and its extracted binary (`kopia/`); `health.json` with
  per-source state and history; `run.lock`; the generated repository password and the recovery-kit markers; and
  temporary plaintext during runs, always removed.
- Health state is local; the repository is the durable record of snapshots and of restore history.

## Known limits

- One repository per configuration, S3-compatible storage only, Linux and macOS only.
- Only Postgres, SQLite, files, directories and volumes. No MySQL, MongoDB or point-in-time recovery.
- The Postgres restore test needs a scratch server that the operator provides.
- The lock covers one state directory, not a repository. Two different state directories on one machine do not exclude each
  other.
- The recovery kit shows the bucket and prefix but not the endpoint or region.
- A configuration must load to restore, so the secret files it names must exist on the new machine.
- `status` reads local state only. It does not check storage.
- Without Object Lock, a host takeover can delete the backups.

## Unbuilt work

The specification is in `openspec/changes/add-hikae-core` and has not been archived into `openspec/specs/`. Its
`tasks.md` still lists task 4.4 (Docker volumes and SQLite exclusion) as open, although the exclusion code and its tests
exist. The operator's decisions about license and migration of dev-team-mcp are in that change's `design.md`.
