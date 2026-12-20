## Context
The brief asks for encrypted, verified backups for small self-hosted stacks, built as a thin layer over existing tools,
and asks to confirm first that existing tools do not already cover the need.

## Prior art (read on 2026-12-19)
Based on each project's public pages. Nothing was installed or run, so "not found" means not found on the pages read.

| Tool | What it covers | What is missing for this brief |
| --- | --- | --- |
| [kopia](https://kopia.io/docs/advanced/consistency/) | Encryption, dedup, S3, native Object Lock, sampled file verification | No database sources; verification is not a restore test |
| restic with [resticprofile](https://creativeprojects.github.io/resticprofile/) or [Backrest](https://github.com/garethgeorge/backrest) | Scheduling, hooks, notifications; Backrest has a UI | Databases only through hooks; no restore test found |
| [borgmatic](https://torsion.org/borgmatic/reference/configuration/consistency-checks/) | SQLite and Postgres hooks, consistency checks | `extract` is a dry run, `spot` compares with the source; neither opens a database. Borg is not S3-first |
| [Databasus](https://github.com/databasus/databasus) | Real restore into a throwaway container, S3, encryption, Object Lock | A service with its own UI and database; restore verification is documented for PostgreSQL; volumes not stated |
| [Dockstash](https://github.com/SelmiAbderrahim/dockstash) | restic, SQLite, Postgres, volumes, restore drills, alerts | Five-container stack; drills are file diffs; no S3 backend or Object Lock stated; 30 stars, 2 commits; AGPL-3.0 |
| [backup-restore-tester](https://github.com/heetdalsania/restore-drill) | Scheduled restore tests of restic, Borg or Kopia backups, loads SQLite and Postgres | Verification only; version 0.1 beta |

**Verdict: build, narrowly.** No tool read covers consistent capture and restore proof for SQLite, Postgres and volumes
from one small file and one binary. The cheaper alternative is resticprofile or kopia policies plus
backup-restore-tester plus a SQLite pre-backup script. It is worth one day of trial (task 1.1) before writing code,
because it could make this change unnecessary.

### Trial result (2026-12-19)

I made a tracked-file copy of the local `dev-team-mcp` checkout with `git archive HEAD`: 751 files and 3.6 MB. Its
live `data/tasks.sqlite` was not present on this machine, so this trial covers the application files only, not the
service's current task data.

I downloaded Kopia v0.23.1 for macOS arm64 into a temporary directory and verified the release asset's SHA-256
(`19e6ed637221f4dfd46a46e978ec4c509c386b522d746db2cd6762b217478111`). I created a local filesystem repository,
set a per-source 24-hour snapshot interval with daily/weekly/monthly retention of 7/4/12, and made a snapshot.
The [backup-restore-tester](https://github.com/heetdalsania/backup-restore-tester) demo produced its expected pass for
a valid archive and failures for a truncated archive and an empty SQLite database. Against the Kopia snapshot, its
restore completed in 3.2 seconds and restored all 751 files (3.6 MB). Freshness, README presence, minimum file count,
and 100 sampled SHA-256 manifest checks passed.

This demonstrates that Kopia policies and backup-restore-tester can be assembled for file snapshots. The trial used
a local repository and a warm cache; it did not test a remote empty-cache restore, a live SQLite or Postgres source,
Object Lock, or a real schedule firing. The tools also keep separate configuration and status, so the trial does not
cover the brief's single-file configuration or unified health report. The operator explained that Kioku (shared,
self-hosted long-term memory for AI agents over MCP) and Shirube (a Git-native issue/spec tracker with an MCP
interface) are examples of self-hosted applications Hikae may serve, not integrations required by this change.

## Decisions
These are proposed, not yet approved by the operator, except where marked decided.

- **Build or assemble:** Build Hikae as a thin layer for self-hosted applications. Decided by the operator (2026-12-19).
- **Backup engine:** Kopia. Decided by the operator (2026-12-19), including its S3 Object Lock support.
- **Licence:** Leave Hikae unlicensed for now. Decided by the operator (2026-12-19); no licence file is added.

- **Language: Go.** Decided by the operator (2026-12-19). It gives one binary for Linux and macOS with kopia embedded.
- **Engine: kopia, run as a subprocess.** It has native S3 Object Lock with
  [lock extension](https://kopia.io/docs/advanced/ransomware-protection/), which the brief needs. restic is as mature,
  but relies on bucket default retention, which its own tooling does not manage. kopia's Go packages are not used:
  the command line is the more stable surface. age or libsodium directly would mean building a storage engine.
- **One file to install.** The pinned kopia binary is embedded in `hikae` with `go:embed` and extracted to the state
  directory after a checksum check. The cost is a larger binary and a Hikae release for each kopia update.
- **SQLite:** the online backup API through a pure Go driver, into a private staging directory with a stable path, so
  that dedup still works. The plaintext copy is removed after upload.
- **Postgres:** `pg_dump --format=custom --compress=0` (kopia compresses; compressed dumps defeat dedup) and
  `pg_dumpall --globals-only` for roles.
- **Docker volumes:** mounted into the sidecar, or read from the volume mountpoint on a Linux host. No Docker socket,
  so containers are not stopped. Data that needs a quiet writer needs a database source or a hook.
- **Postgres restore test:** against a scratch server the operator provides (for example a small compose service).
  Bundling a Postgres server, or giving Hikae the Docker socket, was rejected.
- **Tests read from storage.** A restore test uses an empty cache, so a local copy cannot make it pass.
- **State** is local JSON files. The repository stays the source of truth and is readable with plain kopia.

## Difference from dev-team-mcp `add-encrypted-s3-backup`
That change uses `age` with a private key that is never on the server, and a role that can only add objects. Hikae
cannot keep those two properties: kopia must read the repository to deduplicate and to test restores. A stolen server
can therefore read past backups, and can delete them unless Object Lock is on. That change also chose no Object Lock.
Decided by the operator (2026-12-19): dev-team-mcp keeps the `age` design for now and moves to Hikae only once Hikae is
built and proven.

## Risks
- A lost repository password loses every backup. Mitigation: the recovery kit, and `init` requires confirmation.
- A scratch restore needs disk space equal to the source. Mitigation: check first and report it, never skip silently.
- Object Lock makes pruned data billable until the lock ends, and compliance mode cannot be undone.
- SQLite in WAL mode needs write access to the `-shm` file, so its volume cannot be mounted read-only.
- `pg_dump` must be at least as new as the server. The image pins supported major versions.

## Open questions
- None.
