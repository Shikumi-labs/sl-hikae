package repository

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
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
	"github.com/Shikumi-labs/sl-hikae/internal/kopia"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/yashikota/minis3"
)

const filenameMarker = "hikae-private-name-marker.txt"
const contentMarker = "hikae-private-content-marker"

func TestInitCreatesEncryptedIncrementalS3Repository(t *testing.T) {
	ctx := context.Background()
	server, client := startTestS3(t)
	const bucket = "hikae-init-test"
	createTestBucket(t, ctx, client, bucket, true)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")

	stateDir := filepath.Join(t.TempDir(), "state")
	cfg := testConfig(bucket, server.URL)
	cfg.Repository.ObjectLock = &config.ObjectLock{Mode: "compliance", Period: "30d"}
	var recovery bytes.Buffer
	if err := Initialize(ctx, cfg, stateDir, strings.NewReader("SAVED\n"), &recovery); err != nil {
		t.Fatalf("initialization failed: %v; output: %s", err, recovery.String())
	}
	configData, configErr := os.ReadFile(filepath.Join(stateDir, "kopia", "repository.config"))
	if configErr != nil {
		t.Fatal("Kopia did not create its isolated repository config")
	}
	for _, credential := range []string{`"accessKeyID":"test"`, `"secretAccessKey":"test"`, `"accessKeyID": "test"`, `"secretAccessKey": "test"`} {
		if strings.Contains(string(configData), credential) {
			t.Fatal("Kopia repository config persisted AWS credentials")
		}
	}
	if !strings.Contains(recovery.String(), "Repository: s3://"+bucket+"/hikae/") || !strings.Contains(recovery.String(), "Password: ") {
		t.Fatal("recovery kit omitted its location or password")
	}
	if err := RequireRecoveryConfirmed(stateDir); err != nil {
		t.Fatal("saved recovery kit was not recorded")
	}

	state, err := os.Stat(stateDir)
	if err != nil || state.Mode().Perm() != 0o700 {
		t.Fatal("Hikae state directory is not private")
	}
	passwordInfo, err := os.Stat(filepath.Join(stateDir, passwordFilename))
	if err != nil || passwordInfo.Mode().Perm() != 0o600 {
		t.Fatal("generated password file is not private")
	}

	source := filepath.Join(t.TempDir(), filenameMarker)
	payload := make([]byte, 2<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	copy(payload[:len(contentMarker)], []byte(contentMarker))
	if err := os.WriteFile(source, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	passwordData, err := os.ReadFile(filepath.Join(stateDir, passwordFilename))
	if err != nil || len(passwordData) < 40 {
		t.Fatal("generated repository password was not saved securely")
	}
	runner, err := kopia.NewRunner(filepath.Join(stateDir, "kopia"), strings.TrimSpace(string(passwordData)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--json", source); err != nil {
		t.Fatal("first snapshot failed")
	}
	maintenance, err := runner.Run(ctx, "maintenance", "info", "--json")
	if err != nil || !strings.Contains(maintenance, `"extendObjectLocks":true`) {
		t.Fatalf("Kopia maintenance did not enable Object Lock extension: %v; output %s", err, maintenance)
	}
	versions, err := client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), Prefix: aws.String("hikae/")})
	if err != nil || len(versions.Versions) == 0 {
		t.Fatalf("locked bucket has no versioned repository objects: %v", err)
	}
	var lockedVersion *types.ObjectVersion
	for i := range versions.Versions {
		version := &versions.Versions[i]
		retention, retentionErr := client.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{
			Bucket: aws.String(bucket), Key: version.Key, VersionId: version.VersionId,
		})
		if retentionErr == nil && retention.Retention != nil && retention.Retention.Mode == types.ObjectLockRetentionModeCompliance {
			lockedVersion = version
			break
		}
	}
	if lockedVersion == nil {
		t.Fatal("no Kopia repository object received compliance retention")
	}
	if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket), Key: lockedVersion.Key, VersionId: lockedVersion.VersionId,
	}); err == nil {
		t.Fatal("S3 allowed deletion of a locked object version")
	}
	firstBytes, err := bucketBytes(ctx, client, bucket, "hikae/")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(firstBytes, []byte(filenameMarker)) || bytes.Contains(firstBytes, []byte(contentMarker)) {
		t.Fatal("S3 object data contained the source filename or plaintext marker")
	}
	if _, err := runner.Run(ctx, "snapshot", "create", "--json", source); err != nil {
		t.Fatal("unchanged snapshot failed")
	}
	secondBytes, err := bucketBytes(ctx, client, bucket, "hikae/")
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(secondBytes)-len(firstBytes)) >= int64(len(payload)) {
		t.Fatal("unchanged snapshot uploaded file content again")
	}

	if err := Initialize(ctx, cfg, stateDir, strings.NewReader("SAVED\n"), io.Discard); err != ErrAlreadyInitialized {
		t.Fatal("repeat init did not refuse the existing repository")
	}
}

