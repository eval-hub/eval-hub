package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
)

func readToken(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds %d bytes", maxTokenFileBytes)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", fmt.Errorf("token file is empty")
	}
	return token, nil
}

func dryRunPlan(cfg config) map[string]any {
	name := cfg.SandboxName
	if name == "" {
		name = "feas-<random>"
	}
	transport := "tls"
	if strings.HasPrefix(cfg.Endpoint, "http://") {
		transport = "plaintext (development gateways only)"
	}
	plan := map[string]any{
		"schema":            "evalhub.openshell-feasibility.plan/v1",
		"workspace":         cfg.Workspace,
		"denied_workspace":  cfg.DeniedWorkspace,
		"require_non_admin": cfg.RequireNonAdmin,
		"endpoint":          cfg.Endpoint,
		"transport":         transport,
		"image":             cfg.Image,
		"sandbox":           name,
		"auth":              map[string]any{"token_file_set": cfg.TokenFile != "", "no_auth": cfg.NoAuth},
		"checks": []string{
			"versions: health, gateway info (drivers/extensions), caller identity and configured workspace checks",
			"create: idle sandbox (sleep infinity), wait Ready (deadline " + cfg.ReadyTimeout.String() + ")",
			"policy: verify effective source, version and hash before and after exec (activation deadline " + cfg.PolicyTimeout.String() + ")",
			"exec: bounded JSON round trip via cat (<=1024 B in, <=4096 B out) and uname -srm",
			"delete: delete sandbox, poll Get and confirm absence in the workspace sandbox list (deadline " + cfg.ReadyTimeout.String() + ")",
			"storage: verify live sandbox placement and compare PVCs before create and after cleanup (skipped without --sandbox-namespace)",
		},
		"request_ids": map[string]string{"mode": requestIDMode},
	}
	if cfg.PolicyFile != "" {
		plan["policy_file"] = cfg.PolicyFile
	}
	if cfg.Namespace != "" {
		plan["sandbox_namespace"] = cfg.Namespace
		plan["kube_context"] = cfg.KubeContext
	}
	return plan
}

func (cfg config) kubectlList(ctx context.Context, resource string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	field := "name"
	if resource == "pods" {
		field = `labels.openshell\.ai/sandbox-id`
	}
	cmd := exec.CommandContext(ctx, cfg.Kubectl, "--context", cfg.KubeContext, "-n", cfg.Namespace,
		"get", resource, "-o", "jsonpath={.items[*].metadata."+field+"}")
	cmd.WaitDelay = time.Second // A wrapper's children may keep the output pipes open.
	out, err := cmd.Output()
	if err != nil {
		return nil, checkError("kubectl failed to list " + resource)
	}
	return strings.Fields(string(out)), nil
}

func (ev evidence) sandboxRef() string {
	if ev.Sandbox != nil {
		return ev.Sandbox.Name
	}
	return "<not created>"
}

func Main() int {
	cli, err := parseFlags(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "usage error: %v\n", err)
		return 2
	}
	if cli.DryRun {
		payload, err := json.MarshalIndent(dryRunPlan(cli.config), "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "dry-run plan: %v\n", err)
			return 2
		}
		fmt.Println(string(payload))
		return 0
	}

	cfg := cli.config

	var auth v1.AuthProvider
	if cfg.NoAuth {
		// Development gateways only (recorded as auth=none in evidence).
		auth = v1.NoAuth()
	} else {
		token, err := readToken(cfg.TokenFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read token file: %v\n", err)
			return 2
		}
		auth = v1.StaticToken(token)
	}

	clientCfg := v1.Config{
		Address: cfg.Endpoint,
		Auth:    auth,
		Timeout: cfg.ReadyTimeout,
	}
	if cfg.Transport != "plaintext" {
		clientCfg.TLS = &v1.TLSConfig{CAFile: cfg.CACert}
	}
	client, err := v1.NewClient(clientCfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect to gateway: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	h := newHarness(cfg, newSDKGateway(client))

	// Interrupt the run while leaving its bounded cleanup contexts intact.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	ev := h.Run(runCtx)

	if err := os.MkdirAll(filepath.Dir(cli.EvidencePath), 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "create evidence directory: %v\n", err)
		return 1
	}
	payload, err := json.MarshalIndent(ev, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal evidence: %v\n", err)
		return 1
	}
	payload = append(payload, '\n')

	// Replace the destination atomically with a private temporary file: a
	// pre-existing evidence file may be world-readable, and os.WriteFile's
	// mode argument only applies at creation time, so permissions are set
	// before the contents are written and the rename enforces 0600.
	tmp, err := os.CreateTemp(filepath.Dir(cli.EvidencePath), ".openshell-evidence-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temporary evidence file: %v\n", err)
		return 1
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op once renamed
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		fmt.Fprintf(os.Stderr, "set evidence file permissions: %v\n", err)
		return 1
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		fmt.Fprintf(os.Stderr, "write evidence to %s: %v\n", cli.EvidencePath, err)
		return 1
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		fmt.Fprintf(os.Stderr, "sync evidence file: %v\n", err)
		return 1
	}
	if err := tmp.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "close evidence file: %v\n", err)
		return 1
	}
	if err := os.Rename(tmpName, cli.EvidencePath); err != nil {
		fmt.Fprintf(os.Stderr, "replace evidence file %s: %v\n", cli.EvidencePath, err)
		return 1
	}

	fmt.Fprintf(os.Stderr, "feasibility run %s: overall=%s evidence=%s\n", ev.sandboxRef(), ev.Overall, cli.EvidencePath)
	for _, check := range ev.Checks {
		fmt.Fprintf(os.Stderr, "  %-8s %-6s %dms %s\n", check.Name, check.Status, check.DurationMS, check.Detail)
	}
	if ev.Overall != "pass" {
		return 1
	}
	return 0
}

func main() {
	os.Exit(Main())
}
