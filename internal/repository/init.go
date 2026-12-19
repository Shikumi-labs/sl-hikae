package repository

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var (
	ErrRecoveryNotConfirmed = errors.New("recovery kit was not confirmed; backups remain disabled")
	ErrAlreadyInitialized   = errors.New("repository is already initialized; refusing to overwrite it")
)

const (
	passwordFilename  = "repository-password"
	shownFilename     = "recovery-kit-shown"
	confirmedFilename = "recovery-confirmed"
)

// Initialize creates or completes initialization of the configured S3 repository.
func Initialize(ctx context.Context, cfg config.Config, stateDir string, input io.Reader, output io.Writer) error {
	if err := ensurePrivateDir(stateDir); err != nil {
		return err
	}
	password, err := getPassword(cfg.Repository, stateDir)
	if err != nil {
		return err
	}
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), password)
	if err != nil {
		return err
	}
	confirmed := IsRecoveryConfirmed(stateDir)
	if confirmed {
		return ErrAlreadyInitialized
	}
	if cfg.Repository.ObjectLock != nil {
		if err := requireObjectLock(ctx, cfg.Repository.S3); err != nil {
			return err
		}
	}

	if fileExists(runner.ConfigFile) {
		if _, err := runner.Run(ctx, "repository", "status"); err != nil {
			return fmt.Errorf("existing Kopia state is not usable: %w", err)
		}
	} else {
		args, err := createArgs(cfg.Repository)
		if err != nil {
			return err
		}
		if _, err := runner.Run(ctx, args...); err != nil {
			return err
		}
	}
	if err := stripStorageCredentials(runner.ConfigFile); err != nil {
		return err
	}

	policyErr := setRetention(ctx, runner, cfg.Retention)
	if cfg.Repository.ObjectLock != nil {
		if _, err := runner.Run(ctx, "maintenance", "set", "--extend-object-locks=true"); err != nil {
			return fmt.Errorf("cannot enable Kopia Object Lock extension: %w", err)
		}
	}
	if !fileExists(filepath.Join(stateDir, shownFilename)) {
		if _, err := fmt.Fprintf(output, "Recovery kit\nRepository: %s\nPassword: %s\n\nStore this outside the Hikae host.\n", repositoryLocation(cfg.Repository), password); err != nil {
			return fmt.Errorf("cannot display recovery kit: %w", err)
		}
		if err := writePrivateMarker(filepath.Join(stateDir, shownFilename)); err != nil {
			return fmt.Errorf("cannot record recovery kit display: %w", err)
		}
	} else if _, err := fmt.Fprintln(output, "Recovery kit was already displayed. Ensure it is saved before confirming."); err != nil {
		return fmt.Errorf("cannot display recovery confirmation: %w", err)
	}
	if _, err := fmt.Fprint(output, "Type SAVED after storing the recovery kit: "); err != nil {
		return fmt.Errorf("cannot display recovery confirmation: %w", err)
	}
	saved, err := readConfirmation(input)
	if err != nil {
		return err
	}
	if !saved {
		return ErrRecoveryNotConfirmed
	}
	if policyErr != nil {
		return fmt.Errorf("repository was created but retention could not be set: %w", policyErr)
	}
	if err := writePrivateMarker(filepath.Join(stateDir, confirmedFilename)); err != nil {
		return fmt.Errorf("cannot save recovery confirmation: %w", err)
	}
	return nil
}

func requireObjectLock(ctx context.Context, cfg config.S3Config) error {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Region))
	if err != nil {
		return errors.New("cannot check Object Lock; verify S3 credentials and region")
	}
	client := s3.NewFromConfig(awsCfg, func(options *s3.Options) {
		if cfg.Endpoint != "" {
			options.BaseEndpoint = aws.String(cfg.Endpoint)
			options.UsePathStyle = true
		}
	})
	result, err := client.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String(cfg.Bucket)})
	if err != nil || result.ObjectLockConfiguration == nil || result.ObjectLockConfiguration.ObjectLockEnabled != types.ObjectLockEnabledEnabled {
		return errors.New("repository.s3.bucket must have Object Lock enabled when the bucket is created")
	}
	return nil
}

