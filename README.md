# Hikae

Hikae is a Go backup runner for small self-hosted stacks. It uses Kopia for encrypted, incremental snapshots and runs
restore checks from an empty cache. The repository contains the standard Kopia format and can also be opened with the
pinned Kopia release.

## Sources

Hikae can capture:

- Files and directories, with Kopia exclude patterns.
- Named Docker volumes through their mounted path. It does not need the Docker socket. When a configured SQLite source
  is inside a volume source, Hikae excludes that database and its `-wal` and `-shm` files from the volume snapshot.
- SQLite databases through SQLite's online backup API. Hikae checks the staged copy with `PRAGMA integrity_check`
  before uploading it. Optional verification queries run against the restored copy and enforce their minimum row count.
- Postgres databases with `pg_dump` and a companion globals dump. Restore tests load only the database dump into a
  temporary database on a separate scratch server; they do not apply the globals dump to that server. Configure the
  scratch URL on a different host or port from the source.

Before and after hooks are supported for sources. A failed capture marks that source as failing. Other sources still
run. Staging data is stored in private temporary directories and removed after the run.

## Configuration

```yaml
repository:
  s3:
    bucket: team-backups
    region: ca-central-1
    prefix: app1/
    # endpoint: http://minio:9000  # optional S3-compatible endpoint
  password_file: /etc/hikae/repository-password
  # object_lock: { mode: compliance, period: 30d }

sources:
  - name: tasks
    type: sqlite
    path: /data/tasks.sqlite
  - name: uploads
    type: directory
    path: /data/uploads
    exclude: ["*.tmp"]
  - name: app-db
    type: postgres
    url_file: /etc/hikae/app-db.url
    verify:
      scratch_url_file: /etc/hikae/scratch-db.url
      queries:
        - name: tasks-present
          sql: SELECT id FROM tasks
          min_rows: 1

schedule:
  backup: daily
  verify: monthly
retention: { daily: 7, weekly: 4, monthly: 12 }
notify:
  webhook_url_file: /etc/hikae/webhook.url
  # ping_url_file: /etc/hikae/ping.url
```

Only `repository` and `sources` are required; backup and restore-test schedules default to daily and monthly. Secret
values belong in files or environment variables. S3 credentials use the standard AWS credential chain. Do not put
passwords or URLs containing credentials directly in the YAML file.

Check the file before doing work:

```sh
hikae check --config /etc/hikae/hikae.yaml
```

`hikae init` creates the encrypted repository, displays the recovery kit and waits for `SAVED` confirmation. Store
the recovery kit away from the Hikae host before confirming. Initialization refuses to replace an existing repository.
Backups remain disabled until confirmation.

## Running

```sh
hikae run --config /etc/hikae/hikae.yaml
hikae verify --config /etc/hikae/hikae.yaml
hikae daemon --config /etc/hikae/hikae.yaml
hikae restore tasks --to ./restored --config /etc/hikae/hikae.yaml
hikae status --config /etc/hikae/hikae.yaml
hikae status --json --config /etc/hikae/hikae.yaml
hikae status --history --config /etc/hikae/hikae.yaml
```

`run` backs up all configured sources and runs restore checks when due. `verify` runs the restore checks immediately.
`daemon` runs once at startup and then follows the backup schedule. A local lock stored in the state directory
prevents overlapping operations that use that state, regardless of `TMPDIR`. Restore-test records are written to
private local state and snapshotted into the encrypted repository. Webhook delivery failures are logged without
changing backup results. The optional ping URL receives a GET request when every source backup succeeds. It still
pings when a due restore test fails, and `run` reports that verification failure separately.

`restore <source> --to <dir>` restores the latest snapshot into a new or empty directory. Use `--snapshot ID` to choose
a snapshot, and `--password-file FILE` when the recovery key is not configured in the YAML or local state. Restore
refuses nonempty targets and the configured live source path. On a new machine, provide the recovery key and S3
credentials; Hikae connects to the standard Kopia repository without storing the S3 credentials.

`status` reports `failing`, `stale`, `unverified` or `healthy`, using the worst status across sources. A source with no
backup history starts as `unverified`; it is not called stale before it has had a chance to run. The command exits zero
only when all sources are healthy. `--history` prints the recorded restore tests as JSON.

## Docker sidecar

The sidecar image includes the Postgres client tools, runs as UID 70 and has a health check based on `hikae status`.
It has no Docker socket mount. Its entrypoint copies mounted secret files to a private runtime directory and sets
owner `70:70` and mode `0400`; the state directory is owned by `70:70` with mode `0700`.

See [examples/README.md](examples/README.md) for a local Compose stack with LocalStack S3, SQLite, source Postgres and a
separate Postgres scratch server. It requires secret files supplied outside the repository.
Use `docker compose exec --user 70:70 ...` for commands in the sidecar. The example sets `HIKAE_REQUIRED_UID=70`, so
Hikae refuses commands started as root; the lock also refuses root when the state directory belongs to UID 70.

## Build from source

The pinned Kopia binaries are generated into `internal/kopia/assets` and are not stored in Git. Generate them before
building or testing a clean checkout:

```sh
go generate ./internal/kopia
go build ./cmd/hikae
go test ./...
```

## Releases

Tagged releases publish binaries for Linux and macOS on amd64 and arm64, with the pinned Kopia executables embedded
and checksum-verified before use. The release workflow also publishes the sidecar image to GHCR. Postgres backups and
restore tests need the Postgres client tools; the sidecar image includes them.

## Security notes

Hikae encrypts data on the host before upload. The host can read its backups because it restores them for verification.
Without Object Lock, someone who takes over the Hikae host can delete the backups. Object Lock can reduce that risk
when the bucket is created with Object Lock enabled and the configured period covers Kopia maintenance. Keep the
recovery kit and repository password separate from the backup host.

## Should you use something else?

- **Only Postgres or MySQL, with a web UI:** [Databasus](https://databasus.com) provides scheduled restore
  verification for PostgreSQL.
- **Docker hosts managed from a web UI:** [Dockstash](https://github.com/SelmiAbderrahim/dockstash) offers restore
  drills on top of restic.
- **Files only, or scripted database restore checks:** [kopia](https://kopia.io),
  [resticprofile](https://creativeprojects.github.io/resticprofile/) or
  [borgmatic](https://torsion.org/borgmatic/) are established options.

Hikae is for teams that want one small configuration file and one binary to back up and restore-test SQLite, Postgres
and volumes together.
