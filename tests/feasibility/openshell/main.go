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
	NoAuth       bool
	DryRun       bool
}

// resolveTransport validates the endpoint and its transport against the
// credential flags. Plaintext (http://) is for development gateways only: it
// requires --no-auth, forbids --ca-cert and is recorded in the evidence.
// https:// and bare host:port both use verified TLS; a CA bundle is mandatory
// there. Returns the transport, the address the SDK should dial (unchanged —
// the SDK selects by scheme) and a list of problems.
func resolveTransport(endpoint, caCert string, noAuth bool) (string, []string) {
	var problems []string
	transport := "tls"
	switch {
	case strings.HasPrefix(endpoint, "http://"):
		transport = "plaintext"
		host := strings.TrimPrefix(endpoint, "http://")
		h, _, err := net.SplitHostPort(host)
		if err != nil || h == "" {
			problems = append(problems, fmt.Sprintf("--endpoint %q must be http://host:port", endpoint))
		}
		if caCert != "" {
			problems = append(problems, "--ca-cert is meaningless with plaintext http:// endpoints")
		}
		if !noAuth {
			problems = append(problems, "--no-auth is required with plaintext http:// endpoints (the SDK refuses tokens without transport security)")
		}
	case strings.HasPrefix(endpoint, "https://"):
		host := strings.TrimPrefix(endpoint, "https://")
		h, _, err := net.SplitHostPort(host)
		if err != nil || h == "" {
			problems = append(problems, fmt.Sprintf("--endpoint %q must be https://host:port", endpoint))
		}
		if caCert == "" {
			problems = append(problems, "--ca-cert (or OPENSHELL_CA_CERT) is required for TLS endpoints")
		}
	default:
		h, _, err := net.SplitHostPort(endpoint)
		if err != nil || h == "" {
			problems = append(problems, fmt.Sprintf("--endpoint %q must be host:port (or http://host:port for development gateways)", endpoint))
		}
		if caCert == "" {
			problems = append(problems, "--ca-cert (or OPENSHELL_CA_CERT) is required; the harness never disables TLS verification")
		}
	}
	return transport, problems
}

func parseFlags(args []string) (cliConfig, error) {
	cfg := defaultConfig()
	cli := cliConfig{}
	fs := flag.NewFlagSet("openshell-feasibility", flag.ContinueOnError)

	fs.StringVar(&cfg.Endpoint, "endpoint", envOr("OPENSHELL_ENDPOINT", ""), "gateway address, host:port (env OPENSHELL_ENDPOINT); required")
	fs.StringVar(&cfg.Workspace, "workspace", envOr("OPENSHELL_WORKSPACE", ""), "OpenShell workspace name (env OPENSHELL_WORKSPACE); required")
	fs.StringVar(&cfg.DeniedWorkspace, "denied-workspace", envOr("OPENSHELL_DENIED_WORKSPACE", ""), "separate control workspace that must deny this caller (required for non-admin verification)")
	fs.StringVar(&cfg.CACert, "ca-cert", envOr("OPENSHELL_CA_CERT", ""), "path to the gateway CA bundle PEM (env OPENSHELL_CA_CERT); required, verification is never disabled")
	fs.StringVar(&cfg.TokenFile, "token-file", envOr("OPENSHELL_TOKEN_FILE", ""), "path to a file containing the bearer token (env OPENSHELL_TOKEN_FILE)")
	fs.BoolVar(&cli.NoAuth, "no-auth", false, "connect without credentials against a development gateway; recorded as auth=none in evidence (never for qualification)")
	fs.StringVar(&cfg.Image, "image", envOr("FEASIBILITY_IMAGE", cfg.Image), "workload image for the idle sandbox (env FEASIBILITY_IMAGE)")
	fs.StringVar(&cfg.SandboxName, "sandbox-name", envOr("FEASIBILITY_SANDBOX_NAME", ""), "sandbox name; default feas-<random>")
	fs.StringVar(&cfg.PolicyFile, "policy-file", envOr("FEASIBILITY_POLICY_FILE", ""), "optional native sandbox policy document (JSON or YAML) to attach at creation; only its SHA-256 is recorded")
	fs.StringVar(&cfg.Namespace, "sandbox-namespace", envOr("OPENSHELL_SANDBOX_NAMESPACE", ""), "sandbox namespace for the PVC absence check (env OPENSHELL_SANDBOX_NAMESPACE); empty disables it")
	fs.StringVar(&cfg.Kubectl, "kubectl", envOr("KUBECTL", cfg.Kubectl), "kubectl binary used for the PVC absence check")
	fs.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "overall deadline for the run (e.g. 5m)")
	fs.DurationVar(&cfg.PolicyTimeout, "policy-timeout", cfg.PolicyTimeout, "deadline for the policy to become active (e.g. 2m)")
	fs.DurationVar(&cfg.PollInterval, "poll-interval", cfg.PollInterval, "poll interval for waits (e.g. 2s)")
	fs.DurationVar(&cfg.ReadyTimeout, "ready-timeout", cfg.ReadyTimeout, "deadline for sandbox readiness and for deletion absence (e.g. 3m)")
	fs.BoolVar(&cfg.RequireNonAdmin, "require-non-admin", true, "verify workspace user membership and isolation (defaults off with --no-auth)")
	fs.StringVar(&cli.EvidencePath, "evidence", envOr("FEASIBILITY_EVIDENCE", filepath.Join("bin", "feasibility", "openshell-evidence.json")), "evidence JSON output path")
	fs.BoolVar(&cli.DryRun, "dry-run", false, "print the planned checks as JSON and exit without contacting any gateway")

	if err := fs.Parse(args); err != nil {
		cli.config = cfg
		return cli, err
	}
	// Record the credential plan on the config before any early return so the
	// --dry-run plan reflects --no-auth accurately.
	cfg.NoAuth = cli.NoAuth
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
	cli.config = cfg
	if cli.DryRun {
		return cli, nil
	}

	var problems []string
	var transport string
	if cfg.Endpoint == "" {
		problems = append(problems, "--endpoint (or OPENSHELL_ENDPOINT) is required")
	} else {
		transport, problems = resolveTransport(cfg.Endpoint, cfg.CACert, cli.NoAuth)
		cfg.Transport = transport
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
	if cfg.CACert != "" {
		if info, err := os.Stat(cfg.CACert); err != nil || info.IsDir() {
			problems = append(problems, fmt.Sprintf("--ca-cert %q is not a readable file", cfg.CACert))
		}
	}
	if !cli.NoAuth {
		if cfg.TokenFile == "" {
			problems = append(problems, "--token-file (or OPENSHELL_TOKEN_FILE) is required unless --no-auth is set explicitly")
		} else if raw, err := os.ReadFile(cfg.TokenFile); err != nil || len(raw) > maxTokenFileBytes || len(strings.TrimSpace(string(raw))) == 0 {
			problems = append(problems, fmt.Sprintf("--token-file %q is unreadable or empty", cfg.TokenFile))
		}
	}
	if cfg.Timeout <= 0 || cfg.PolicyTimeout <= 0 || cfg.ReadyTimeout <= 0 || cfg.PollInterval <= 0 {
		problems = append(problems, "durations must be positive")
	}
	if len(problems) > 0 {
		return cli, errors.New(strings.Join(problems, "; "))
	}
	cli.config = cfg
	return cli, nil
}
