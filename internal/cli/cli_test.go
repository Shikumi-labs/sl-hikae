package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRuntimeUID(t *testing.T) {
	if err := checkRuntimeUID("70", 0); err == nil {
		t.Fatal("root command was accepted despite the required service UID")
	}
	if err := checkRuntimeUID("70", 70); err != nil {
		t.Fatalf("required service UID was refused: %v", err)
	}
	if err := checkRuntimeUID("not-a-uid", 70); err == nil {
		t.Fatal("invalid required UID was accepted")
	}
}

func TestHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"--help"}, &stdout, &stderr, "test"); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "Usage: hikae") || stderr.Len() != 0 {
		t.Fatalf("unexpected help output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"version"}, &stdout, &stderr, "1.2.3"); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got := stdout.String(); got != "hikae 1.2.3\n" {
		t.Fatalf("version output = %q", got)
	}
}

func TestUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"nope"}, &stdout, &stderr, "test"); code == 0 {
		t.Fatal("unknown command returned success")
	}
	if !strings.Contains(stderr.String(), `unknown command "nope"`) {
		t.Fatalf("unexpected error: %q", stderr.String())
	}
}

func TestCheckValidatesWithoutChangingConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hikae.yaml")
	input := "repository:\n  s3:\n    bucket: app-backups\nsources:\n  - name: uploads\n    type: directory\n    path: /srv/app/uploads\n"
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"check", "--config", path}, &stdout, &stderr, "test"); code != 0 {
		t.Fatalf("check exit code = %d, stderr=%q", code, stderr.String())
	}
	if stdout.String() != "configuration valid: 1 source(s)\n" {
		t.Fatalf("check output = %q", stdout.String())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "hikae.yaml" {
		t.Fatalf("check changed the config directory: %#v", entries)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != input {
		t.Fatal("check changed the configuration file")
	}
}

func TestCheckRejectsScratchPostgresSameServer(t *testing.T) {
	t.Setenv("HIKAE_TEST_SOURCE_DB", "postgres://source:secret@db.internal/app")
	t.Setenv("HIKAE_TEST_SCRATCH_DB", "postgres://scratch:secret@db.internal:5432/postgres")
	path := filepath.Join(t.TempDir(), "hikae.yaml")
	input := "repository:\n  s3:\n    bucket: app-backups\nsources:\n  - name: app\n    type: postgres\n    url_env: HIKAE_TEST_SOURCE_DB\n    verify:\n      scratch_url_env: HIKAE_TEST_SCRATCH_DB\n"
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"check", "--config", path}, &stdout, &stderr, "test"); code == 0 || !strings.Contains(stderr.String(), "scratch server must differ") {
		t.Fatalf("same-server scratch configuration was accepted: code=%d stderr=%q", code, stderr.String())
	}
}

func TestCheckUnknownKeyNamesLineAndDoesNotPrintValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hikae.yaml")
	input := "repository:\n  s3:\n    bucket: app-backups\n  retenton: never-print-this\nsources:\n  - name: uploads\n    type: directory\n    path: /srv/app/uploads\n"
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"check", "-c", path}, &stdout, &stderr, "test"); code == 0 {
		t.Fatal("invalid configuration returned success")
	}
	if !strings.Contains(stderr.String(), `line 4: unknown key "retenton"`) {
		t.Fatalf("check error does not identify typo and line: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "never-print-this") {
		t.Fatalf("check output exposed a configuration value: %q", stderr.String())
	}
}

func TestStatusJSONAndHistoryBeforeFirstRun(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "hikae.yaml")
	input := "repository:\n  s3:\n    bucket: app-backups\nsources:\n  - name: uploads\n    type: directory\n    path: /srv/uploads\n"
	if err := os.WriteFile(configPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"status", "--json", "--config", configPath, "--state-dir", filepath.Join(dir, "state")}, &stdout, &stderr, "test"); code != 1 {
		t.Fatalf("unverified status exit code = %d, stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"status": "unverified"`) || !strings.Contains(stdout.String(), `"name": "uploads"`) {
		t.Fatalf("status JSON is missing source health: %s", stdout.String())
	}
	stdout.Reset()
	if code := Run([]string{"status", "--history", "--config", configPath, "--state-dir", filepath.Join(dir, "state")}, &stdout, &stderr, "test"); code != 0 || stdout.String() != "[]\n" {
		t.Fatalf("empty history result = %d %q %q", code, stdout.String(), stderr.String())
	}
}