// IsRecoveryConfirmed reports whether the operator saved the recovery kit.
func IsRecoveryConfirmed(stateDir string) bool {
	return fileExists(filepath.Join(stateDir, confirmedFilename))
}

// RequireRecoveryConfirmed prevents backup commands from running before recovery is confirmed.
func RequireRecoveryConfirmed(stateDir string) error {
	if !IsRecoveryConfirmed(stateDir) {
		return ErrRecoveryNotConfirmed
	}
	return nil
}

// OpenRunner opens the configured remote repository using only local secrets.
func OpenRunner(ctx context.Context, cfg config.Config, stateDir string) (*kopia.Runner, error) {
	if err := ensurePrivateDir(stateDir); err != nil {
		return nil, err
	}
	password, err := getPassword(cfg.Repository, stateDir)
	if err != nil {
		return nil, err
	}
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), password)
	if err != nil {
		return nil, err
	}
	if fileExists(runner.ConfigFile) {
		if _, err := runner.Run(ctx, "repository", "status"); err != nil {
			return nil, err
		}
		return runner, nil
	}
	args, err := connectArgs(cfg.Repository)
	if err != nil {
		return nil, err
	}
	if _, err := runner.Run(ctx, args...); err != nil {
		return nil, err
	}
	if err := stripStorageCredentials(runner.ConfigFile); err != nil {
		return nil, err
	}
	return runner, nil
}

// RecoveryPassword resolves an existing repository key without creating or replacing it.
func RecoveryPassword(cfg config.Config, stateDir, passwordFile string) (string, error) {
	if passwordFile != "" {
		return readPasswordFile(passwordFile)
	}
	if cfg.Repository.PasswordFile != "" || cfg.Repository.PasswordEnv != "" {
		return getPassword(cfg.Repository, stateDir)
	}
	path := filepath.Join(stateDir, passwordFilename)
	password, err := readPasswordFile(path)
	if err == nil {
		return password, nil
	}
	return "", errors.New("repository password is unavailable; provide the recovery kit with --password-file or a configured secret reference")
}

func readPasswordFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("cannot read repository password file")
	}
	password := strings.TrimRight(string(data), "\r\n")
	if password == "" {
		return "", errors.New("repository password file is empty")
	}
	return password, nil
}

// Connect opens the standard Kopia repository on this machine without storing S3 credentials.
func Connect(ctx context.Context, cfg config.Config, stateDir, password string) (*kopia.Runner, error) {
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), password)
	if err != nil {
		return nil, err
	}
	if fileExists(runner.ConfigFile) {
		if _, err := runner.Run(ctx, "repository", "status"); err != nil {
			return nil, fmt.Errorf("existing Kopia state is not usable: %w", err)
		}
		return runner, nil
	}
	args, err := connectArgs(cfg.Repository)
	if err != nil {
		return nil, err
	}
	if _, err := runner.Run(ctx, args...); err != nil {
		return nil, err
	}
	if err := stripStorageCredentials(runner.ConfigFile); err != nil {
		return nil, err
	}
	return runner, nil
}

func connectArgs(repo config.Repository) ([]string, error) {
	args := []string{"repository", "connect", "s3", "--bucket=" + repo.S3.Bucket}
	if repo.S3.Region != "" {
		args = append(args, "--region="+repo.S3.Region)
	}
	if repo.S3.Prefix != "" {
		args = append(args, "--prefix="+repo.S3.Prefix)
	}
	if repo.S3.Endpoint != "" {
		endpoint, err := url.Parse(repo.S3.Endpoint)
		if err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.Path != "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
			return nil, errors.New("repository.s3.endpoint must be an http(s) URL without credentials or a path")
		}
		args = append(args, "--endpoint="+endpoint.Host)
		if endpoint.Scheme == "http" {
			args = append(args, "--disable-tls")
		}
	}
	return args, nil
}

