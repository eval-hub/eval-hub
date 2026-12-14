package main

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	maxPolicyFileBytes = 256 * 1024
	maxExecStdinBytes  = 1024
	maxExecStdoutBytes = 4096
	maxKernelBytes     = 120
)

type config struct {
	Endpoint        string
	Workspace       string
	CACert          string
	TokenFile       string
	Image           string
	SandboxName     string
	PolicyFile      string
	Namespace       string // sandbox namespace for the PVC absence check; empty disables it
	Kubectl         string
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
			result.Detail = err.Error()
		} else {
			result.Detail = result.Detail + ": " + err.Error()
		}
	}
	return result
}

func (h *harness) skip(name string, reason string) checkResult {
	return checkResult{Name: name, Status: "skipped", Detail: reason}
}

type harness struct {
	cfg       config
	gw        gatewayClient
	pveLister func(ctx context.Context) ([]string, error)
}

func newHarness(cfg config, gw gatewayClient) *harness {
	return &harness{cfg: cfg, gw: gw}
}
