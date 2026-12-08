package main

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
)

// TestS3TransferManagerBoundsPeakMemory guards RHAI-139166. The init container
// was OOMKilled (512Mi limit) while staging ~1 GB S3 bundles because the AWS
// transfer manager buffers one PartSizeBytes slice per async-writer queue slot
// (the SDK's jobQueueDepth is 64) plus one per download worker (Concurrency).
// With the defaults (8 MiB parts, 5 workers) the peak is ~(64+5)*8 MiB = ~552
// MiB, over the limit. The tuning must keep the peak well under it.
func TestS3TransferManagerBoundsPeakMemory(t *testing.T) {
	var opts transfermanager.Options
	s3TransferManagerOptions(&opts)

	if opts.PartSizeBytes != s3DownloadPartSizeBytes {
		t.Errorf("PartSizeBytes = %d, want %d", opts.PartSizeBytes, s3DownloadPartSizeBytes)
	}
	if opts.Concurrency != s3DownloadConcurrency {
		t.Errorf("Concurrency = %d, want %d", opts.Concurrency, s3DownloadConcurrency)
	}

	// transfermanager's async-writer queue depth (jobQueueDepth) is 64. Keep the
	// worst-case buffering well below the 512Mi init-container limit so bundles
	// up to the test-data volume size stage without OOMKilling.
	const (
		sdkAsyncWriterQueueDepth = 64
		peakBudgetBytes          = 128 << 20 // 128 MiB
	)
	peak := (int64(sdkAsyncWriterQueueDepth) + int64(opts.Concurrency)) * opts.PartSizeBytes
	if peak > peakBudgetBytes {
		t.Fatalf("peak staging buffer %d bytes exceeds budget %d bytes; reduce PartSizeBytes/Concurrency",
			peak, peakBudgetBytes)
	}
}
