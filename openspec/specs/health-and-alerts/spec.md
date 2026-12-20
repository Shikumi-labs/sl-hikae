# health-and-alerts Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: Health status
`hikae status` SHALL report each source and the whole as `failing`, `stale`, `unverified` or `healthy`, the whole
taking the worst, in that order. It SHALL exit 0 only when healthy and SHALL offer JSON output.

#### Scenario: Backup succeeds but test fails
- **WHEN** the last backup succeeded and the last restore test failed
- **THEN** the source is `failing`

#### Scenario: Overdue
- **WHEN** no backup has succeeded for twice the backup interval
- **THEN** the source is `stale`

### Requirement: One command and unattended runs
`hikae run` SHALL back up every source and run any due restore test. `hikae daemon` SHALL do so on the schedule. Two
runs SHALL NOT work on the same repository at once from one machine.

#### Scenario: Overlapping run
- **WHEN** a run starts while another is active
- **THEN** the second exits without changing anything and says why

### Requirement: Notifications
Hikae SHALL post to a webhook when a source becomes failing or stale, when it recovers, and after each restore test.
An optional ping URL SHALL be called after each successful run, so that an outside monitor can detect a silent host.
A notification failure SHALL be logged and SHALL NOT change a backup's result.

#### Scenario: Failed backup
- **WHEN** a backup fails
- **THEN** the webhook receives the source name and the reason, without secrets