func getPassword(repo config.Repository, stateDir string) (string, error) {
	if repo.PasswordFile != "" {
		data, err := os.ReadFile(repo.PasswordFile)
		if err != nil {
			return "", errors.New("cannot read repository password file")
		}
		password := strings.TrimRight(string(data), "\r\n")
		if password == "" {
			return "", errors.New("repository password file is empty")
		}
		return password, nil
	}
	if repo.PasswordEnv != "" {
		password, ok := os.LookupEnv(repo.PasswordEnv)
		if !ok || password == "" {
			return "", errors.New("repository password environment variable is empty or unset")
		}
		return password, nil
	}

	path := filepath.Join(stateDir, passwordFilename)
	if data, err := os.ReadFile(path); err == nil {
		password := strings.TrimRight(string(data), "\r\n")
		if password == "" {
			return "", errors.New("generated repository password file is empty")
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return "", errors.New("cannot secure generated repository password")
		}
		return password, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("cannot read generated repository password")
	}
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", errors.New("cannot generate repository password")
	}
	password := base64.RawURLEncoding.EncodeToString(bytes)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", errors.New("cannot save generated repository password")
	}
	_, writeErr := io.WriteString(file, password)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return "", errors.New("cannot save generated repository password")
	}
	return password, nil
}

func stripStorageCredentials(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return errors.New("cannot read Kopia repository config")
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return errors.New("Kopia repository config is invalid")
	}
	storage, _ := value["storage"].(map[string]any)
	storageConfig, _ := storage["config"].(map[string]any)
	for _, key := range []string{"accessKeyID", "secretAccessKey", "sessionToken"} {
		delete(storageConfig, key)
	}
	clean, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return errors.New("cannot sanitize Kopia repository config")
	}
	if err := os.WriteFile(path, clean, 0o600); err != nil {
		return errors.New("cannot sanitize Kopia repository config")
	}
	return nil
}

func createArgs(repo config.Repository) ([]string, error) {
	args := []string{"repository", "create", "s3", "--bucket=" + repo.S3.Bucket, "--override-hostname=hikae", "--override-username=hikae"}
	if repo.S3.Region != "" {
		args = append(args, "--region="+repo.S3.Region)
	}
	if repo.S3.Prefix != "" {
		args = append(args, "--prefix="+repo.S3.Prefix)
	}
	if repo.S3.Endpoint != "" {
		endpoint, err := url.Parse(repo.S3.Endpoint)
		if err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.Path != "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
			return nil, errors.New("repository.s3.endpoint must be an http(s) URL without credentials or a path")
		}
		args = append(args, "--endpoint="+endpoint.Host)
		if endpoint.Scheme == "http" {
			args = append(args, "--disable-tls")
		}
	}
	if lock := repo.ObjectLock; lock != nil {
		mode := strings.ToUpper(lock.Mode)
		period, err := kopiaDuration(lock.Period)
		if err != nil {
			return nil, errors.New("repository.object_lock.period is invalid")
		}
		args = append(args, "--retention-mode="+mode, "--retention-period="+period)
	}
	return args, nil
}

func setRetention(ctx context.Context, runner *kopia.Runner, retention config.Retention) error {
	args := []string{
		"policy", "set", "--global",
		"--keep-latest=1",
		"--keep-hourly=0",
		"--keep-annual=0",
		fmt.Sprintf("--keep-daily=%d", retention.Daily),
		fmt.Sprintf("--keep-weekly=%d", retention.Weekly),
		fmt.Sprintf("--keep-monthly=%d", retention.Monthly),
	}
	_, err := runner.Run(ctx, args...)
	return err
}

func repositoryLocation(repo config.Repository) string {
	return "s3://" + repo.S3.Bucket + "/" + strings.TrimLeft(repo.S3.Prefix, "/")
}

func readConfirmation(input io.Reader) (bool, error) {
	line, err := bufio.NewReader(input).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, errors.New("could not read recovery confirmation")
	}
	return strings.EqualFold(strings.TrimSpace(line), "saved"), nil
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return errors.New("cannot create private Hikae state directory")
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return errors.New("cannot secure Hikae state directory")
	}
	return nil
}

func writePrivateMarker(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(file, "saved\n")
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func kopiaDuration(value string) (string, error) {
	if strings.HasSuffix(value, "d") {
		hours, err := time.ParseDuration(strings.TrimSuffix(value, "d") + "h")
		return (hours * 24).String(), err
	}
	if strings.HasSuffix(value, "w") {
		hours, err := time.ParseDuration(strings.TrimSuffix(value, "w") + "h")
		return (hours * 7 * 24).String(), err
	}
	duration, err := time.ParseDuration(value)
	return duration.String(), err
}
