// Package main implements the reference-agent qualification launcher used to
// run one fixed benchmark (agent-local-lookup or agent-remote-lookup) inside
// a fresh OpenShell sandbox on the target installation. It creates an idle
// sandbox, verifies the active policy before executing, execs
// /app/reference-agent once, validates the bounded result document, and
// deletes the sandbox with proof of absence. See README.md for the evidence
// contract and the qualification blockers.
package main

import (
	"context"
	"errors"
	"io"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

const (
	// maxStdoutBytes bounds the agent's result stream. The agent itself caps
	// its document at 16 KiB plus one trailing newline.
	maxStdoutBytes = 16*1024 + 1
	// maxStderrBytes bounds captured diagnostics; contents are never recorded.
	maxStderrBytes = 4096
)

// gatewayClient abstracts the SDK surface the launcher uses so the ordered
// stages can be unit-tested without a live gateway. The real implementation
// wraps *v1.Client; tests substitute a stub.
type gatewayClient interface {
	HealthCheck(ctx context.Context) (*types.HealthResult, error)
	GatewayInfo(ctx context.Context) (*types.GatewayInfo, error)
	CurrentUser(ctx context.Context) (*types.CurrentUser, error)
	ListSandboxes(workspace string) (*v1.Pager[*types.Sandbox], error)

	Create(ctx context.Context, workspace, name string, spec *types.SandboxSpec, labels map[string]string) (*types.Sandbox, error)
	WaitReady(ctx context.Context, workspace, name string, pollInterval time.Duration) (*types.Sandbox, error)
	Get(ctx context.Context, workspace, name string) (*types.Sandbox, error)
	PolicyStatus(ctx context.Context, workspace, name string) (*types.PolicyStatusResult, error)
	SandboxConfig(ctx context.Context, workspace, name string) (*types.SandboxConfig, error)
	Exec(ctx context.Context, workspace, name string, command []string, env map[string]string, stdin []byte) (*types.ExecResult, error)
	Delete(ctx context.Context, workspace, name string) (*types.DeletionResult, error)
}

// sdkGateway is the production gatewayClient backed by the pinned Go SDK.
type sdkGateway struct {
	client *v1.Client
}

func newSDKGateway(client *v1.Client) *sdkGateway {
	return &sdkGateway{client: client}
}

func (g *sdkGateway) HealthCheck(ctx context.Context) (*types.HealthResult, error) {
	return g.client.Health().Check(ctx)
}

func (g *sdkGateway) GatewayInfo(ctx context.Context) (*types.GatewayInfo, error) {
	return g.client.Health().GetGatewayInfo(ctx)
}

func (g *sdkGateway) CurrentUser(ctx context.Context) (*types.CurrentUser, error) {
	return g.client.Health().GetCurrentUser(ctx)
}

func (g *sdkGateway) ListSandboxes(workspace string) (*v1.Pager[*types.Sandbox], error) {
	return g.client.Sandboxes().List(workspace)
}

func (g *sdkGateway) Create(ctx context.Context, workspace, name string, spec *types.SandboxSpec, labels map[string]string) (*types.Sandbox, error) {
	if len(labels) > 0 {
		return g.client.Sandboxes().Create(ctx, workspace, name, spec, v1.WithLabels(labels))
	}
	return g.client.Sandboxes().Create(ctx, workspace, name, spec)
}

func (g *sdkGateway) WaitReady(ctx context.Context, workspace, name string, pollInterval time.Duration) (*types.Sandbox, error) {
	return g.client.Sandboxes().WaitReady(ctx, workspace, name,
		v1.WaitOptions{PollInterval: pollInterval})
}

func (g *sdkGateway) Get(ctx context.Context, workspace, name string) (*types.Sandbox, error) {
	return g.client.Sandboxes().Get(ctx, workspace, name)
}

func (g *sdkGateway) PolicyStatus(ctx context.Context, workspace, name string) (*types.PolicyStatusResult, error) {
	return g.client.Policy().GetStatus(ctx, workspace, name)
}

func (g *sdkGateway) SandboxConfig(ctx context.Context, workspace, name string) (*types.SandboxConfig, error) {
	return g.client.Config().GetSandbox(ctx, workspace, name)
}

func (g *sdkGateway) Exec(ctx context.Context, workspace, name string, command []string, env map[string]string, stdin []byte) (*types.ExecResult, error) {
	stream, err := g.client.Exec().Stream(ctx, workspace, name, command, v1.ExecOptions{
		NoLoginShell: true,
		Stdin:        stdin,
		Env:          env,
	})
	if err != nil {
		return nil, err
	}
	return collectExec(stream)
}

// collectExec bounds each stream independently. On overflow the stream is
// closed without calling ExitCode, which would drain it.
func collectExec(stream v1.ExecStream) (*types.ExecResult, error) {
	defer func() { _ = stream.Close() }()
	result := &types.ExecResult{}
	for {
		chunk, err := stream.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		var limit int
		var dst *[]byte
		switch chunk.Stream {
		case types.StreamStdout:
			limit, dst = maxStdoutBytes, &result.Stdout
		case types.StreamStderr:
			limit, dst = maxStderrBytes, &result.Stderr
		default:
			return nil, checkError("unknown exec stream")
		}
		if len(chunk.Data) > limit-len(*dst) {
			return nil, checkError("exec " + string(chunk.Stream) + " exceeds byte limit")
		}
		*dst = append(*dst, chunk.Data...)
	}
	code, err := stream.ExitCode()
	if err != nil {
		return nil, err
	}
	result.ExitCode = code
	return result, nil
}

func (g *sdkGateway) Delete(ctx context.Context, workspace, name string) (*types.DeletionResult, error) {
	return g.client.Sandboxes().Delete(ctx, workspace, name)
}

// isNotFound reports whether err is the gateway's not-found error. The real
// client uses the SDK predicate; tests substitute their own.
var isNotFound = v1.IsNotFound
