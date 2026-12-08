package k8s

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/runtimes/shared"
	"github.com/eval-hub/eval-hub/internal/otel"
)

func TestSidecarForJobPodSetsMLFlowTokenPath(t *testing.T) {
	cfg := &config.Config{
		Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
	}
	jc := &jobConfig{
		evalHubURL:        "http://eval-hub:8080",
		mlflowTrackingURI: "http://mlflow:5000",
		mlflowWorkspace:   "ws-1",
	}
	export, err := sidecarForJobPod(cfg, jc)
	if err != nil {
		t.Fatalf("sidecarForJobPod: %v", err)
	}
	if export.MLFlow == nil {
		t.Fatal("expected MLFlow in sidecar export")
	}
	want := mlflowAuthMountPath + "/" + mlflowTokenFile
	if export.MLFlow.TokenPath != want {
		t.Fatalf("TokenPath = %q, want %q", export.MLFlow.TokenPath, want)
	}
	if export.MLFlow.TrackingURI != "http://mlflow:5000" {
		t.Fatalf("TrackingURI = %q", export.MLFlow.TrackingURI)
	}
}

func TestSidecarForJobPodSetsMLFlowCACertPath(t *testing.T) {
	cfg := &config.Config{
		Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
		MLFlow:  &config.MLFlowConfig{CACertPath: "/custom/mlflow-ca.pem"},
	}

	t.Run("prefers operator-merged MLflow CA bundle", func(t *testing.T) {
		jc := &jobConfig{
			mlflowTrackingURI:       "https://mlflow.example:443",
			mlflowCABundleConfigMap: "evalhub-mlflow-ca-bundle",
			serviceCAConfigMap:      "evalhub-service-ca",
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		want := mlflowCABundleMountPath + "/" + mlflowCABundleFile
		if export.MLFlow.CACertPath != want {
			t.Fatalf("CACertPath = %q, want %q", export.MLFlow.CACertPath, want)
		}
	})

	t.Run("falls back to MLFLOW_CA_CERT_PATH when bundle unset", func(t *testing.T) {
		jc := &jobConfig{mlflowTrackingURI: "https://mlflow.example:443"}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.MLFlow.CACertPath != "/custom/mlflow-ca.pem" {
			t.Fatalf("CACertPath = %q, want custom path", export.MLFlow.CACertPath)
		}
	})

	t.Run("falls back to service CA when no bundle or custom path", func(t *testing.T) {
		jc := &jobConfig{
			mlflowTrackingURI:  "https://mlflow.example:443",
			serviceCAConfigMap: "evalhub-service-ca",
		}
		export, err := sidecarForJobPod(&config.Config{Sidecar: &config.SidecarConfig{}}, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		want := serviceCAMountPath + "/" + serviceCABundleFile
		if export.MLFlow.CACertPath != want {
			t.Fatalf("CACertPath = %q, want %q", export.MLFlow.CACertPath, want)
		}
	})

	t.Run("keeps EvalHub API TLS on service CA", func(t *testing.T) {
		jc := &jobConfig{
			evalHubURL:              "https://evalhub.svc:8443",
			mlflowTrackingURI:       "https://mlflow.example:443",
			mlflowCABundleConfigMap: "evalhub-mlflow-ca-bundle",
			serviceCAConfigMap:      "evalhub-service-ca",
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		wantEvalHub := serviceCAMountPath + "/" + serviceCABundleFile
		if export.EvalHub.CACertPath != wantEvalHub {
			t.Fatalf("EvalHub.CACertPath = %q, want %q", export.EvalHub.CACertPath, wantEvalHub)
		}
		wantMLFlow := mlflowCABundleMountPath + "/" + mlflowCABundleFile
		if export.MLFlow.CACertPath != wantMLFlow {
			t.Fatalf("MLFlow.CACertPath = %q, want %q", export.MLFlow.CACertPath, wantMLFlow)
		}
	})
}

func TestOtelConfigForJobPod(t *testing.T) {
	t.Run("nil when OTEL disabled", func(t *testing.T) {
		cfg := &config.Config{OTEL: &config.OTELConfig{Enabled: false}}
		if got := otelConfigForJobPod(cfg); got != nil {
			t.Fatalf("expected nil, got %+v", got)
		}
	})

	t.Run("copies enabled OTEL with sidecar service name", func(t *testing.T) {
		cfg := &config.Config{
			OTEL: &config.OTELConfig{
				Enabled:          true,
				EnableMetrics:    true,
				EnableTracing:    true,
				ExporterType:     otel.ExporterTypeOTLPGRPC,
				ExporterEndpoint: "collector:4317",
			},
		}
		got := otelConfigForJobPod(cfg)
		if got == nil {
			t.Fatal("expected OTEL config")
		}
		if got.ServiceName != otel.SidecarServiceName {
			t.Fatalf("service name = %q, want %q", got.ServiceName, otel.SidecarServiceName)
		}
		if got.ExporterEndpoint != "collector:4317" {
			t.Fatalf("endpoint = %q", got.ExporterEndpoint)
		}
	})
}

func TestSidecarForJobPodSetsIsGitJob(t *testing.T) {
	cfg := &config.Config{
		Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
	}
	jc := &jobConfig{
		jobID:      "my-job-id",
		evalHubURL: "http://eval-hub:8080",
		testDataGit: gitTestDataConfig{
			url: "https://github.com/org/repo.git",
			ref: "main",
		},
	}

	export, err := sidecarForJobPod(cfg, jc)
	if err != nil {
		t.Fatalf("sidecarForJobPod: %v", err)
	}
	if export.InitContainer == nil || !export.InitContainer.IsGitJob {
		t.Fatal("expected InitContainer.IsGitJob=true in sidecar config for git source job")
	}
}

func TestSidecarForJobPodSetsIsGitJobForHFSource(t *testing.T) {
	cfg := &config.Config{
		Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
	}
	jc := &jobConfig{
		jobID:      "hf-job-id",
		evalHubURL: "http://eval-hub:8080",
		testDataHF: hfTestDataConfig{
			repoID: "cais/mmlu",
		},
	}

	export, err := sidecarForJobPod(cfg, jc)
	if err != nil {
		t.Fatalf("sidecarForJobPod: %v", err)
	}
	if export.InitContainer == nil || !export.InitContainer.IsGitJob {
		t.Fatal("expected InitContainer.IsGitJob=true in sidecar config for HF source job")
	}
}

func TestSidecarForJobPodSetsIsGitJobWithoutEvalHubURL(t *testing.T) {
	cfg := &config.Config{}

	t.Run("git source", func(t *testing.T) {
		jc := &jobConfig{
			testDataGit: gitTestDataConfig{
				url: "https://github.com/org/repo.git",
				ref: "main",
			},
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export == nil {
			t.Fatal("expected sidecar config, got nil")
		}
		if export.InitContainer == nil || !export.InitContainer.IsGitJob {
			t.Fatal("expected InitContainer.IsGitJob=true for git source without eval hub URL")
		}
	})

	t.Run("HF source", func(t *testing.T) {
		jc := &jobConfig{
			testDataHF: hfTestDataConfig{
				repoID: "cais/mmlu",
			},
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export == nil {
			t.Fatal("expected sidecar config, got nil")
		}
		if export.InitContainer == nil || !export.InitContainer.IsGitJob {
			t.Fatal("expected InitContainer.IsGitJob=true for HF source without eval hub URL")
		}
	})
}

func TestSidecarForJobPodIsGitJobFalseForNonGitJob(t *testing.T) {
	cfg := &config.Config{
		Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL},
	}
	jc := &jobConfig{
		jobID:      "s3-job",
		evalHubURL: "http://eval-hub:8080",
		// no testDataGit fields
	}

	export, err := sidecarForJobPod(cfg, jc)
	if err != nil {
		t.Fatalf("sidecarForJobPod: %v", err)
	}
	if export.InitContainer != nil && export.InitContainer.IsGitJob {
		t.Fatal("expected IsGitJob=false for non-git job")
	}
}

func TestSidecarForJobPodSetsModelHTTPTimeout(t *testing.T) {
	t.Run("default when operator does not override", func(t *testing.T) {
		cfg := &config.Config{Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL}}
		jc := &jobConfig{
			evalHubURL:     "http://eval-hub:8080",
			modelTargetURL: "http://model.example/v1",
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.Model == nil {
			t.Fatal("expected model in sidecar export")
		}
		if export.Model.HTTPTimeout != shared.DefaultModelHTTPTimeout {
			t.Fatalf("HTTPTimeout = %v, want default %v", export.Model.HTTPTimeout, shared.DefaultModelHTTPTimeout)
		}
	})

	t.Run("preserves operator override from sidecar config", func(t *testing.T) {
		custom := 600 * time.Second
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				BaseURL: config.DefaultSidecarBaseURL,
				Model:   &config.SidecarModelConfig{HTTPTimeout: custom},
			},
		}
		jc := &jobConfig{
			evalHubURL:     "http://eval-hub:8080",
			modelTargetURL: "http://model.example/v1",
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.Model == nil {
			t.Fatal("expected model in sidecar export")
		}
		if export.Model.HTTPTimeout != custom {
			t.Fatalf("HTTPTimeout = %v, want operator override %v", export.Model.HTTPTimeout, custom)
		}
		if export.Model.URL != "http://model.example/v1" {
			t.Fatalf("URL = %q", export.Model.URL)
		}
	})
}

func TestSidecarForJobPodPreservesModelRetrySettings(t *testing.T) {
	t.Run("nil when operator does not override (handler applies defaults)", func(t *testing.T) {
		cfg := &config.Config{Sidecar: &config.SidecarConfig{BaseURL: config.DefaultSidecarBaseURL}}
		jc := &jobConfig{
			evalHubURL:     "http://eval-hub:8080",
			modelTargetURL: "http://model.example/v1",
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.Model == nil {
			t.Fatal("expected model in sidecar export")
		}
		if export.Model.RetryMaxAttempts != nil {
			t.Fatalf("RetryMaxAttempts = %v, want nil (handler default)", *export.Model.RetryMaxAttempts)
		}
		if export.Model.RetryBackoffSeconds != nil {
			t.Fatalf("RetryBackoffSeconds = %v, want nil (handler default)", *export.Model.RetryBackoffSeconds)
		}
	})

	t.Run("preserves operator override including explicit zero (disable)", func(t *testing.T) {
		disabled := 0
		backoff := 10
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{
				BaseURL: config.DefaultSidecarBaseURL,
				Model: &config.SidecarModelConfig{
					RetryMaxAttempts:    &disabled,
					RetryBackoffSeconds: &backoff,
				},
			},
		}
		jc := &jobConfig{
			evalHubURL:     "http://eval-hub:8080",
			modelTargetURL: "http://model.example/v1",
		}
		export, err := sidecarForJobPod(cfg, jc)
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.Model == nil {
			t.Fatal("expected model in sidecar export")
		}
		if export.Model.RetryMaxAttempts == nil || *export.Model.RetryMaxAttempts != 0 {
			t.Fatalf("RetryMaxAttempts = %v, want explicit 0 (retry disabled)", export.Model.RetryMaxAttempts)
		}
		if export.Model.RetryBackoffSeconds == nil || *export.Model.RetryBackoffSeconds != 10 {
			t.Fatalf("RetryBackoffSeconds = %v, want 10", export.Model.RetryBackoffSeconds)
		}
	})
}

func TestSidecarForJobPod_UsesEffectiveBaseURL(t *testing.T) {
	t.Run("preserves explicit BaseURL from sidecar config", func(t *testing.T) {
		cfg := &config.Config{
			Sidecar: &config.SidecarConfig{BaseURL: "https://sidecar.example:9443"},
		}
		export, err := sidecarForJobPod(cfg, &jobConfig{evalHubURL: "http://eval-hub:8080"})
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.BaseURL != "https://sidecar.example:9443" {
			t.Fatalf("BaseURL = %q, want %q", export.BaseURL, "https://sidecar.example:9443")
		}
	})

	t.Run("falls back to default when BaseURL empty", func(t *testing.T) {
		cfg := &config.Config{Sidecar: &config.SidecarConfig{}}
		export, err := sidecarForJobPod(cfg, &jobConfig{evalHubURL: "http://eval-hub:8080"})
		if err != nil {
			t.Fatalf("sidecarForJobPod: %v", err)
		}
		if export.BaseURL != config.DefaultSidecarBaseURL {
			t.Fatalf("BaseURL = %q, want default %q", export.BaseURL, config.DefaultSidecarBaseURL)
		}
	})
}

func TestSidecarForJobPodIncludesOTEL(t *testing.T) {
	cfg := &config.Config{
		OTEL: &config.OTELConfig{
			Enabled:          true,
			EnableMetrics:    true,
			ExporterType:     otel.ExporterTypeStdout,
			ExporterInsecure: true,
		},
	}
	jc := &jobConfig{evalHubURL: "http://eval-hub:8080"}

	export, err := sidecarForJobPod(cfg, jc)
	if err != nil {
		t.Fatalf("sidecarForJobPod: %v", err)
	}
	if export.OTEL == nil {
		t.Fatal("expected OTEL in sidecar export")
	}
	if export.OTEL.ServiceName != otel.SidecarServiceName {
		t.Fatalf("service name = %q", export.OTEL.ServiceName)
	}

	data, err := json.Marshal(export)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !json.Valid(data) {
		t.Fatalf("invalid JSON: %s", data)
	}
}

func TestSidecarForJobPodRejectsInvalidModelRetrySettings(t *testing.T) {
	invalid := -1
	for field, model := range map[string]*config.SidecarModelConfig{
		"retry_max_attempts":    {RetryMaxAttempts: &invalid},
		"retry_backoff_seconds": {RetryBackoffSeconds: &invalid},
	} {
		t.Run(field, func(t *testing.T) {
			cfg := &config.Config{Sidecar: &config.SidecarConfig{Model: model}}
			export, err := sidecarForJobPod(cfg, &jobConfig{modelTargetURL: "http://model.example/v1"})
			if export != nil || err == nil || !strings.Contains(err.Error(), field) {
				t.Fatalf("expected error naming %s, got config %v and error %v", field, export, err)
			}
		})
	}
}
