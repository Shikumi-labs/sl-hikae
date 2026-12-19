package kopia

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedKopiaAssetsVerifyForAllTargets(t *testing.T) {
	for target := range assets {
		goos, goarch, ok := strings.Cut(target, "/")
		if !ok {
			t.Fatalf("invalid embedded target %q", target)
		}
		stateDir := filepath.Join(t.TempDir(), strings.ReplaceAll(target, "/", "-"))
		path, err := EnsureBinary(stateDir, goos, goarch)
		if err != nil {
			t.Fatalf("EnsureBinary(%s): %v", target, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("binary permissions for %s = %o, want 700", target, info.Mode().Perm())
		}
	}
}

func TestEnsureBinaryRejectsUnsupportedPlatform(t *testing.T) {
	if _, err := EnsureBinary(t.TempDir(), "windows", "amd64"); err == nil {
		t.Fatal("unsupported platform was accepted")
	}
}

func TestRunnerUsesEmbeddedKopiaWithIsolatedState(t *testing.T) {
	stateDir := t.TempDir()
	runner, err := NewRunner(stateDir, "test-only-password")
	if err != nil {
		t.Fatal(err)
	}
	output, err := runner.Run(context.Background(), "--version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, KopiaVersion) {
		t.Fatalf("Kopia version output %q does not contain %s", output, KopiaVersion)
	}
	if strings.Contains(output, runner.Password) {
		t.Fatal("Kopia output exposed the repository password")
	}
	for _, path := range []string{stateDir, runner.CacheDir, runner.LogDir} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("private state permissions for %s = %o, want 700", filepath.Base(path), info.Mode().Perm())
		}
	}
	if filepath.Dir(runner.ConfigFile) != stateDir {
		t.Fatal("Kopia configuration is not isolated in the Hikae state directory")
	}
}

func TestRunnerRejectsCredentialArguments(t *testing.T) {
	runner := &Runner{Password: "test-only-password"}
	if _, err := runner.Run(context.Background(), "--password=test-only-password"); err == nil {
		t.Fatal("credential argument was accepted")
	}
}

func TestRunnerAllowsPathsContainingCredentialWords(t *testing.T) {
	runner := &Runner{Binary: "/bin/echo", Password: "test-only-password"}
	if _, err := runner.Run(context.Background(), "/srv/secrets-app", "password-vault"); err != nil {
		t.Fatalf("ordinary paths were rejected: %v", err)
	}
}

func TestRunnerRedactsKopiaOutput(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "kopia-fake")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s\\n' 'failed postgres://user:db-secret@host/db'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &Runner{Binary: script, Password: "repository-secret"}
	output, err := runner.Run(context.Background(), "snapshot", "list")
	if err != nil || strings.Contains(output, "db-secret") || !strings.Contains(output, "[redacted]") {
		t.Fatalf("Kopia output was not redacted: %q, %v", output, err)
	}
}

func TestRunnerResolvesSharedCredentialsFileForKopia(t *testing.T) {
	root := t.TempDir()
	credentialsFile := filepath.Join(root, "credentials")
	if err := os.WriteFile(credentialsFile, []byte("[default]\naws_access_key_id = file-access-key\naws_secret_access_key = file-secret-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsFile)
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	script := filepath.Join(root, "kopia-fake")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s\\n' \"$AWS_ACCESS_KEY_ID\" \"$AWS_SECRET_ACCESS_KEY\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	output, err := (&Runner{Binary: script}).Run(context.Background(), "repository", "status")
	if err != nil || !strings.Contains(output, "file-access-key") || !strings.Contains(output, "file-secret-key") {
		t.Fatalf("AWS shared credentials were not resolved for Kopia: %q, %v", output, err)
	}
}

func TestEnvironmentOverridesIsolateKopiaAndKeepAWSChain(t *testing.T) {
	env := isolatedEnvironment(
		[]string{"KOPIA_PASSWORD=old", "KOPIA_CONFIG_PATH=other", "AWS_PROFILE=local"},
		map[string]string{"KOPIA_PASSWORD": "test-only-password", "KOPIA_CONFIG_PATH": "/private/repository.config"},
	)
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "KOPIA_PASSWORD=old") || strings.Contains(joined, "KOPIA_CONFIG_PATH=other") {
		t.Fatal("inherited Kopia state was not cleared")
	}
	if !strings.Contains(joined, "KOPIA_PASSWORD=test-only-password") || !strings.Contains(joined, "KOPIA_CONFIG_PATH=/private/repository.config") {
		t.Fatal("isolated Kopia environment was not set")
	}
	if !strings.Contains(joined, "AWS_PROFILE=local") {
		t.Fatal("AWS credential chain was not preserved")
	}
}
