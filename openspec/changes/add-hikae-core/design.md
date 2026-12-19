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

## Decisions
These are proposed, not yet approved by the operator, except where marked decided.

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
- Build, or assemble the existing tools? Decided 2026-12-19: trial first (task 1.1), then decide (task 1.2).
- What do Kioku and Shirube store? Their repositories are empty on this machine. A graph database such as FalkorDB
  is out of scope here.
- Licence of this project.
