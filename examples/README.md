# Local Compose stack

This example starts a local S3-compatible LocalStack service, a source Postgres server, a separate scratch Postgres server and a shared
SQLite data volume. The Hikae sidecar uses no Docker socket. Its entrypoint copies Compose secrets into a private
runtime directory, sets owner `70:70` and mode `0400`, then starts Hikae as UID 70. The state volume is owned by
`70:70` with mode `0700`.

Create three files outside the repository and export their paths before starting Compose:

- `HIKAE_REPOSITORY_PASSWORD_FILE`: a long recovery password. Save it outside the host before confirming `SAVED`.
- `HIKAE_POSTGRES_SOURCE_URL_FILE`: `postgres://app:<source-password>@postgres:5432/app?sslmode=disable`
- `HIKAE_POSTGRES_SCRATCH_URL_FILE`: `postgres://restore:<scratch-password>@postgres-restore:5432/postgres?sslmode=disable`

Start the local dependencies, initialize once, then start the sidecar:

```sh
docker compose -f examples/compose.yaml up -d s3 s3-init postgres postgres-restore sqlite-init
docker compose -f examples/compose.yaml run --build --rm --no-deps hikae init --config /etc/hikae/config.yaml --state-dir /var/lib/hikae
# Save the displayed recovery kit, then enter SAVED.
docker compose -f examples/compose.yaml up -d --build hikae
```

The first daemon run backs up and restore-tests the SQLite database, the remaining files in its volume, and the Postgres
database. The SQLite file and its WAL/SHM files are excluded from the volume snapshot and tested through their own
consistent database source. Postgres verification runs in the separate scratch service. Check the sidecar with `docker compose -f examples/compose.yaml exec --user 70:70 hikae hikae status --config
/etc/hikae/config.yaml --state-dir /var/lib/hikae`. Commands in the sidecar must run as UID 70; the configured
`HIKAE_REQUIRED_UID` rejects commands executed as root. The LocalStack credentials in this local-only example are fixed test
values; do not reuse them outside this demo. The example bucket does not enable Object Lock.
