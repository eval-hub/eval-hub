package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

const maxTokenFileBytes = 4096

func envOr(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok && value != "" {
		return value
	}
	return fallback
}

type cliConfig struct {
	config
	EvidencePath string
	AllowMutable bool
	DryRun       bool
}

func resolveTransport(endpoint, caCert string, noAuth bool) (string, []string) {
	var problems []string
	address, plaintext := strings.CutPrefix(endpoint, "http://")
	if !plaintext {
		address = strings.TrimPrefix(endpoint, "https://")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		problems = append(problems, fmt.Sprintf("--endpoint %q must be host:port, https://host:port or http://host:port", endpoint))
	}
	if plaintext {
		if caCert != "" {
			problems = append(problems, "--ca-cert is meaningless with plaintext http:// endpoints")
		}
		if !noAuth {
			problems = append(problems, "--no-auth is required with plaintext http:// endpoints (the SDK refuses tokens without transport security)")
		}
		return "plaintext", problems
	}
	if caCert == "" {
		problems = append(problems, "--ca-cert (or OPENSHELL_CA_CERT) is required for TLS endpoints")
	}
	return "tls", problems
}

func parseFlags(args []string) (cliConfig, error) {
	cli := cliConfig{config: defaultConfig()}
	cfg := &cli.config
	fs := flag.NewFlagSet("reference-agent-launcher", flag.ContinueOnError)

	fs.StringVar(&cfg.Benchmark, "benchmark", envOr("LAUNCHER_BENCHMARK", ""), "agent-local-lookup or agent-remote-lookup (env LAUNCHER_BENCHMARK); required")
	fs.StringVar(&cfg.Endpoint, "endpoint", envOr("OPENSHELL_ENDPOINT", ""), "gateway address, host:port (env OPENSHELL_ENDPOINT); required")
	fs.StringVar(&cfg.Workspace, "workspace", envOr("OPENSHELL_WORKSPACE", ""), "OpenShell workspace name (env OPENSHELL_WORKSPACE); required")
	fs.StringVar(&cfg.CACert, "ca-cert", envOr("OPENSHELL_CA_CERT", ""), "path to the gateway CA bundle PEM (env OPENSHELL_CA_CERT); verification is never disabled")
	fs.StringVar(&cfg.TokenFile, "token-file", envOr("OPENSHELL_TOKEN_FILE", ""), "path to a file containing the bearer token (env OPENSHELL_TOKEN_FILE)")
	fs.BoolVar(&cfg.NoAuth, "no-auth", false, "connect without credentials against a development gateway; recorded as auth=none (never for qualification)")
	fs.StringVar(&cfg.Image, "image", envOr("LAUNCHER_IMAGE", ""), "workload image; must be digest-pinned (env LAUNCHER_IMAGE); required")
	fs.BoolVar(&cli.AllowMutable, "allow-mutable-image", false, "accept a non-digest-pinned image reference (development only; recorded in evidence)")
	fs.StringVar(&cfg.ModelURL, "model-url", envOr("REFERENCE_AGENT_MODEL_URL", ""), "approved model endpoint, HTTPS (env REFERENCE_AGENT_MODEL_URL); required")
	fs.StringVar(&cfg.LookupURL, "lookup-url", envOr("REFERENCE_AGENT_LOOKUP_URL", ""), "approved lookup service endpoint, HTTPS (env REFERENCE_AGENT_LOOKUP_URL); required for agent-remote-lookup, forbidden for agent-local-lookup")
	fs.StringVar(&cfg.SandboxName, "sandbox-name", envOr("LAUNCHER_SANDBOX_NAME", ""), "sandbox name; default launch-<random>")
	fs.StringVar(&cfg.PolicyFile, "policy-file", envOr("LAUNCHER_POLICY_FILE", ""), "native JSON or YAML policy attached at creation; evidence records path and SHA-256 only; required unless --allow-no-policy is set")
	fs.BoolVar(&cfg.AllowNoPolicy, "allow-no-policy", false, "development only: run without attaching a policy; the run is marked non_qualifying in evidence and can never pass")
	fs.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "overall deadline for the run (e.g. 5m)")
	fs.DurationVar(&cfg.PolicyTimeout, "policy-timeout", cfg.PolicyTimeout, "deadline for the policy to become active (e.g. 2m)")
	fs.DurationVar(&cfg.PollInterval, "poll-interval", cfg.PollInterval, "poll interval for waits (e.g. 2s)")
	fs.DurationVar(&cfg.ReadyTimeout, "ready-timeout", cfg.ReadyTimeout, "deadline for sandbox readiness and for deletion absence (e.g. 3m)")
	fs.DurationVar(&cfg.ExecTimeout, "exec-timeout", cfg.ExecTimeout, "deadline for the agent exec (e.g. 330s; the agent itself stops after 300s)")
	fs.StringVar(&cli.EvidencePath, "evidence", envOr("LAUNCHER_EVIDENCE", filepath.Join("bin", "qualification", "reference-agent-launcher.json")), "evidence JSON output path")
	fs.BoolVar(&cli.DryRun, "dry-run", false, "print the planned run as JSON and exit without contacting any gateway")

	if err := fs.Parse(args); err != nil {
		return cli, err
	}
	if cli.DryRun {
		return cli, nil
	}

	var problems []string
	if cfg.Benchmark != benchmarkLocal && cfg.Benchmark != benchmarkRemote {
		problems = append(problems, "--benchmark must be agent-local-lookup or agent-remote-lookup")
	}
	if cfg.Endpoint == "" {
		problems = append(problems, "--endpoint (or OPENSHELL_ENDPOINT) is required")
	} else {
		var transportProblems []string
		cfg.Transport, transportProblems = resolveTransport(cfg.Endpoint, cfg.CACert, cfg.NoAuth)
		problems = append(problems, transportProblems...)
	}
	if cfg.Workspace == "" {
		problems = append(problems, "--workspace (or OPENSHELL_WORKSPACE) is required")
	}
	if cfg.Image == "" {
		problems = append(problems, "--image (or LAUNCHER_IMAGE) is required")
	} else if !cli.AllowMutable && !imagePinned(cfg.Image) {
		problems = append(problems, "--image must be digest-pinned (name@sha256:…); pass --allow-mutable-image only for development")
	}
	if cfg.ModelURL == "" {
		problems = append(problems, "--model-url (or REFERENCE_AGENT_MODEL_URL) is required")
	} else if !endpointAllowed(cfg.ModelURL) {
		problems = append(problems, "--model-url must be HTTPS (or HTTP on loopback)")
	}
	if cfg.Benchmark == benchmarkRemote {
		if cfg.LookupURL == "" {
			problems = append(problems, "--lookup-url (or REFERENCE_AGENT_LOOKUP_URL) is required for agent-remote-lookup")
		} else if !endpointAllowed(cfg.LookupURL) {
			problems = append(problems, "--lookup-url must be HTTPS (or HTTP on loopback)")
		}
	} else if cfg.LookupURL != "" {
		problems = append(problems, "--lookup-url must be empty for agent-local-lookup (the fixture is compiled into the binary)")
	}

	output, err := os.Stat(cli.EvidencePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, fmt.Sprintf("--evidence: %v", err))
	} else if output != nil && output.IsDir() {
		problems = append(problems, "--evidence must name a file, not a directory")
	}
	checkInput := func(flag, path string) {
		if path == "" {
			return
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			problems = append(problems, fmt.Sprintf("%s %q is not a readable file", flag, path))
		} else if output != nil && os.SameFile(output, info) {
			problems = append(problems, "--evidence must be separate from "+flag)
		}
	}
	checkInput("--ca-cert", cfg.CACert)
	checkInput("--policy-file", cfg.PolicyFile)
	if !cfg.NoAuth {
		if cfg.TokenFile == "" {
			problems = append(problems, "--token-file (or OPENSHELL_TOKEN_FILE) is required unless --no-auth is set explicitly")
		}
		checkInput("--token-file", cfg.TokenFile)
	}
	if cfg.PolicyFile == "" && !cfg.AllowNoPolicy {
		problems = append(problems, "--policy-file (or LAUNCHER_POLICY_FILE) is required for qualification; pass --allow-no-policy only for development runs (the run is then marked non_qualifying and can never pass)")
	}
	if cfg.Timeout <= 0 || cfg.ExecTimeout <= 0 {
		problems = append(problems, "timeouts must be positive")
	}
	if cfg.PolicyTimeout <= 0 || cfg.ReadyTimeout <= 0 || cfg.PollInterval <= 0 {
		problems = append(problems, "durations must be positive")
	}
	if cfg.ExecTimeout >= cfg.Timeout {
		problems = append(problems, "--exec-timeout must be shorter than --timeout (the exec shares the run deadline)")
	}
	if len(problems) > 0 {
		return cli, errors.New(strings.Join(problems, "; "))
	}
	return cli, nil
}
