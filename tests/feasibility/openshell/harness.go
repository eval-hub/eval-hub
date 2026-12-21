package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
	"github.com/google/uuid"

	"github.com/eval-hub/eval-hub/internal/openshellpolicy"
)

const (
	maxExecStdinBytes  = 1024
	maxExecOutputBytes = 4096
	maxKernelBytes     = 120
)

type config struct {
	Endpoint        string
	Workspace       string
	DeniedWorkspace string
	CACert          string
	TokenFile       string
	Image           string
	SandboxName     string
	PolicyFile      string
	Namespace       string // sandbox namespace for the PVC absence check; empty disables it
	Kubectl         string
	KubeContext     string
	Timeout         time.Duration
	PolicyTimeout   time.Duration
	PollInterval    time.Duration
	ReadyTimeout    time.Duration
	RequireNonAdmin bool
	Transport       string // "tls" (default) or "plaintext" (http:// endpoints, development gateways only)
	NoAuth          bool   // connect without credentials; development gateways only
}

func defaultConfig() config {
	return config{
		Image:           "registry.access.redhat.com/ubi9/ubi-minimal:latest",
		Kubectl:         "kubectl",
		Timeout:         5 * time.Minute,
		PolicyTimeout:   2 * time.Minute,
		PollInterval:    2 * time.Second,
		ReadyTimeout:    3 * time.Minute,
		RequireNonAdmin: true,
	}
}

func shortSandboxName() string {
	id := uuid.NewString()
	return "feas-" + strings.ReplaceAll(id[:8], "-", "")
}

// Only harness-authored diagnostics may include text in shared evidence.
// Remote messages, wrapped errors and decoder paths can contain policy data.
type checkError string

func (e checkError) Error() string { return string(e) }

func failureDetail(err error) string {
	if local, ok := errors.AsType[checkError](err); ok {
		return string(local)
	}
	if local, ok := errors.AsType[openshellpolicy.Error](err); ok {
		return string(local)
	}
	if status, ok := errors.AsType[*types.StatusError](err); ok {
		return status.Code.String()
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "operation failed"
	}
}

func (h *harness) record(name string, start time.Time, err error, detail string) checkResult {
	result := checkResult{
		Name:       name,
		DurationMS: time.Since(start).Milliseconds(),
		Detail:     detail,
	}
	if err == nil {
		result.Status = "pass"
	} else {
		result.Status = "fail"
		if result.Detail == "" {
			result.Detail = failureDetail(err)
		} else {
			result.Detail = result.Detail + ": " + failureDetail(err)
		}
	}
	return result
}

func (h *harness) skip(name string, reason string) checkResult {
	return checkResult{Name: name, Status: "skipped", Detail: reason}
}

type harness struct {
	cfg  config
	gw   gatewayClient
	list func(ctx context.Context, resource string) ([]string, error)
}

func newHarness(cfg config, gw gatewayClient) *harness {
	h := &harness{cfg: cfg, gw: gw}
	if cfg.Namespace != "" {
		h.list = cfg.kubectlList
	}
	return h
}
