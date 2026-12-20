package app

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shikumi-labs/sl-hikae/internal/config"
	"github.com/Shikumi-labs/sl-hikae/internal/repository"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/yashikota/minis3"
)

func TestRestoreRefusesNonemptyTargetBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "restore")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Sources: []config.Source{{Name: "uploads", Type: "directory", Path: "/srv/uploads"}}}
	err := Restore(t.Context(), cfg, filepath.Join(dir, "state"), "uploads", target, "", "")
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("nonempty restore target accepted: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(target, "keep.txt"))
	if err != nil || string(data) != "unchanged" {
		t.Fatalf("restore modified existing target: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); !os.IsNotExist(err) {
		t.Fatal("restore connected or changed state before refusing target")
	}
}

func TestRestoreRefusesSourcePathAsTarget(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "data")
	if err := os.Mkdir(sourcePath, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Sources: []config.Source{{Name: "uploads", Type: "directory", Path: sourcePath}}}
	err := Restore(t.Context(), cfg, filepath.Join(dir, "state"), "uploads", sourcePath, "", "")
	if err == nil || !strings.Contains(err.Error(), "source path") {
		t.Fatalf("source path used as restore target: %v", err)
	}
}

func TestRestoreInstallationDoesNotOverwriteLateFiles(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "staged")
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(source, []byte("snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("created while restoring"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installWithoutOverwrite(source, target); err == nil {
		t.Fatal("restore installation overwrote a file created during restore")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "created while restoring" {
		t.Fatalf("late file was changed: %q %v", data, err)
	}
}

func TestRestoreStartupRemovesInterruptedStaging(t *testing.T) {
	state := t.TempDir()
	leftover := filepath.Join(state, "hikae-restore-interrupted")
	if err := os.Mkdir(leftover, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "plaintext"), []byte("snapshot data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cleanRestoreStaging(state); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("interrupted restore staging remains: %v", err)
	}
}

func TestRestoreIntoExistingEmptyDirectoryFromFreshState(t *testing.T) {
	ctx := context.Background()
	backend, err := minis3.Run()
	if err != nil {
		t.Fatal("could not start local S3 server")
	}
	t.Cleanup(func() { _ = backend.Close() })
	upstream, err := url.Parse("http://" + backend.Addr())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reader := bufio.NewReader(r.Body)
		prefix, _ := reader.Peek(128)
		if bytes.Contains(prefix, []byte(";chunk-signature=")) && !strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
			r.Header.Set("Content-Encoding", "aws-chunked")
			r.Body = io.NopCloser(reader)
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatal(err)
	}
	client := s3.NewFromConfig(awsCfg, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(server.URL)
		options.UsePathStyle = true
	})
	const bucket = "hikae-app-restore-test"
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("HIKAE_RESTORE_PASSWORD", "test-repository-password")
	sourcePath := filepath.Join(t.TempDir(), "source")
	cfg := config.Config{
		Repository: config.Repository{S3: config.S3Config{Bucket: bucket, Region: "us-east-1", Prefix: "hikae/", Endpoint: server.URL}, PasswordEnv: "HIKAE_RESTORE_PASSWORD"},
		Sources:    []config.Source{{Name: "uploads", Type: "directory", Path: sourcePath}},
	}
	oldState := filepath.Join(t.TempDir(), "old-state")
	if err := repository.Initialize(ctx, cfg, oldState, strings.NewReader("SAVED\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	runner, err := repository.OpenRunner(ctx, cfg, oldState)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sourcePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourcePath, "payload"), []byte("restored from a fresh state"), 0o600); err != nil {
		t.Fatal(err)
	}
	readOnly := filepath.Join(sourcePath, "read-only")
	if err := os.Mkdir(readOnly, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readOnly, "file"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{readOnly, sourcePath} {
		if err := os.Chmod(path, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--json", "--description=uploads", sourcePath); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "mounted-volume")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	freshState := filepath.Join(t.TempDir(), "fresh-state")
	if err := Restore(ctx, cfg, freshState, "uploads", target, "", ""); err != nil {
		t.Fatalf("fresh-state restore into existing empty directory failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(target, "payload"))
	if err != nil || string(got) != "restored from a fresh state" {
		t.Fatalf("restored payload mismatch: %q %v", got, err)
	}
	restored := filepath.Join(target, "read-only")
	t.Cleanup(func() { _ = os.Chmod(restored, 0o700) })
	if info, err := os.Stat(restored); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("read-only directory not restored with its mode: %v %v", info, err)
	}
	// A target that does not exist yet takes the other install path.
	created := filepath.Join(t.TempDir(), "new")
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(created, "read-only"), 0o700) })
	if err := Restore(ctx, cfg, freshState, "uploads", created, "", ""); err != nil {
		t.Fatalf("restore into a new directory failed: %v", err)
	}
	if left, err := filepath.Glob(filepath.Join(freshState, "hikae-restore-*")); err != nil || len(left) != 0 {
		t.Fatalf("restore staging remains: %v %v", left, err)
	}
}
