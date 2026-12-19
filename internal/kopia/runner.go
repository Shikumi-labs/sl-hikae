package kopia

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Shikumi-labs/sl-hikae/internal/redact"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
)

type Runner struct {
	Binary     string
	ConfigFile string
	CacheDir   string
	LogDir     string
	Password   string
}

// NewRunner prepares private Kopia state and extracts the platform-matched binary.
func NewRunner(stateDir, password string) (*Runner, error) {
	if err := ensurePrivateDir(stateDir); err != nil {
		return nil, err
	}
	cacheDir := filepath.Join(stateDir, "cache")
	logDir := filepath.Join(stateDir, "logs")
	for _, dir := range []string{cacheDir, logDir} {
		if err := ensurePrivateDir(dir); err != nil {
			return nil, err
		}
	}
	binary, err := EnsureBinary(stateDir, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	return &Runner{
		Binary:     binary,
		ConfigFile: filepath.Join(stateDir, "repository.config"),
		CacheDir:   cacheDir,
		LogDir:     logDir,
		Password:   password,
	}, nil
}

// EnsureBinary extracts Kopia to a private state directory and verifies its digest before use.
func EnsureBinary(stateDir, goos, goarch string) (string, error) {
	selected, ok := assets[goos+"/"+goarch]
	if !ok {
		return "", fmt.Errorf("embedded Kopia does not support %s/%s", goos, goarch)
	}
	if err := ensurePrivateDir(stateDir); err != nil {
		return "", err
	}
	destination := filepath.Join(stateDir, "kopia-"+KopiaVersion+"-"+goos+"-"+goarch)
	if validBinary(destination, selected.sha256) {
		return destination, nil
	}
	compressed, err := embeddedAssets.ReadFile(filepath.Join("assets", selected.name))
	if err != nil {
		return "", fmt.Errorf("embedded Kopia asset for %s/%s is missing; run go generate ./internal/kopia", goos, goarch)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return "", fmt.Errorf("cannot open embedded Kopia asset: %w", err)
	}
	temp, err := os.CreateTemp(stateDir, ".kopia-*")
	if err != nil {
		_ = reader.Close()
		return "", fmt.Errorf("cannot stage embedded Kopia: %w", err)
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	digest := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(temp, digest), reader)
	closeReaderErr := reader.Close()
	closeFileErr := temp.Close()
	if copyErr != nil {
		return "", fmt.Errorf("cannot extract embedded Kopia: %w", copyErr)
	}
	if closeReaderErr != nil {
		return "", fmt.Errorf("cannot finish embedded Kopia: %w", closeReaderErr)
	}
	if closeFileErr != nil {
		return "", fmt.Errorf("cannot close embedded Kopia: %w", closeFileErr)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != selected.sha256 {
		return "", errors.New("embedded Kopia checksum mismatch")
	}
	if err := os.Chmod(tempName, 0o700); err != nil {
		return "", fmt.Errorf("cannot set embedded Kopia permissions: %w", err)
	}
	if err := os.Rename(tempName, destination); err != nil {
		return "", fmt.Errorf("cannot install embedded Kopia: %w", err)
	}
	return destination, nil
}

func validBinary(path, expected string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return false
	}
	return hex.EncodeToString(digest.Sum(nil)) == expected
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("cannot create private Kopia state directory: %w", err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return fmt.Errorf("cannot secure Kopia state directory: %w", err)
	}
	return nil
}

// Run executes Kopia with isolated state paths and keeps credentials out of arguments.
func (r *Runner) Run(ctx context.Context, args ...string) (string, error) {
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if sensitiveKopiaArgument(lower) || (r.Password != "" && strings.Contains(arg, r.Password)) {
			return "", errors.New("kopia credentials must be provided through the environment, not arguments")
		}
	}
	cmd := exec.CommandContext(ctx, r.Binary, args...)
	overrides := map[string]string{
		"KOPIA_CONFIG_PATH":                    r.ConfigFile,
		"KOPIA_CACHE_DIRECTORY":                r.CacheDir,
		"KOPIA_LOG_DIR":                        r.LogDir,
		"KOPIA_CHECK_FOR_UPDATES":              "false",
		"KOPIA_PERSIST_CREDENTIALS_ON_CONNECT": "false",
		"KOPIA_PASSWORD":                       r.Password,
	}
	// Kopia does not resolve shared AWS profiles, so hand it the credentials
	// resolved by the AWS SDK default chain through its child environment.
	if awsCfg, err := awsconfig.LoadDefaultConfig(ctx); err == nil {
		if credentials, err := awsCfg.Credentials.Retrieve(ctx); err == nil {
			overrides["AWS_ACCESS_KEY_ID"] = credentials.AccessKeyID
			overrides["AWS_SECRET_ACCESS_KEY"] = credentials.SecretAccessKey
			if credentials.SessionToken != "" {
				overrides["AWS_SESSION_TOKEN"] = credentials.SessionToken
			}
		}
	}
	cmd.Env = isolatedEnvironment(os.Environ(), overrides)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	safeOutput := redact.Secrets(r.Password)(stdout.String())
	if err != nil {
		diagnostics := redact.Secrets(r.Password)(stderr.String() + "\n" + stdout.String())
		return safeOutput, fmt.Errorf("kopia command failed: %s", strings.TrimSpace(diagnostics))
	}
	return safeOutput, nil
}

func isolatedEnvironment(inherited []string, overrides map[string]string) []string {
	out := make([]string, 0, len(inherited)+len(overrides))
	for _, entry := range inherited {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "KOPIA_") {
			continue
		}
		out = append(out, entry)
	}
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}

func sensitiveKopiaArgument(arg string) bool {
	name, _, hasValue := strings.Cut(arg, "=")
	if hasValue {
		arg = name
	}
	arg = strings.TrimLeft(arg, "-")
	switch strings.ToLower(arg) {
	case "password", "secret", "access-key", "secret-access-key", "password-file":
		return true
	default:
		return false
	}
}
