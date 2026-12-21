# Configuration

Hikae reads one YAML file (default `hikae.yaml`, or `--config FILE`). Unknown keys, duplicate keys, a second YAML
document, duplicate source names and missing secret files are errors, reported with their line. `hikae check` reports
them without changing anything. Only `repository` and `sources` are required.

```yaml
repository:
  s3:
    bucket: team-backups
    region: ca-central-1
    prefix: app1/
    endpoint: http://minio:9000
  password_file: /etc/hikae/repository-password
  object_lock: { mode: compliance, period: 30d }
sources:
  - name: app-db
    type: postgres
    url_file: /etc/hikae/app-db.url
    verify:
      scratch_url_file: /etc/hikae/scratch-db.url
      queries:
        - { name: tasks-present, sql: "SELECT id FROM tasks", min_rows: 1 }
schedule: { backup: daily, verify: monthly }
retention: { daily: 7, weekly: 4, monthly: 12 }
notify:
  webhook_url_file: /etc/hikae/webhook.url
  ping_url_env: HIKAE_PING_URL
```

## `repository`

| Key | Meaning |
| --- | --- |
| `s3.bucket` | Required. The bucket. |
| `s3.region` | Optional region. |
| `s3.prefix` | Optional key prefix, for example `app1/`. |
| `s3.endpoint` | Optional S3-compatible endpoint, `http(s)://host[:port]` with no credentials and no path. `http` turns TLS off. |
| `password_file` | File holding the repository password. Set at most one of `password_file` and `password_env`. |
| `password_env` | Name of an environment variable holding the password. |
| `object_lock.mode` | `governance` or `compliance`. |
| `object_lock.period` | Lock period, at least 48 hours, such as `30d`. `init` fails if the bucket lacks Object Lock. |

With neither password key, `hikae init` generates a password and keeps it in the state directory. S3 credentials are never
in the file: they come from the standard AWS credential chain (environment, shared profile, role).

## `sources`

A list; at least one. Every source has:

| Key | Meaning |
| --- | --- |
| `name` | Required, unique, 1 to 64 characters of `A-Za-z0-9_-`. `hikae-restore-history` is reserved. |
| `type` | `file`, `directory`, `volume`, `sqlite` or `postgres`. |
| `path` | For all types except `postgres`. A file, a directory, a volume's mount path, or a SQLite file. |
| `exclude` | Kopia ignore patterns, for `file`, `directory` and `volume`. Not for `sqlite` or `postgres`. |
| `url_file`, `url_env` | For `postgres` only: exactly one. The URL `postgres://user:password@host:port/database`. Only `sslmode`, `application_name`, `connect_timeout` and `target_session_attrs` are accepted as URL options. |
| `before`, `after` | A command and its arguments, as a list, run without a shell. A failed `before` fails the source; `after` runs even when capture fails. |
| `verify` | Restore test settings, below. |

A `volume` source leaves out any `sqlite` source inside it, with its `-wal` and `-shm` files. Back such a database up
as its own source.

### `verify`

| Key | Meaning |
| --- | --- |
| `scratch_url_file`, `scratch_url_env` | `postgres` only; at most one. A Postgres server where restore tests create and drop a temporary database. It must differ from the source server in host or port. Without it the source is `unverified`. The role needs permission to create databases. |
| `queries` | A list of `name`, `sql` and `min_rows` (at least 1). Each query runs on the restored SQLite or Postgres copy and must return at least `min_rows` rows. A failure names the query. Ignored for other types. |

## `schedule`

| Key | Default | Meaning |
| --- | --- | --- |
| `backup` | `daily` | How often the daemon runs, and the basis of `stale`. |
| `verify` | `monthly` | How often each source is restore-tested. |

Values are `daily`, `weekly`, `monthly` (30 days), a number of days or weeks such as `3d` or `2w`, or a Go duration such
as `12h`.

## `retention`

`daily` 7, `weekly` 4, `monthly` 12 by default (0 means the default; negative is an error). The latest snapshot of every
source is always kept.

## `notify`

| Key | Meaning |
| --- | --- |
| `webhook_url_file`, `webhook_url_env` | At most one. Receives a POST with a JSON record when a source fails, becomes stale, or recovers from failing or stale, and after each restore test. |
| `ping_url_file`, `ping_url_env` | At most one. Receives a GET after a run in which every backup succeeded, even if a restore test failed. |

The webhook record has `at`, `source`, `snapshot`, `checks`, `result` and `reason`, with no secrets. A failed
notification is logged and never changes a backup's result.

## Environment variables

| Variable | Meaning |
| --- | --- |
| `HIKAE_REQUIRED_UID` | If set, commands refuse to run as any other user ID. |
| `AWS_*` | The standard AWS credential and region variables. |

## State directory

Set with `--state-dir`. It holds the Kopia state, the extracted Kopia binary, `health.json`, `run.lock`, the generated
repository password if any, and temporary data during runs. Keep it private (mode `0700`).
