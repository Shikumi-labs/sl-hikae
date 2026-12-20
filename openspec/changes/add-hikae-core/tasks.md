## 1. Decide before building
- [x] 1.1 Trial resticprofile or kopia policies with backup-restore-tester on a copy of dev-team-mcp data (one day at most); record the result in `design.md`
- [x] 1.2 Operator decides: build or assemble; engine; licence. Stop here if the decision is to assemble

## 2. Skeleton and configuration
- [x] 2.1 Go module, command line, CI running tests and lint
- [x] 2.2 Configuration loading, strict validation, secret references, `hikae check`, redaction, with tests

## 3. Repository
- [x] 3.1 Embed and checksum the pinned kopia; run it with an isolated config and no secrets in arguments
- [x] 3.2 `init` with recovery kit, retention, incremental upload; tests against a local S3 server, including the ciphertext scan
- [x] 3.3 Object Lock and lock extension, with tests on a locked bucket

## 4. Sources
- [x] 4.1 Files, directories, hooks, private staging and cleanup
- [x] 4.2 SQLite online backup, tested under concurrent writes
- [x] 4.3 Postgres dump and globals
- [ ] 4.4 Docker volumes and SQLite exclusion

## 5. Proof
- [ ] 5.1 Restore tests from an empty cache for files and SQLite, with query checks; test that a removed object fails
- [x] 5.2 Postgres restore into the scratch server, with the same-server refusal
- [ ] 5.3 Restore records, health states, `status` with JSON and history
- [ ] 5.4 `run`, `daemon`, locking, webhook and ping

## 6. Restore and release
- [ ] 6.1 `restore`, new-machine recovery, restore with plain kopia
- [ ] 6.2 Release binaries, sidecar image, compose example
- [ ] 6.3 Update the README to match the built behaviour
