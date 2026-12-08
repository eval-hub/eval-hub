package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
	"github.com/eval-hub/eval-hub/internal/runtimeenv"
)

const (
	// Shared test data env vars
	envInitTimeout = "TEST_DATA_INIT_TIMEOUT"

	// S3 env vars
	envBucket           = "TEST_DATA_S3_BUCKET"
	envKey              = "TEST_DATA_S3_KEY"
	regionOptionalKey   = "AWS_DEFAULT_REGION"
	endpointKey         = "AWS_S3_ENDPOINT"
	accessKeyIDKey      = "AWS_ACCESS_KEY_ID"
	awsAccessKeyEnvName = "AWS_SECRET_ACCESS_KEY"

	// Git env vars
	envGitURL     = "TEST_DATA_GIT_URL"
	envGitRef     = "TEST_DATA_GIT_REF"
	envGitSubPath = "TEST_DATA_GIT_SUBPATH"

	defaultTimeout = 10 * time.Minute

	// S3 test-data download tuning (RHAI-139166). The AWS transfer manager
	// buffers one slice of PartSizeBytes per in-flight async write (its writer
	// queue holds up to 64 jobs) plus one per download worker (Concurrency), so
	// peak init-container memory is roughly (64 + Concurrency) * PartSizeBytes.
	// The SDK defaults (8 MiB part size, 5 workers) allow a ~552 MiB peak that
	// OOMKills the init container's 512Mi limit while staging ~1 GB offline
	// bundles. Pinning a 1 MiB part size with 2 workers bounds the peak at
	// ~66 MiB regardless of bundle size, so the 512Mi limit can stage any test
	// data up to the test-data volume size. PartSizeBytes is only the S3 range
	// size for downloads (the 5 MiB minimum applies to uploads), so a small
	// value is valid here.
	s3DownloadPartSizeBytes = 1 << 20 // 1 MiB download range / write slice
	s3DownloadConcurrency   = 2       // parallel range downloads
)

func resolveInitTimeout() (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(envInitTimeout))
	if raw == "" {
		return defaultTimeout, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", envInitTimeout, err)
	}
	if parsed <= 0 {
		return 0, fmt.Errorf("invalid %s: must be a positive duration", envInitTimeout)
	}
	return parsed, nil
}

// Paths and URL validation are package vars so unit tests can redirect mounts and
// exercise runGit against local file:// repos without writing under /.
var (
	scrtDir        = "/var/run/secrets/test-data"
	destDir        = runtimeenv.TestDataDir
	gitMetadataDir = runtimeenv.InitMetadataDir
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	if err := run(); err != nil {
		logger.Error("eval-runtime-init failed", "error", err)
		// Test-data init failures must leave a non-empty termination message so
		// eval-hub can surface timeout/init failures instead of an empty message=.
		reportInitFailure(err)
		os.Exit(1)
	}
	logger.Info("eval-runtime-init completed")
}

// run selects job-based staging when requested, otherwise preserving evaluation source precedence.
func run() error {
	if path := os.Getenv(shared.InitJobSpecPathEnv); path != "" {
		return runJobSources(path, shared.PostProcessorStagingRoot, shared.PostProcessorSecretRoot)
	}
	d := downloaderFromEnv()
	if strings.TrimSpace(d.source.HF.RepoID) != "" {
		return d.runHF()
	}
	if strings.TrimSpace(d.source.Git.URL) != "" {
		return d.runGit()
	}
	return d.runS3()
}

// s3TransferManagerOptions keeps the staging download bounded to the
// s3Download* memory budget (see the constants above and RHAI-139166).
func s3TransferManagerOptions(o *transfermanager.Options) {
	o.PartSizeBytes = s3DownloadPartSizeBytes
	o.Concurrency = s3DownloadConcurrency
}

// newS3TransferManager builds the transfer manager used to stage test data with
// the bounded-memory options above.
func newS3TransferManager(client *s3.Client) *transfermanager.Client {
	return transfermanager.New(client, s3TransferManagerOptions)
}

