// Package main implements the OpenShell feasibility harness used to qualify
// the sandbox execution path on the target OpenShift installation
// (RHAI-152030). See README.md for the checks and the evidence contract.
package main

import (
	"context"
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

	Create(ctx context.Context, workspace, name string, spec *types.SandboxSpec, labels map[string]string) (*types.Sandbox, error)
	WaitReady(ctx context.Context, workspace, name string, pollInterval time.Duration) (*types.Sandbox, error)
	Get(ctx context.Context, workspace, name string) (*types.Sandbox, error)
	PolicyStatus(ctx context.Context, workspace, name string) (*types.PolicyStatusResult, error)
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

func (g *sdkGateway) Exec(ctx context.Context, workspace, name string, command []string, stdin []byte) (*types.ExecResult, error) {
	return g.client.Exec().Run(ctx, workspace, name, command, v1.ExecOptions{
		NoLoginShell: true,
		Stdin:        stdin,
	})
}

func (g *sdkGateway) Delete(ctx context.Context, workspace, name string) (*types.DeletionResult, error) {
	return g.client.Sandboxes().Delete(ctx, workspace, name)
}

// isNotFound reports whether err is the gateway's not-found error. The real
// client uses the SDK predicate; tests substitute their own.
var isNotFound = v1.IsNotFound
