package main

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
)

// TestS3TransferManagerBoundsTransferBuffers keeps estimated S3 part-buffer
// capacity below the budget for RHAI-139166.
func TestS3TransferManagerBoundsTransferBuffers(t *testing.T) {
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