// runS3 downloads test data from S3 into destDir.
func (d downloader) runS3() error {
	bucket := strings.TrimSpace(d.source.S3.Bucket)
	keyPrefix := strings.TrimSpace(d.source.S3.Key)
	if bucket == "" || keyPrefix == "" {
		return fmt.Errorf("%s and %s are required", envBucket, envKey)
	}

	keyPrefix = strings.TrimPrefix(keyPrefix, "/")
	timeout, err := resolveInitTimeout()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	accessKey, err := d.readSecret(accessKeyIDKey)
	if err != nil {
		return fmt.Errorf("missing required secret %s: %w", accessKeyIDKey, err)
	}
	secretKey, err := d.readSecret(awsAccessKeyEnvName)
	if err != nil {
		return fmt.Errorf("missing required secret %s: %w", awsAccessKeyEnvName, err)
	}
	region, err := d.readSecret(regionOptionalKey)
	if err != nil {
		return fmt.Errorf("missing required secret %s: %w", regionOptionalKey, err)
	}
	endpoint, err := d.readSecret(endpointKey)
	if err != nil {
		return fmt.Errorf("missing required secret %s: %w", endpointKey, err)
	}

	cfg, err := loadAWSConfig(ctx, region, accessKey, secretKey)
	if err != nil {
		return err
	}

	client := s3.NewFromConfig(cfg, func(options *s3.Options) {
		if endpoint != "" {
			options.BaseEndpoint = aws.String(endpoint)
			options.UsePathStyle = true
		}
	})
	tm := newS3TransferManager(client)

	if err := os.MkdirAll(d.destDir, 0o750); err != nil {
		return fmt.Errorf("create dest dir: %w", err)
	}

	destRoot, err := os.OpenRoot(d.destDir)
	if err != nil {
		return fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = destRoot.Close() }()

	slog.Info("starting download", "bucket", bucket, "key", keyPrefix)

	paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(keyPrefix),
	})

	found := false
	var fileCount int64
	var totalBytes int64
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return wrapInitTimeout("s3 list objects", timeout, fmt.Errorf("list objects: %w", err))
		}
		for _, obj := range page.Contents {
			if obj.Key == nil || *obj.Key == "" {
				continue
			}
			if strings.HasSuffix(*obj.Key, "/") {
				continue
			}
			found = true
			written, err := downloadObject(ctx, tm, destRoot, bucket, keyPrefix, *obj.Key)
			if err != nil {
				return wrapInitTimeout("s3 download", timeout, err)
			}
			fileCount++
			totalBytes += written
		}
	}

	if !found {
		return fmt.Errorf("no objects found for s3://%s/%s", bucket, keyPrefix)
	}
	slog.Info("download complete", "files", fileCount, "mb", totalBytes/(1024*1024))
	return nil
}

// copyDirFromRoot copies the contents of srcRoot into dst, skipping the .git directory.
// All reads are confined by os.Root; destination writes use a second Root under dst.
func copyDirFromRoot(ctx context.Context, srcRoot *os.Root, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o750); err != nil {
		return err
	}
	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = dstRoot.Close() }()

	return fs.WalkDir(srcRoot.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		// fs.WalkDir yields slash-separated paths; reject escapes before opening.
		rel := filepath.FromSlash(p)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("repository contains path %q that escapes the clone root; refusing to copy", p)
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if d.IsDir() {
			return dstRoot.MkdirAll(rel, 0o750)
		}
		return copyFileBetweenRoots(ctx, srcRoot, dstRoot, rel)
	})
}

