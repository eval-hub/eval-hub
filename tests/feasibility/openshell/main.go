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
	DryRun       bool
}

// resolveTransport validates the endpoint and its transport against the
// credential flags. Plaintext (http://) is for development gateways only: it
// requires --no-auth, forbids --ca-cert and is recorded in the evidence.
// https:// and bare host:port both use verified TLS; a CA bundle is mandatory
// there.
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
	fs := flag.NewFlagSet("openshell-feasibility", flag.ContinueOnError)

	fs.StringVar(&cfg.Endpoint, "endpoint", envOr("OPENSHELL_ENDPOINT", ""), "gateway address, host:port (env OPENSHELL_ENDPOINT); required")
	fs.StringVar(&cfg.Workspace, "workspace", envOr("OPENSHELL_WORKSPACE", ""), "OpenShell workspace name (env OPENSHELL_WORKSPACE); required")
	fs.StringVar(&cfg.DeniedWorkspace, "denied-workspace", envOr("OPENSHELL_DENIED_WORKSPACE", ""), "separate control workspace that must deny this caller (required for non-admin verification)")
	fs.StringVar(&cfg.CACert, "ca-cert", envOr("OPENSHELL_CA_CERT", ""), "path to the gateway CA bundle PEM (env OPENSHELL_CA_CERT); required, verification is never disabled")
	fs.StringVar(&cfg.TokenFile, "token-file", envOr("OPENSHELL_TOKEN_FILE", ""), "path to a file containing the bearer token (env OPENSHELL_TOKEN_FILE)")
	fs.BoolVar(&cfg.NoAuth, "no-auth", false, "connect without credentials against a development gateway; recorded as auth=none in evidence (never for qualification)")
	fs.StringVar(&cfg.Image, "image", envOr("FEASIBILITY_IMAGE", cfg.Image), "workload image for the idle sandbox (env FEASIBILITY_IMAGE)")
	fs.StringVar(&cfg.SandboxName, "sandbox-name", envOr("FEASIBILITY_SANDBOX_NAME", ""), "sandbox name; default feas-<random>")
	fs.StringVar(&cfg.PolicyFile, "policy-file", envOr("FEASIBILITY_POLICY_FILE", ""), "optional JSON or YAML policy attached at creation. Evidence records the path and SHA-256 and excludes file contents")
	fs.StringVar(&cfg.Namespace, "sandbox-namespace", envOr("OPENSHELL_SANDBOX_NAMESPACE", ""), "sandbox namespace for the PVC absence check (env OPENSHELL_SANDBOX_NAMESPACE); empty disables it")
	fs.StringVar(&cfg.KubeContext, "kube-context", "", "kubectl context for the sandbox cluster (required with --sandbox-namespace)")
	fs.StringVar(&cfg.Kubectl, "kubectl", envOr("KUBECTL", cfg.Kubectl), "kubectl binary used for the PVC absence check")
	fs.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "overall deadline for the run (e.g. 5m)")
	fs.DurationVar(&cfg.PolicyTimeout, "policy-timeout", cfg.PolicyTimeout, "deadline for the policy to become active (e.g. 2m)")
	fs.DurationVar(&cfg.PollInterval, "poll-interval", cfg.PollInterval, "poll interval for waits (e.g. 2s)")
	fs.DurationVar(&cfg.ReadyTimeout, "ready-timeout", cfg.ReadyTimeout, "deadline for sandbox readiness and for deletion absence (e.g. 3m)")
	fs.BoolVar(&cfg.RequireNonAdmin, "require-non-admin", true, "verify workspace user membership and isolation (defaults off with --no-auth)")
	fs.StringVar(&cli.EvidencePath, "evidence", envOr("FEASIBILITY_EVIDENCE", filepath.Join("bin", "feasibility", "openshell-evidence.json")), "evidence JSON output path")
	fs.BoolVar(&cli.DryRun, "dry-run", false, "print the planned checks as JSON and exit without contacting any gateway")

	if err := fs.Parse(args); err != nil {
		return cli, err
	}
	if cfg.NoAuth {
		explicit := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "require-non-admin" {
				explicit = true
			}
		})
		if !explicit {
			cfg.RequireNonAdmin = false
		}
	}
	if cli.DryRun {
		return cli, nil
	}

	var problems []string
	if cfg.Endpoint == "" {
		problems = append(problems, "--endpoint (or OPENSHELL_ENDPOINT) is required")
	} else {
		cfg.Transport, problems = resolveTransport(cfg.Endpoint, cfg.CACert, cfg.NoAuth)
	}
	if cfg.Namespace != "" && strings.TrimSpace(cfg.KubeContext) == "" {
		problems = append(problems, "--kube-context is required with --sandbox-namespace")
	}
	if cfg.Workspace == "" {
		problems = append(problems, "--workspace (or OPENSHELL_WORKSPACE) is required")
	}
	if cfg.RequireNonAdmin {
		if cfg.NoAuth {
			problems = append(problems, "--require-non-admin cannot be used with --no-auth")
		}
		if strings.TrimSpace(cfg.DeniedWorkspace) == "" || cfg.DeniedWorkspace == cfg.Workspace {
			problems = append(problems, "--denied-workspace must name a different workspace for non-admin verification")
		}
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
	if cfg.Timeout <= 0 || cfg.PolicyTimeout <= 0 || cfg.ReadyTimeout <= 0 || cfg.PollInterval <= 0 {
		problems = append(problems, "durations must be positive")
	}
	if len(problems) > 0 {
		return cli, errors.New(strings.Join(problems, "; "))
	}
	return cli, nil
}
