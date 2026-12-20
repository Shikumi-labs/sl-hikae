# encrypted-repository Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: Client-side encrypted repository
`hikae init` SHALL create a kopia repository in S3-compatible storage, encrypted with a password that never leaves the
machine. It SHALL generate a strong password when none is supplied and SHALL NOT overwrite an existing repository.

#### Scenario: Storage holds only ciphertext
- **WHEN** a known file name and content are backed up
- **THEN** neither appears in any object in the bucket

### Requirement: Recovery kit
`hikae init` SHALL show the repository location and password once and require confirmation that they were saved.

#### Scenario: Not confirmed
- **WHEN** the operator does not confirm
- **THEN** no backup runs until confirmation

### Requirement: Incremental backups
Hikae SHALL upload only data the repository does not already hold.

#### Scenario: Nothing changed
- **WHEN** an unchanged source is backed up twice
- **THEN** the second run uploads no file content again

### Requirement: Retention
Hikae SHALL apply the configured daily, weekly and monthly retention, and SHALL always keep the latest successful
snapshot of each source.

#### Scenario: Source failing for a long time
- **WHEN** a source has failed for longer than the retention window
- **THEN** its last successful snapshot still exists

### Requirement: Object Lock
When `object_lock` is set, Hikae SHALL store objects with that retention mode and period and SHALL extend locks during
maintenance. `init` SHALL fail if the bucket does not have Object Lock enabled. A period not longer than the full
maintenance interval by at least one day SHALL be rejected.

#### Scenario: Bucket without Object Lock
- **WHEN** `object_lock` is configured for a bucket without it
- **THEN** `init` fails and says that it must be enabled when the bucket is created

#### Scenario: Delete attempt
- **WHEN** a version of a locked object is deleted during the lock period
- **THEN** the storage refuses
