# Hikae

Verified, encrypted backups for small self-hosted stacks.

> **Status: specification only. There is no code yet.** Everything below describes the planned behaviour.
> The specification is in [openspec/changes/add-hikae-core](openspec/changes/add-hikae-core/proposal.md).

A backup job that ran is not proof that you can restore. Hikae backs up your data, then restores it on a schedule
into a temporary place, checks that it is usable, and tells you plainly whether your backups are healthy.

## What it will do

- Back up files, directories, SQLite databases, Postgres databases and Docker volumes to S3-compatible storage.
- Snapshot SQLite with the online backup API, never as a raw file copy.
- Encrypt on your machine. The storage provider sees only ciphertext.
- Upload only what changed, with retention rules and optional S3 Object Lock.
- Restore every source monthly from the storage, and open the databases it restored.
- Notify you when a backup or a restore test fails.
- Ship as one Go binary and as a Docker sidecar.

Hikae writes no cryptography and no storage engine: [kopia](https://kopia.io) does both.

## Planned use

```yaml
# hikae.yaml
repository:
  s3: { bucket: team-backups, region: ca-central-1, prefix: app1/ }
  password_file: /etc/hikae/password
  object_lock: { mode: compliance, period: 30d }   # optional

sources:
  - { name: tasks, type: sqlite, path: /data/tasks.sqlite }
  - { name: uploads, type: directory, path: /data/uploads }
  - name: app-db
    type: postgres
    url_file: /etc/hikae/app-db.url
    verify: { scratch_url_file: /etc/hikae/scratch.url }

schedule: { backup: daily, verify: monthly }
retention: { daily: 7, weekly: 4, monthly: 12 }
notify: { webhook_url_file: /etc/hikae/webhook.url }
```

```sh
hikae init      # create the encrypted repository and print the recovery kit
hikae run       # back up, and verify when a restore test is due
hikae status    # healthy, unverified, stale or failing
hikae restore tasks --to ./restored
```

S3 credentials come from the standard AWS environment variables or credential files, never from `hikae.yaml`.

## Health status

| Status | Meaning |
| --- | --- |
| healthy | Every source has a recent backup and a recent restore test that passed |
| unverified | Backups exist, but at least one source has never passed a restore test |
| stale | A backup or restore test is overdue |
| failing | The last backup or restore test of a source failed |

## Keep the recovery kit

`hikae init` prints the repository password and location **once**. Store them away from the server, for example in a
password manager and on paper. If the password is lost, the backups cannot be read by anyone.

## Security limits

The server that runs Hikae can read its own backups, because it has to restore them to test them. Without Object
Lock, someone who takes over that server can also delete them. Turn Object Lock on when this matters, and give the
server credentials that cannot remove object versions. Object Lock must be enabled when the bucket is created.

## Should you use something else?

Checked on 2026-12-19:

- **Only Postgres or MySQL, and a web UI is welcome:** [Databasus](https://databasus.com) already runs scheduled
  restore verification for PostgreSQL.
- **Docker hosts managed from a web UI:** [Dockstash](https://github.com/SelmiAbderrahim/dockstash) offers restore
  drills on top of restic. It is young.
- **Files only, or you are happy to script the restore test:** [kopia](https://kopia.io),
  [resticprofile](https://creativeprojects.github.io/resticprofile/) or
  [borgmatic](https://torsion.org/borgmatic/) are mature.

Hikae is for a team that wants one small file, one binary, and SQLite, Postgres and volumes restore-tested together.
The full comparison is in [design.md](openspec/changes/add-hikae-core/design.md).
