# Command reference

`hikae <command> [flags]`. Flags take their value as the next argument (`--config FILE`). Every command except `check`
accepts `--state-dir DIR`, which defaults to `hikae` under the user's configuration directory
(`~/.config/hikae` on Linux, `~/Library/Application Support/hikae` on macOS). `--config` defaults to `hikae.yaml` in the
current directory; its short form is `-c`. Settings are described in [configuration.md](configuration.md).

Exit codes: `0` success, `1` failure, `2` a usage error (unknown command or flag, missing value).

If `HIKAE_REQUIRED_UID` is set, every command refuses to run as another user and exits `1`.

## `hikae check [--config FILE]`

Validates the configuration without changing anything, then checks that every Postgres scratch URL resolves and does not
name its source server. Prints `configuration valid: N source(s)`. An error names the line:
`hikae check: line 4: unknown key "retenton"`. The secret files the configuration names must exist, so on a host without them `check` fails.

## `hikae init [--config FILE] [--state-dir DIR]`

Creates the encrypted Kopia repository in the configured bucket, sets retention, and shows the recovery kit: the
repository location and the password. It then waits for you to type `SAVED`. Until you do, `run`, `daemon` and `verify`
refuse to work. It generates a password if the configuration names none, refuses to replace an existing repository, and
fails if `object_lock` is set and the bucket was created without Object Lock.

## `hikae run [--config FILE] [--state-dir DIR]`

Backs up every source, then restore-tests each source whose test is due (never tested, last test older than
`schedule.verify`, or last test failed). Records the results, posts to the webhook, and, when every backup succeeded,
calls the ping URL. Exits `1` if any source failed or could not be tested. Exits at once with a message if another run
is active on the same state directory. A failed backup of one source does not stop the others.

## `hikae daemon [--config FILE] [--state-dir DIR]`

Does a `run` at start and then another every `schedule.backup`. Stops on `SIGINT` or `SIGTERM`. Failures are printed and
the loop continues.

## `hikae verify [--config FILE] [--state-dir DIR]`

Restore-tests every source now, whatever the schedule. Each test restores the latest snapshot from the remote repository
into a temporary directory with an empty cache, checks it, and removes it. Exits `1` if a test failed or could not run.

## `hikae status [--json] [--history] [--config FILE] [--state-dir DIR]`

Prints the overall status and one line per source: `failing`, `stale`, `unverified` or `healthy`. The overall status is
the worst one, in that order. It exits `0` only when everything is healthy. It reads the local state and does not
contact storage.

| Status | When |
| --- | --- |
| `failing` | the last backup failed, or the last restore test failed |
| `unverified` | no successful backup yet, or no successful restore test yet |
| `stale` | no successful backup for twice `schedule.backup`, or no successful restore test for twice `schedule.verify` |
| `healthy` | none of the above |

`--json` prints `{"status": ..., "sources": [{"name", "status", "reason"}]}`. `--history` prints the restore-test
records as a JSON array instead. Each record has `at`, `source`, `snapshot`, `checks`, `result` and `reason`.

## `hikae restore <source> --to DIR [--snapshot ID] [--password-file FILE] [--config FILE] [--state-dir DIR]`

Restores the latest snapshot of a source, or the one named by `--snapshot`, into `DIR`. `DIR` must not exist or must be
an empty directory; it can be an empty mounted volume. Existing files are never overwritten, and restoring onto the
source's own path is refused. A Postgres source restores as `<name>.dump` and `<name>.globals.sql` files; Hikae never
loads them into a live database.

The password is taken from `--password-file`, else from the configuration, else from the state directory. On a new
machine, supply the recovery password with `--password-file` and S3 credentials through the usual AWS variables. The
configuration file must load, so the secret files it names must exist.

## `hikae version`

Prints `hikae <version>`. `--version` does the same; `help`, `-h` and `--help` print the usage text.
