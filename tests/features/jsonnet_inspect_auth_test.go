package features

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestInspectJsonnetModelAuthIsEndpointScoped(t *testing.T) {
	t.Parallel()

	const (
		modelURL        = "https://default.example/v1"
		modelAuthSecret = "default-model-auth"
	)

	fixtures := []struct {
		name         string
		file         string
		urlEnv       string
		secretRefEnv string
	}{
		{
			name:         "inspect",
			file:         "evaluation_job_inspect.jsonnet",
			urlEnv:       "INSPECT_MODEL_URL",
			secretRefEnv: "INSPECT_MODEL_AUTH_SECRET_REF",
		},
		{
			name:         "inspect docvqa",
			file:         "evaluation_job_inspect_docvqa_group.jsonnet",
			urlEnv:       "INSPECT_VISION_MODEL_URL",
			secretRefEnv: "INSPECT_VISION_MODEL_AUTH_SECRET_REF",
		},
	}

	cases := []struct {
		name              string
		urlOverride       string
		secretRefOverride string
		wantURL           string
		wantSecretRef     string
	}{
		{
			name:          "default endpoint inherits default auth",
			wantURL:       modelURL,
			wantSecretRef: modelAuthSecret,
		},
		{
			name:        "custom endpoint does not inherit default auth",
			urlOverride: "https://custom.example/v1",
			wantURL:     "https://custom.example/v1",
		},
		{
			name:              "custom endpoint uses explicit auth override",
			urlOverride:       "https://custom.example/v1",
			secretRefOverride: "custom-model-auth",
			wantURL:           "https://custom.example/v1",
			wantSecretRef:     "custom-model-auth",
		},
	}

	for _, fixture := range fixtures {
		fixture := fixture
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()

			fixturePath, err := filepath.Abs(filepath.Join(testDataRoot(), fixture.file))
			if err != nil {
				t.Fatalf("resolve fixture path: %v", err)
			}

			for _, tc := range cases {
				tc := tc
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()

					env := map[string]string{
						"MODEL_URL":             modelURL,
						"MODEL_NAME":            "default-model",
						"MODEL_AUTH_SECRET_REF": modelAuthSecret,
					}
					omit := []string{
						"INSPECT_MODEL_URL",
						"INSPECT_MODEL_AUTH_SECRET_REF",
						"INSPECT_VISION_MODEL_URL",
						"INSPECT_VISION_MODEL_AUTH_SECRET_REF",
					}
					if tc.urlOverride != "" {
						env[fixture.urlEnv] = tc.urlOverride
					}
					if tc.secretRefOverride != "" {
						env[fixture.secretRefEnv] = tc.secretRefOverride
					}

					harness := &scenarioConfig{
						jsonnetHarnessEnv:     env,
						jsonnetHarnessEnvOmit: omit,
					}
					out, err := harness.evaluateJsonnetFile(fixturePath)
					if err != nil {
						t.Fatalf("evaluate fixture: %v", err)
					}

					var job struct {
						Model struct {
							URL  string `json:"url"`
							Auth *struct {
								SecretRef string `json:"secret_ref"`
							} `json:"auth"`
						} `json:"model"`
					}
					if err := json.Unmarshal([]byte(out), &job); err != nil {
						t.Fatalf("unmarshal fixture: %v", err)
					}
					if job.Model.URL != tc.wantURL {
						t.Errorf("model.url = %q, want %q", job.Model.URL, tc.wantURL)
					}
					gotSecretRef := ""
					if job.Model.Auth != nil {
						gotSecretRef = job.Model.Auth.SecretRef
					}
					if gotSecretRef != tc.wantSecretRef {
						t.Errorf("model.auth.secret_ref = %q, want %q", gotSecretRef, tc.wantSecretRef)
					}
				})
			}
		})
	}
}
