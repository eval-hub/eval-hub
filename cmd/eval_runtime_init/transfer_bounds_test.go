package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
)

// TestS3TransferManagerBoundsTransferBuffers keeps estimated S3 part-buffer
// capacity below the budget for RHAI-139166.
func TestS3TransferManagerBoundsTransferBuffers(t *testing.T) {
	// These counts come from transfermanager's private async writer. Recheck
	// them when the selected version changes or the module is replaced.
	// v0.6.9 re-audited 2026-12-18: internal/io/async_writer_at.go is identical
	// to v0.6.6 (jobQueueDepth 64, numWriteWorkers 32); the v0.6.7-v0.6.9
	// changelogs list dependency-only updates (smithy-go, SDK modules, minimum
	// Go 1.25).
	const auditedVersion = "v0.6.9"
	output, err := exec.Command("go", "list", "-m", "-f", "{{.Version}}{{with .Replace}} (replaced){{end}}",
		"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager").CombinedOutput()
	if err != nil {
		t.Fatalf("resolve S3 transfer manager version: %v\n%s", err, output)
	}
	if version := strings.TrimSpace(string(output)); version != auditedVersion {
		t.Fatalf("S3 transfer manager is %q, audited %q: recheck the async writer queue depth, worker count, and buffer estimates",
			version, auditedVersion)
	}

	var opts transfermanager.Options
	s3TransferManagerOptions(&opts)

	if opts.PartSizeBytes != s3DownloadPartSizeBytes {
		t.Errorf("PartSizeBytes = %d, want %d", opts.PartSizeBytes, s3DownloadPartSizeBytes)
	}
	if opts.Concurrency != s3DownloadConcurrency {
		t.Errorf("Concurrency = %d, want %d", opts.Concurrency, s3DownloadConcurrency)
	}

	// Include queued writes, active writes, and download workers in the
	// estimate. The budget covers part buffers only.
	const (
		sdkAsyncWriterQueueDepth = 64
		sdkAsyncWriteWorkers     = 32
		peakBudgetBytes          = 128 << 20 // 128 MiB
	)
	bufferCount := sdkAsyncWriterQueueDepth + sdkAsyncWriteWorkers + opts.Concurrency
	peak := int64(bufferCount) * opts.PartSizeBytes
	if peak > peakBudgetBytes {
		t.Fatalf("peak staging buffer %d bytes exceeds budget %d bytes; reduce PartSizeBytes/Concurrency",
			peak, peakBudgetBytes)
	}
}
