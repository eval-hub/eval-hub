package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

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

func dryRunPlan(cli cliConfig) map[string]any {
	cfg := cli.config
	name := cfg.SandboxName
	if name == "" {
		name = "launch-<random>"
	}
	transport := "tls"
	if strings.HasPrefix(cfg.Endpoint, "http://") {
		transport = "plaintext (development gateways only)"
	}
	env := map[string]any{"REFERENCE_AGENT_MODEL_URL": "set"}
	if cfg.Benchmark == benchmarkRemote {
		env["REFERENCE_AGENT_LOOKUP_URL"] = "set"
	}
	plan := map[string]any{
		"schema":        "evalhub.reference-agent.launcher-plan/v1",
		"benchmark":     cfg.Benchmark,
		"workspace":     cfg.Workspace,
		"endpoint":      cfg.Endpoint,
		"transport":     transport,
		"image":         cfg.Image,
		"image_pinned":  imagePinned(cfg.Image) || cli.AllowMutable,
		"allow_mutable": cli.AllowMutable,
		"sandbox":       name,
		"auth":          map[string]any{"token_file_set": cfg.TokenFile != "", "no_auth": cfg.NoAuth},
		"command":       []string{agentBinary},
		"env":           env,
		"checks": []string{
			"versions: gateway health, version, drivers/extensions and caller identity",
			"create: idle sandbox (sleep infinity), wait Ready (deadline " + cfg.ReadyTimeout.String() + ")",
			"policy: verify effective source, version and hash before and after exec (activation deadline " + cfg.PolicyTimeout.String() + ")",
			"exec: " + agentBinary + " with the benchmark job on stdin; policy re-verified afterwards (deadline " + cfg.ExecTimeout.String() + ")",
			"delete: delete sandbox, poll Get and confirm absence in the workspace sandbox list (deadline " + cfg.ReadyTimeout.String() + ")",
		},
		"request_ids": map[string]string{"mode": requestIDMode},
	}
	if cfg.PolicyFile != "" {
		plan["policy_file"] = cfg.PolicyFile
	}
	return plan
}

func writeEvidenceFile(path string, payload []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	// Replace the destination atomically with a private temporary file: a
	// pre-existing evidence file may be world-readable, so permissions are
	// set before the contents are written and the rename enforces 0600.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".launcher-evidence-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op once renamed
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func Main() int {
	cli, err := parseFlags(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "usage error: %v\n", err)
		return 2
	}
	if cli.DryRun {
		payload, err := json.MarshalIndent(dryRunPlan(cli), "", "  ")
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
		// The SDK applies Timeout only to unary RPCs without their own
		// deadline (an interceptor on each unary call). Exec is a stream and
		// uses the context passed to it, so Timeout backstops unary calls
		// without capping the agent's execution budget.
		Timeout: cfg.Timeout,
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

	l := newLauncher(cfg, newSDKGateway(client))

	// Interrupt the run while leaving its bounded cleanup contexts intact.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	ev := l.Run(runCtx)

	payload, err := json.MarshalIndent(ev, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal evidence: %v\n", err)
		return 1
	}
	payload = append(payload, '\n')
	if err := writeEvidenceFile(cli.EvidencePath, payload); err != nil {
		fmt.Fprintf(os.Stderr, "write evidence: %v\n", err)
		return 1
	}

	name := "<not created>"
	if ev.Sandbox != nil {
		name = ev.Sandbox.Name
	}
	fmt.Fprintf(os.Stderr, "reference-agent launcher run %s: overall=%s evidence=%s\n", name, ev.Overall, cli.EvidencePath)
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
