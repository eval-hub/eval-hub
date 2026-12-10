package handlers

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_runtime_sidecar/proxy"
	"github.com/eval-hub/eval-hub/internal/guardrails"
	"github.com/eval-hub/eval-hub/internal/safefile"
)

type guardrailsHandler struct {
	config *config.SidecarGuardrailsConfig
	client *http.Client
}

func newGuardrailsHandler(settings *config.SidecarGuardrailsConfig, logger *slog.Logger) http.Handler {
	if settings == nil {
		return nil
	}
	client, err := proxy.NewGuardrailsHTTPClient(settings)
	if err != nil {
		// Keep callbacks working so the worker can record a terminal failure.
		logger.Error("Could not initialize collection-generation guardrails client",
			"reason", err.Error(), "ca_cert_path", settings.CACertPath, "timeout", settings.Timeout)
	}
	return &guardrailsHandler{config: settings, client: client}
}

func (h *guardrailsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, remoteErr := net.SplitHostPort(r.RemoteAddr)
	if remoteErr != nil || !net.ParseIP(host).IsLoopback() || r.RequestURI != guardrails.SidecarPath {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if h.client == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	check, checkErr := guardrails.DecodeCheck(r.Body)
	if checkErr != nil || check.PolicyVersion != h.config.Policy.Version {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Read the separate projected credential for each check to allow rotation.
	// No caller-provided headers or generator credentials are forwarded.
	token, tokenErr := safefile.ReadFile(filepath.Dir(h.config.TokenPath), filepath.Base(h.config.TokenPath))
	if tokenErr != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	decision, checkErr := guardrails.CheckNeMo(r.Context(), h.client, h.config.Endpoint+h.config.Policy.ChecksPath(), strings.TrimSpace(string(token)), h.config.Policy, check)
	if checkErr != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(decision)
}