func TestInitRequiresRecoveryConfirmationAndDoesNotReplaceRemoteRepository(t *testing.T) {
	ctx := context.Background()
	server, client := startTestS3(t)
	const bucket = "hikae-confirm-test"
	createTestBucket(t, ctx, client, bucket, false)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")

	cfg := testConfig(bucket, server.URL)
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := Initialize(ctx, cfg, stateDir, strings.NewReader("no\n"), io.Discard); err != ErrRecoveryNotConfirmed {
		t.Fatalf("init did not require recovery confirmation: %v", err)
	}
	if err := RequireRecoveryConfirmed(stateDir); err != ErrRecoveryNotConfirmed {
		t.Fatal("unconfirmed recovery kit allowed backups")
	}
	before, err := bucketBytes(ctx, client, bucket, "hikae/")
	if err != nil {
		t.Fatal(err)
	}
	secondState := filepath.Join(t.TempDir(), "other-state")
	if err := Initialize(ctx, cfg, secondState, strings.NewReader("SAVED\n"), io.Discard); err == nil {
		t.Fatal("init replaced an existing remote repository")
	}
	after, err := bucketBytes(ctx, client, bucket, "hikae/")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed second init changed the existing repository")
	}
}

func TestInitRejectsBucketWithoutObjectLock(t *testing.T) {
	ctx := context.Background()
	server, client := startTestS3(t)
	const bucket = "hikae-unlocked-test"
	createTestBucket(t, ctx, client, bucket, false)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	cfg := testConfig(bucket, server.URL)
	cfg.Repository.ObjectLock = &config.ObjectLock{Mode: "governance", Period: "30d"}
	err := Initialize(ctx, cfg, filepath.Join(t.TempDir(), "state"), strings.NewReader("SAVED\n"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Object Lock enabled when the bucket is created") {
		t.Fatalf("init did not explain the bucket creation requirement: %v", err)
	}
}

func TestCreateArgsKeepsCredentialsOutOfArguments(t *testing.T) {
	args, err := createArgs(config.Repository{S3: config.S3Config{
		Bucket: "private-backups", Region: "us-east-1", Prefix: "hikae/", Endpoint: "http://localhost:9000",
	}})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "testPassword") || strings.Contains(joined, "secret-access-key") || strings.Contains(joined, "access-key=") {
		t.Fatal("repository credentials were placed in command arguments")
	}
}

func testConfig(bucket, endpoint string) config.Config {
	return config.Config{
		Repository: config.Repository{
			S3: config.S3Config{Bucket: bucket, Region: "us-east-1", Prefix: "hikae/", Endpoint: endpoint},
		},
		Retention: config.Retention{Daily: 7, Weekly: 4, Monthly: 12},
	}
}

func startTestS3(t *testing.T) (*httptest.Server, *s3.Client) {
	t.Helper()
	backend, err := minis3.Run()
	if err != nil {
		t.Fatal("could not start local S3 server")
	}
	t.Cleanup(func() { _ = backend.Close() })
	target, err := url.Parse("http://" + backend.Addr())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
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
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(),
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
	return server, client
}

func createTestBucket(t *testing.T, ctx context.Context, client *s3.Client, bucket string, objectLock bool) {
	t.Helper()
	var lockEnabled *bool
	if objectLock {
		lockEnabled = aws.Bool(true)
	}
	_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{
		Bucket:                     aws.String(bucket),
		ObjectLockEnabledForBucket: lockEnabled,
	})
	if err != nil {
		t.Fatalf("create local test bucket: %v", err)
	}
}

func bucketBytes(ctx context.Context, client *s3.Client, bucket, prefix string) ([]byte, error) {
	var collected []byte
	var continuation *string
	for {
		result, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket), Prefix: aws.String(prefix), ContinuationToken: continuation,
		})
		if err != nil {
			return nil, err
		}
		for _, object := range result.Contents {
			item, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: object.Key})
			if err != nil {
				return nil, err
			}
			data, readErr := io.ReadAll(item.Body)
			_ = item.Body.Close()
			if readErr != nil {
				return nil, readErr
			}
			collected = append(collected, data...)
		}
		if !aws.ToBool(result.IsTruncated) {
			break
		}
		continuation = result.NextContinuationToken
	}
	return collected, nil
}

func TestKopiaDurationConversion(t *testing.T) {
	for input, expected := range map[string]string{"30d": "720h0m0s", "2w": "336h0m0s", "90m": "1h30m0s"} {
		got, err := kopiaDuration(input)
		if err != nil || got != expected {
			t.Fatalf("kopiaDuration(%q) = %q, %v", input, got, err)
		}
	}
	if _, err := kopiaDuration("bad"); err == nil {
		t.Fatal("invalid duration was accepted")
	}
}
