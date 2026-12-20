package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const minimalYAML = `repository:
  s3:
    bucket: app-backups
sources:
  - name: uploads
    type: directory
    path: /srv/app/uploads
`

func TestMinimalConfigurationDefaults(t *testing.T) {
	cfg, err := Parse([]byte(minimalYAML))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0].Name != "uploads" {
		t.Fatalf("sources = %#v", cfg.Sources)
	}
	if cfg.Schedule.Backup != "daily" || cfg.Schedule.Verify != "monthly" {
		t.Fatalf("schedule defaults = %#v", cfg.Schedule)
	}
	if cfg.Retention.Daily != 7 || cfg.Retention.Weekly != 4 || cfg.Retention.Monthly != 12 {
		t.Fatalf("retention defaults = %#v", cfg.Retention)
	}
}

func TestUnknownKeyReportsLineWithoutSecretValue(t *testing.T) {
	input := strings.Replace(minimalYAML, "sources:\n", "  password: dont-print-this-value\nsources:\n", 1)
	cfg, err := Parse([]byte(input))
	if err == nil || cfg.Sources != nil {
		t.Fatal("configuration with an unknown password key was accepted")
	}
	if !strings.Contains(err.Error(), `line 4: unknown key "password"`) {
		t.Fatalf("error lacks unknown key and line: %v", err)
	}
	if strings.Contains(err.Error(), "dont-print-this-value") {
		t.Fatalf("error exposed a configuration value: %v", err)
	}
}

func TestDuplicateSourceNamesAreRejected(t *testing.T) {
	input := minimalYAML + "  - name: uploads\n    type: file\n    path: /srv/app/logo.png\n"
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), `duplicate source name "uploads"`) {
		t.Fatalf("duplicate source error = %v", err)
	}
}

func TestUnsafeAndReservedSourceNamesAreRejectedWithLine(t *testing.T) {
	for _, name := range []string{"../../leak", "my.app db", "hikae-restore-history"} {
		t.Run(name, func(t *testing.T) {
			input := strings.Replace(minimalYAML, "name: uploads", "name: \""+name+"\"", 1)
			_, err := Parse([]byte(input))
			if err == nil || !strings.Contains(err.Error(), "line 5: source name must match") {
				t.Fatalf("unsafe source name error = %v", err)
			}
		})
	}
}

func TestMissingSourcePathIsRejected(t *testing.T) {
	input := `repository:
  s3:
    bucket: app-backups
sources:
  - name: uploads
    type: directory
`
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), "source \"uploads\" requires path") {
		t.Fatalf("missing path error = %v", err)
	}
}

func TestSecretReferenceMustNotBeContradictory(t *testing.T) {
	passwordFile := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(passwordFile, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	input := strings.Replace(minimalYAML, "  s3:\n", "  password_file: "+passwordFile+"\n  password_env: HIKAE_PASSWORD\n  s3:\n", 1)
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), "set only one of repository.password_file or repository.password_env") {
		t.Fatalf("contradictory secret reference error = %v", err)
	}
}

func TestPostgresRequiresSecretURLReference(t *testing.T) {
	input := `repository:
  s3:
    bucket: app-backups
sources:
  - name: database
    type: postgres
    url: postgres://user:password@db/app
`
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), `line 7: unknown key "url"`) {
		t.Fatalf("inline URL error = %v", err)
	}
	if strings.Contains(err.Error(), "password@db") {
		t.Fatalf("error exposed an inline URL: %v", err)
	}
}

func TestObjectLockPeriodMustCoverMaintenanceAndMargin(t *testing.T) {
	input := "repository:\n  s3:\n    bucket: backups\n  object_lock:\n    mode: governance\n    period: 47h\nsources:\n  - name: source\n    type: file\n    path: /tmp/source\n"
	if _, err := Parse([]byte(input)); err == nil || !strings.Contains(err.Error(), "must exceed Kopia's 24-hour maintenance interval") {
		t.Fatalf("short object lock period was accepted or unclear: %v", err)
	}
}

func TestRejectsDuplicateYAMLKeys(t *testing.T) {
	input := `repository:
  s3:
    bucket: first
    bucket: second
sources:
  - name: uploads
    type: directory
    path: /srv/app/uploads
`
	_, err := Parse([]byte(input))
	if err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("duplicate YAML key error = %v", err)
	}
}
