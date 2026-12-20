# restore-and-recovery Specification

## Purpose
TBD - created by archiving change add-hikae-core. Update Purpose after archive.

## Requirements

### Requirement: Restore to a chosen location
`hikae restore <source> --to <dir>` SHALL restore the latest or a chosen snapshot. It SHALL NOT overwrite existing
files and SHALL NOT write into a live database.

#### Scenario: Target not empty
- **WHEN** the target directory holds files
- **THEN** the command stops and changes nothing

### Requirement: Recovery on a new machine
With the recovery kit and storage credentials, a new machine SHALL be able to list and restore snapshots without any
state from the old one.

#### Scenario: Server lost
- **WHEN** a fresh machine connects with the recovery kit
- **THEN** every source can be restored

### Requirement: No lock-in
The repository SHALL remain a standard kopia repository.

#### Scenario: Restore without Hikae
- **WHEN** plain kopia of the pinned version connects with the recovery kit
- **THEN** it can list and restore the snapshots