// copyFileBetweenRoots writes each file as 0600 (owner read/write only) and does not
// preserve the source mode, including the execute bit. That is intentional: evaluation
// test data is read by the adapter, not executed; OpenShift SCCs use static UIDs so
// owner-only perms remain readable by the job containers that share the pod UID.
func copyFileBetweenRoots(ctx context.Context, srcRoot, dstRoot *os.Root, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := dstRoot.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = copyWithContext(ctx, out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyWithContext(ctx context.Context, dst, src *os.File) (int64, error) {
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		nr, er := src.Read(buf)
		if nr > 0 {
			if err := ctx.Err(); err != nil {
				return written, err
			}
			nw, ew := dst.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
			}
			if ew != nil {
				return written, ew
			}
			if nw != nr {
				return written, io.ErrShortWrite
			}
		}
		if er != nil {
			if er == io.EOF {
				return written, nil
			}
			return written, er
		}
	}
}

func loadAWSConfig(ctx context.Context, region, accessKey, secretKey string) (aws.Config, error) {
	opts := []func(*config.LoadOptions) error{}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}

	if accessKey != "" && secretKey != "" {
		provider := credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")
		opts = append(opts, config.WithCredentialsProvider(provider))
	}

	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("load aws config: %w", err)
	}
	return cfg, nil
}

func downloadObject(ctx context.Context, tm *transfermanager.Client, destRoot *os.Root, bucket, prefix, key string) (int64, error) {
	rel, err := relativeDestPath(prefix, key)
	if err != nil {
		return 0, err
	}

	if dir := path.Dir(rel); dir != "." {
		if err := destRoot.MkdirAll(dir, 0o750); err != nil {
			return 0, fmt.Errorf("create dir for %q: %w", key, err)
		}
	}

	file, err := destRoot.Create(rel)
	if err != nil {
		return 0, fmt.Errorf("create file %q: %w", key, err)
	}
	defer func() { _ = file.Close() }()

	out, err := tm.DownloadObject(ctx, &transfermanager.DownloadObjectInput{
		Bucket:   aws.String(bucket),
		Key:      aws.String(key),
		WriterAt: file,
	})
	if err != nil {
		return 0, fmt.Errorf("download object %q: %w", key, err)
	}
	return aws.ToInt64(out.ContentLength), nil
}

func relativeDestPath(prefix, key string) (string, error) {
	rel := strings.TrimPrefix(key, prefix)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		rel = path.Base(key)
	}
	rel = filepath.FromSlash(rel)
	if rel == "." || rel == "/" {
		return "", errors.New("invalid object key for destination path")
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("object key escapes destination directory: %q", key)
	}
	return filepath.ToSlash(rel), nil
}

// readSecret reads a key from the mounted secret dir. Keys must be a single path
// segment; reads go through os.Root so they cannot escape scrtDir. Returns an
// error if the key is invalid, missing, or empty after trimming.
func (d downloader) readSecret(key string) (string, error) {
	if key == "" || key == "." || key == "/" || !filepath.IsLocal(key) || filepath.Base(key) != key {
		return "", fmt.Errorf("secret key %q contains path separators and is not allowed", key)
	}
	root, err := os.OpenRoot(d.scrtDir)
	if err != nil {
		return "", fmt.Errorf("secret key %q not found in mounted secret: %w", key, err)
	}
	defer func() { _ = root.Close() }()
	content, err := root.ReadFile(key)
	if err != nil {
		return "", fmt.Errorf("secret key %q not found in mounted secret: %w", key, err)
	}
	val := strings.TrimSpace(string(content))
	if val == "" {
		return "", fmt.Errorf("secret key %q is present but empty", key)
	}
	return val, nil
}

// readOptionalSecret reads a key from the mounted secret dir when present.
// Missing secret dir or key returns ("", nil) for optional credentials (e.g. HF token).
func (d downloader) readOptionalSecret(key string) (string, error) {
	if key == "" || key == "." || key == "/" || !filepath.IsLocal(key) || filepath.Base(key) != key {
		return "", fmt.Errorf("secret key %q contains path separators and is not allowed", key)
	}
	root, err := os.OpenRoot(d.scrtDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("open secret dir %q: %w", d.scrtDir, err)
	}
	defer func() { _ = root.Close() }()

	content, err := root.ReadFile(key)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(content)), nil
}
