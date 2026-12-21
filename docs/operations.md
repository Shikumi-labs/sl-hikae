# Operations

Hikae runs either as a single binary on the host, or as the sidecar container in `Dockerfile`. Both read the same
configuration ([configuration.md](configuration.md)).

## Binary

Tagged releases (`v*`) publish `hikae-<os>-<arch>.tar.gz` for Linux and macOS on amd64 and arm64, each with a
`.sha256` file. Check a download with `sha256sum -c hikae-linux-amd64.tar.gz.sha256` in the folder that holds both.
The pinned Kopia is inside the binary; it is extracted to the state directory and checked before use. Postgres sources
also need the Postgres client tools (`pg_dump`, `pg_dumpall`, `createdb`, `dropdb`, `pg_restore`, `psql`) on the `PATH`,
at least as new as the server.

To build from source, see [CONTRIBUTING.md](../CONTRIBUTING.md).

First setup on a host:

```sh
hikae check --config /etc/hikae/hikae.yaml
hikae init  --config /etc/hikae/hikae.yaml     # shows the recovery kit; type SAVED once it is stored elsewhere
hikae run   --config /etc/hikae/hikae.yaml
hikae status --config /etc/hikae/hikae.yaml
```

Run `hikae daemon` under a service manager, or schedule `hikae run`. Run both as the same user that owns the state
directory. Only one run works on a state directory at a time; a second exits with a message.

## Sidecar image

`docker build --build-arg VERSION=<version> -t hikae .` builds it (the release workflow does this and pushes
`ghcr.io/<owner>/<repo>:<tag>` for linux/amd64 and linux/arm64). It is based on Alpine, includes the Postgres client
tools, never needs the Docker socket, and starts `hikae daemon --config /etc/hikae/config.yaml --state-dir
/var/lib/hikae` as UID 70. Its health check runs `hikae status`, so the container is unhealthy until every source is
healthy.

- `/var/lib/hikae` must be a volume. The entrypoint gives it to UID 70 with mode `0700`.
- Mount the configuration at `/etc/hikae/config.yaml`. Mount secrets as files (Compose or Docker secrets): the entrypoint
  copies everything in `/run/secrets` to `/run/hikae-secrets`, owned by UID 70, mode `0400`. Refer to them there in the
  configuration.
- Mount source data where the configuration expects it. A SQLite database in WAL mode needs write access to its `-shm`
  file, so its volume cannot be mounted read-only.
- Run extra commands as the service user: `docker compose exec --user 70:70 hikae hikae status ...`. The example sets
  `HIKAE_REQUIRED_UID=70`, which makes Hikae refuse commands started as root.

The local example stack (LocalStack S3, SQLite, source Postgres, scratch Postgres) is in
[examples/README.md](../examples/README.md).

## Restoring

Restore a source into an empty folder:

```sh
hikae restore app-db --to ./restored --config /etc/hikae/hikae.yaml
```

On a new machine, you need the recovery kit (repository location and password), S3 credentials, and a configuration file
whose secret files exist:

```sh
echo '<password from the recovery kit>' > /tmp/kit-password
hikae restore app-db --to ./restored --password-file /tmp/kit-password --state-dir ./new-state --config hikae.yaml
```

The repository is a standard Kopia repository. Plain Kopia of the pinned version (0.23.1) can connect to it with the
same password and list and restore snapshots, with no Hikae involved. Restore history is stored in it too, under the
description `hikae-restore-history`.

## Routine care

- Watch `hikae status` (exit code `0` only when healthy), the webhook, and an outside monitor on the ping URL, which
  detects a silent host.
- Read `hikae status --history` now and then: it lists every restore test.
- Without Object Lock, anyone who takes over the host can delete the backups. To use it, create the bucket with Object
  Lock enabled and set `object_lock`. A compliance lock cannot be undone, and pruned data is billed until its lock ends.
- Losing the repository password loses every backup. Keep the recovery kit away from the host.
- Updating Kopia means changing the pinned version and checksums in `cmd/embed-kopia/main.go` and
  `internal/kopia/embed.go`, then releasing a new Hikae.
- If a run is killed, the next one removes leftover temporary data from the state directory.

## Releasing

Push a tag `v*`. The workflow generates the Kopia assets, builds the four binaries with the version taken from the tag
(without the `v`), builds and pushes the image (its version is the full tag), and attaches the binaries and checksums to a
GitHub release. CI (`.github/workflows/ci.yml`) runs tests, `go vet` and `golangci-lint` on pull requests and on `main`.
