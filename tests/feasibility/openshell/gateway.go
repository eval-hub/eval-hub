// Package main implements the OpenShell feasibility harness used to qualify
// the sandbox execution path on the target OpenShift installation
// (RHAI-152030). See README.md for the checks and the evidence contract.
package main

import (
	"context"
	"errors"
	"io"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// gatewayClient abstracts the SDK surface the harness uses so the ordered
// checks can be unit-tested without a live gateway. The real implementation
// wraps *v1.Client; tests substitute a stub.
type gatewayClient interface {
	HealthCheck(ctx context.Context) (*types.HealthResult, error)
	GatewayInfo(ctx context.Context) (*types.GatewayInfo, error)
	CurrentUser(ctx context.Context) (*types.CurrentUser, error)
	ListSandboxes(workspace string) (*v1.Pager[*types.Sandbox], error)
	ListMembers(workspace string) (*v1.Pager[*types.WorkspaceMember], error)

	Create(ctx context.Context, workspace, name string, spec *types.SandboxSpec, labels map[string]string) (*types.Sandbox, error)
	WaitReady(ctx context.Context, workspace, name string, pollInterval time.Duration) (*types.Sandbox, error)
	Get(ctx context.Context, workspace, name string) (*types.Sandbox, error)
	PolicyStatus(ctx context.Context, workspace, name string) (*types.PolicyStatusResult, error)
	SandboxConfig(ctx context.Context, workspace, name string) (*types.SandboxConfig, error)
	Exec(ctx context.Context, workspace, name string, command []string, stdin []byte) (*types.ExecResult, error)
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

func (g *sdkGateway) ListMembers(workspace string) (*v1.Pager[*types.WorkspaceMember], error) {
	return g.client.Workspaces().ListMembers(workspace)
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

func (g *sdkGateway) ListSandboxes(workspace string) (*v1.Pager[*types.Sandbox], error) {
	return g.client.Sandboxes().List(workspace)
}

func (g *sdkGateway) PolicyStatus(ctx context.Context, workspace, name string) (*types.PolicyStatusResult, error) {
	return g.client.Policy().GetStatus(ctx, workspace, name)
}

func (g *sdkGateway) SandboxConfig(ctx context.Context, workspace, name string) (*types.SandboxConfig, error) {
	return g.client.Config().GetSandbox(ctx, workspace, name)
}

func (g *sdkGateway) Exec(ctx context.Context, workspace, name string, command []string, stdin []byte) (*types.ExecResult, error) {
	stream, err := g.client.Exec().Stream(ctx, workspace, name, command, v1.ExecOptions{
		NoLoginShell: true,
		Stdin:        stdin,
	})
	if err != nil {
		return nil, err
	}
	return collectExec(stream)
}

// Close cancels the SDK stream. On overflow, never call ExitCode: it would
// drain the remaining events before returning.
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
		var dst *[]byte
		switch chunk.Stream {
		case types.StreamStdout:
			dst = &result.Stdout
		case types.StreamStderr:
			dst = &result.Stderr
		default:
			return nil, checkError("unknown exec stream")
		}
		if len(chunk.Data) > maxExecOutputBytes-len(*dst) {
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
