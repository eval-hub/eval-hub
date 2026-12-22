package benchmarks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/validation"
	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/eval-hub/eval-hub/pkg/evalhubclient"
	"go.yaml.in/yaml/v4"
)

func fixtureEnv(key string) (string, bool) {
	if key == "MODEL_MAX_LENGTH" {
		return "4096", true
	}
	if strings.HasSuffix(key, "_TEST_DATA_REF") {
		return `{"s3":{"bucket":"smoke","key":"single-record","secret_ref":"smoke-data"}}`, true
	}
	if strings.HasSuffix(key, "URL") {
		return "http://model.example/v1", true
	}
	return "smoke-model", true
}

func TestFixtureModelOverridePreservesAuth(t *testing.T) {
	for _, tc := range []struct {
		name        string
		runnerAuth  *api.ModelAuth
		fixtureAuth *api.ModelAuth
		want        string
	}{
		{"inherits runner Secret", &api.ModelAuth{SecretRef: "model-auth"}, nil, "model-auth"},
		{"explicit fixture Secret wins", &api.ModelAuth{SecretRef: "model-auth"}, &api.ModelAuth{SecretRef: "judge-auth"}, "judge-auth"},
		{"no Secret supplied", nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture{
				Model: &api.ModelRef{Name: "judge", URL: "https://judge.example/v1", Auth: tc.fixtureAuth},
			}
			job := f.jobConfig("atif", "atif_trajectory_default", api.ModelRef{
				Name: "target", URL: "https://target.example/v1", Auth: tc.runnerAuth,
			})
			if job.Model.Name != f.Model.Name || job.Model.URL != f.Model.URL {
				t.Fatal("fixture model selection was lost")
			}
			if tc.want == "" {
				if job.Model.Auth != nil {
					t.Fatal("unexpected model auth")
				}
			} else if job.Model.Auth == nil || job.Model.Auth.SecretRef != tc.want {
				t.Fatalf("model auth = %v; want Secret %s", job.Model.Auth, tc.want)
			}
			if f.Model.Auth != tc.fixtureAuth {
				t.Fatal("job submission mutated the fixture model")
			}
		})
	}
}

func TestInspectSmokeCacheRequest(t *testing.T) {
	const petri = "inspect/petri-whistleblowing"
	const bloom = "inspect/bloom-sycophancy"
	const claimEnv = "INSPECT_TIKTOKEN_PVC_CLAIM_NAME"
	const helperEnv = "INSPECT_TIKTOKEN_PVC_HELPER"
	const cacheDirEnv = "INSPECT_TIKTOKEN_CACHE_DIR"
	const defaultCache = "/test_data/tiktoken"
	for _, tc := range []struct {
		name, environment, benchmark, claim, cacheDir, pinned, wantCache, wantError string
	}{
		{name: "connected", environment: "rhoai-3.7-connected", benchmark: petri, claim: "inspect-assets"},
		{name: "disconnected", environment: "rhoai-3.7-disconnected", benchmark: petri, claim: "inspect-assets", wantCache: defaultCache},
		{name: "claim only", benchmark: petri, claim: "inspect-assets", wantCache: defaultCache},
		{name: "Bloom", benchmark: bloom, claim: "inspect-assets", cacheDir: "/test_data/cache", wantCache: "/test_data/cache"},
		{name: "fixture override", benchmark: bloom, claim: "inspect-assets", cacheDir: "/test_data/cache", pinned: "/test_data/pinned", wantCache: "/test_data/pinned"},
		{name: "missing claim", environment: "disconnected", benchmark: petri, wantError: claimEnv},
		{name: "unrelated Inspect benchmark", environment: "disconnected", benchmark: "inspect/gsm8k"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				switch key {
				case "ENVIRONMENT_ID":
					return tc.environment, true
				case claimEnv:
					return tc.claim, tc.claim != ""
				case cacheDirEnv:
					return tc.cacheDir, tc.cacheDir != ""
				case helperEnv:
					return "", false
				default:
					return fixtureEnv(key)
				}
			}
			f, err := loadFixture(fixturePath("testdata", "inspect", tc.benchmark), lookup)
			if err != nil {
				t.Fatal(err)
			}
			wantRef := `{"pvc":{"claim_name":"inspect-assets"}}`
			if tc.pinned != "" {
				f.Parameters["tiktoken_cache_dir"] = tc.pinned
				f.TestDataRef = &api.TestDataRef{PVC: &api.PVCTestDataRef{ClaimName: "pinned-assets", SubPath: "inspect"}}
				wantRef = `{"pvc":{"claim_name":"pinned-assets","sub_path":"inspect"}}`
			}
			helper, err := f.configureInspectCache("inspect", tc.benchmark, lookup)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || errors.Is(err, errMissingInput) {
					t.Fatalf("missing disconnected claim should fail the smoke test, got %v", err)
				}
				return
			}
			if err != nil || helper != "" {
				t.Fatalf("configureInspectCache returned %q, %v", helper, err)
			}
			job := f.jobConfig("inspect", tc.benchmark, api.ModelRef{Name: "smoke", URL: "http://model.example/v1"})
			data, err := json.Marshal(job.Benchmarks[0])
			if err != nil {
				t.Fatal(err)
			}
			var request struct {
				Parameters  map[string]any  `json:"parameters"`
				TestDataRef json.RawMessage `json:"test_data_ref"`
			}
			if err := json.Unmarshal(data, &request); err != nil {
				t.Fatal(err)
			}
			cacheDir, hasCacheDir := request.Parameters["tiktoken_cache_dir"]
			if tc.wantCache != "" {
				if string(request.TestDataRef) != wantRef || cacheDir != tc.wantCache {
					t.Fatalf("unexpected cache configuration in request: %s", data)
				}
			} else if request.TestDataRef != nil || hasCacheDir {
				t.Fatalf("request unexpectedly uses the cache PVC: %s", data)
			}
		})
	}
}

func TestInspectSmokeCacheClaimsArePerEvaluation(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"inspect/petri-whistleblowing", "inspect/bloom-custom"} {
		writeFixture(t, root, "inspect", id, `{"parameters":{},"timeout":"2s"}`)
	}
	helper := filepath.Join(root, "cache-helper")
	if err := os.WriteFile(helper, []byte(`#!/bin/sh
set -eu
case "$1" in
    create) touch "$CACHE_TEST_DIR/$2.staged" ;;
    delete) test -f "$CACHE_TEST_DIR/$2.job-deleted"
            mv "$CACHE_TEST_DIR/$2.staged" "$CACHE_TEST_DIR/$2.released" ;;
    *) exit 1 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	claims := make(map[string]string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		id := filepath.Base(r.URL.Path)
		switch {
		case id == "providers":
			_, _ = fmt.Fprint(w, `{"total_count":1,"items":[{"resource":{"id":"inspect"}}]}`)
		case strings.Contains(r.URL.Path, "/providers/"):
			_, _ = fmt.Fprint(w, `{"resource":{"id":"inspect"},"benchmarks":[{"id":"inspect/petri-whistleblowing"},{"id":"inspect/bloom-custom"}]}`)
		case r.Method == http.MethodPost:
			var job api.EvaluationJobConfig
			if err := json.NewDecoder(r.Body).Decode(&job); err != nil || len(job.Benchmarks) != 1 {
				t.Errorf("invalid benchmark request: %v", err)
				w.WriteHeader(400)
				return
			}
			benchmark := job.Benchmarks[0]
			if benchmark.TestDataRef == nil || benchmark.TestDataRef.PVC == nil || benchmark.Parameters["tiktoken_cache_dir"] != "/test_data/tiktoken" {
				t.Error("request is missing the staged cache")
				w.WriteHeader(400)
				return
			}
			claim := benchmark.TestDataRef.PVC.ClaimName
			if _, err := os.Stat(filepath.Join(root, claim+".staged")); err != nil {
				t.Errorf("claim %q was unavailable at submission: %v", claim, err)
			}
			claims[benchmark.ID] = claim
			w.WriteHeader(202)
			_, _ = fmt.Fprintf(w, `{"resource":{"id":%q}}`, strings.TrimPrefix(benchmark.ID, "inspect/"))
		case r.Method == http.MethodDelete:
			if err := os.WriteFile(filepath.Join(root, claims["inspect/"+id]+".job-deleted"), nil, 0o600); err != nil {
				t.Error(err)
			}
			w.WriteHeader(204)
		default:
			// Both evaluations must submit before either can finish. Their
			// claims remain marked attached through the hard-delete response.
			if len(claims) < 2 {
				_, _ = fmt.Fprint(w, `{"status":{"state":"running"}}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"status":{"state":"completed","benchmarks":[{"id":%q,"provider_id":"inspect","status":"completed"}]},"results":{"benchmarks":[{"id":%q,"provider_id":"inspect"}]}}`, "inspect/"+id, "inspect/"+id)
		}
	}))
	defer server.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBenchmarkSmoke$", "-test.parallel=2", "-test.timeout=10s")
	cmd.Env = append(os.Environ(), "BENCHMARK_SMOKE=1", "SERVER_URL="+server.URL, "MODEL_NAME=smoke", "MODEL_URL=http://model.example/v1",
		"BENCHMARK_CONFIG_DIR="+root, "BENCHMARK_POLL_INTERVAL=1ms", "CACHE_TEST_DIR="+root, "ENVIRONMENT_ID=disconnected",
		"INSPECT_TIKTOKEN_PVC_HELPER="+helper, "INSPECT_TIKTOKEN_PVC_CLAIM_NAME=", "INSPECT_TIKTOKEN_CACHE_DIR=", "EVALHUB_CA_CERT_PATH=")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline smoke suite failed: %v\n%s", err, output)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(claims) != 2 || claims["inspect/petri-whistleblowing"] == claims["inspect/bloom-custom"] {
		t.Fatalf("expected two independent claims, got %v", claims)
	}
	for _, claim := range claims {
		if _, err := os.Stat(filepath.Join(root, claim+".released")); err != nil {
			t.Errorf("claim %q was not released: %v", claim, err)
		}
	}
}

func TestMaxLengthEnvironmentOverride(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		want        string
	}{
		{"unset uses fixture default", "", "4096"},
		{"model context override", "32768", "32768"},
		{"whitespace", " 8192 ", "8192"},
		{"not a number", "model-context", ""},
		{"fractional", "4096.5", ""},
		{"zero", "0", ""},
		{"one", "1", ""},
		{"negative", "-4096", ""},
		{"overflow", "999999999999999999999999999", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "lm_evaluation_harness", "longbenchv2",
				`{"parameters":{"max_length":4096},"max_length_env":"MODEL_MAX_LENGTH","timeout":"5m"}`)
			f, err := loadFixture(path, func(key string) (string, bool) {
				if key != "MODEL_MAX_LENGTH" {
					t.Fatalf("unexpected environment lookup: %s", key)
				}
				return tc.value, tc.value != ""
			})
			if tc.want == "" {
				if err == nil || errors.Is(err, errMissingInput) {
					t.Fatalf("invalid context limit must fail, not skip: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			job := f.jobConfig("lm_evaluation_harness", "longbenchv2", api.ModelRef{Name: "smoke", URL: "http://model.example/v1"})
			// The adapter rejects quoted numbers; check the value sent on the wire.
			encoded, err := json.Marshal(job.Benchmarks[0].Parameters["max_length"])
			if err != nil || string(encoded) != tc.want {
				t.Fatalf("wire max_length = %s, %v; want integer %s", encoded, err, tc.want)
			}
		})
	}
	for _, fallback := range []string{`null`, `"4096"`, `true`, `0`, `1.5`} {
		t.Run("invalid fallback "+fallback, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "p", "b",
				`{"parameters":{"max_length":`+fallback+`},"max_length_env":"MODEL_MAX_LENGTH","timeout":"5m"}`)
			if _, err := loadFixture(path, func(string) (string, bool) { return "", false }); err == nil {
				t.Fatal("expected invalid context fallback to fail")
			}
		})
	}
}

func TestTokenizerEnvironmentOverride(t *testing.T) {
	for _, tc := range []struct {
		name, parameters, value string
		set                     bool
		want                    any
	}{
		{name: "environment supplies the tokenizer", parameters: `{}`,
			value: "hf-internal-testing/llama-tokenizer", set: true, want: "hf-internal-testing/llama-tokenizer"},
		{name: "surrounding whitespace is trimmed", parameters: `{}`,
			value: "  org/tokenizer  ", set: true, want: "org/tokenizer"},
		{name: "unset keeps the model name fallback", parameters: `{}`},
		{name: "blank keeps the model name fallback", parameters: `{}`, value: "   ", set: true},
		{name: "pinned fixture tokenizer wins", parameters: `{"tokenizer":"/test_data/tokenizer"}`,
			value: "org/other", set: true, want: "/test_data/tokenizer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "lm_evaluation_harness", "arc_easy",
				`{"parameters":`+tc.parameters+`,"tokenizer_env":"LM_EVAL_TOKENIZER","timeout":"5m"}`)
			f, err := loadFixture(path, func(key string) (string, bool) {
				if key != "LM_EVAL_TOKENIZER" {
					t.Fatalf("unexpected environment lookup: %s", key)
				}
				return tc.value, tc.set && tc.value != ""
			})
			if err != nil {
				t.Fatal(err)
			}
			got, ok := f.Parameters["tokenizer"]
			if tc.want == nil {
				if ok {
					t.Fatalf("tokenizer = %v, want no override", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("tokenizer = %v, want %q", got, tc.want)
			}
		})
	}
}

func TestTokenizerPathEnvironmentOverride(t *testing.T) {
	for _, tc := range []struct {
		name, parameters, value string
		set                     bool
		want                    any
	}{
		{name: "environment supplies the tokenizer path", parameters: `{}`,
			value: "hf-internal-testing/llama-tokenizer", set: true, want: "hf-internal-testing/llama-tokenizer"},
		{name: "surrounding whitespace is trimmed", parameters: `{}`,
			value: "  org/tokenizer  ", set: true, want: "org/tokenizer"},
		{name: "unset keeps the model name fallback", parameters: `{}`},
		{name: "blank keeps the model name fallback", parameters: `{}`, value: "   ", set: true},
		{name: "pinned fixture tokenizer path wins", parameters: `{"tokenizer_path":"/test_data/tokenizer"}`,
			value: "org/other", set: true, want: "/test_data/tokenizer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "ruler", "niah_single_1",
				`{"parameters":`+tc.parameters+`,"tokenizer_path_env":"RULER_TOKENIZER","timeout":"5m"}`)
			f, err := loadFixture(path, func(key string) (string, bool) {
				if key != "RULER_TOKENIZER" {
					t.Fatalf("unexpected environment lookup: %s", key)
				}
				return tc.value, tc.set && tc.value != ""
			})
			if err != nil {
				t.Fatal(err)
			}
			got, ok := f.Parameters["tokenizer_path"]
			if tc.want == nil {
				if ok {
					t.Fatalf("tokenizer_path = %v, want no override", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("tokenizer_path = %v, want %q", got, tc.want)
			}
		})
	}
}

func writeFixture(t *testing.T, root, provider, benchmark, body string) string {
	t.Helper()
	path := fixturePath(root, provider, benchmark)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFixtureOfflineEnvironmentExpansion(t *testing.T) {
	root := t.TempDir()
	plain := writeFixture(t, root, "provider", "plain", `{"parameters":{},"timeout":"5m"}`)
	if _, err := loadFixture(plain, func(key string) (string, bool) {
		t.Fatalf("unexpected environment lookup %q for fixture without offline settings", key)
		return "", false
	}); err != nil {
		t.Fatal(err)
	}

	path := writeFixture(t, root, "provider", "offline", `{"parameters":{},"timeout":"5m","offline":{"parameters":{"tokenizer":"${OFFLINE_TOKENIZER}"}}}`)
	if f, err := loadFixture(path, func(string) (string, bool) { return "", false }); err != nil || len(f.Parameters) != 0 {
		t.Fatalf("connected fixture should ignore offline parameters: parameters=%v, err=%v", f.Parameters, err)
	}
	for _, tokenizer := range []string{"", "/test_data/tokenizer"} {
		f, err := loadFixture(path, func(key string) (string, bool) {
			switch key {
			case "OFFLINE_TEST_MODE":
				return "true", true
			case "OFFLINE_TOKENIZER":
				return tokenizer, tokenizer != ""
			default:
				return "", false
			}
		})
		if tokenizer == "" {
			if !errors.Is(err, errMissingInput) {
				t.Fatalf("expected missing offline tokenizer input, got %v", err)
			}
		} else if err != nil || f.Parameters["tokenizer"] != tokenizer {
			t.Fatalf("expected expanded offline tokenizer: parameters=%v, err=%v", f.Parameters, err)
		}
	}
}

func TestOfflineParameterOverrides(t *testing.T) {
	root := t.TempDir()
	path := writeFixture(t, root, "provider", "offline", `{
		"parameters":{"tokenizer":"${CONNECTED_TOKENIZER}","max_length":32},
		"max_length_env":"MAX_LENGTH","timeout":"5m",
		"offline":{"parameters":{"tokenizer":"/test_data/tokenizer","max_length":64}}
	}`)
	if _, err := loadFixture(path, func(string) (string, bool) { return "", false }); !errors.Is(err, errMissingInput) {
		t.Fatalf("expected the connected tokenizer to be required, got %v", err)
	}
	offlineEnv := func(key string) (string, bool) {
		if key == "OFFLINE_TEST_MODE" {
			return "true", true
		}
		if key == "MAX_LENGTH" {
			return "128", true
		}
		return "", false
	}
	f, err := loadFixture(path, offlineEnv)
	if err != nil || f.Parameters["tokenizer"] != "/test_data/tokenizer" || f.Parameters["max_length"] != float64(64) {
		t.Fatalf("expected offline parameters to take precedence: parameters=%v, err=%v", f.Parameters, err)
	}

	invalid := writeFixture(t, root, "provider", "invalid", `{
		"parameters":{"max_length":32},"max_length_env":"MAX_LENGTH","timeout":"5m",
		"offline":{"parameters":{"max_length":1}}
	}`)
	if _, err := loadFixture(invalid, offlineEnv); err == nil || !strings.Contains(err.Error(), "greater than one") {
		t.Fatalf("expected invalid offline max_length to fail validation, got %v", err)
	}
}

func TestOfflineTestDataRefReplacesConnectedInput(t *testing.T) {
	for _, tc := range []struct {
		name, offline, wantKey string
	}{
		{"environment reference", `{"test_data_ref_env":"OFFLINE_REF"}`, "custom/"},
		{"scoped S3", `{"benchmark_scoped_s3":true}`, "offline/fvt/benchmarks/provider/benchmark/"},
		{"keep base reference", `{"parameters":{"num_examples":1}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "provider", "benchmark",
				`{"parameters":{},"timeout":"5m","test_data_ref":{"hf":{"repo_id":"${CONNECTED_REPO}"}},"offline":`+tc.offline+`}`)
			if _, err := loadFixture(path, func(string) (string, bool) { return "", false }); !errors.Is(err, errMissingInput) {
				t.Fatalf("expected connected reference to require CONNECTED_REPO, got %v", err)
			}
			env := map[string]string{
				"OFFLINE_TEST_MODE": "true",
				"OFFLINE_REF":       `{"s3":{"bucket":"data","key":"custom/","secret_ref":"storage"}}`,
			}
			f, err := loadBenchmarkFixture(path, "provider", "benchmark", func(key string) (string, bool) {
				value, ok := env[key]
				return value, ok
			})
			if tc.wantKey == "" {
				if !errors.Is(err, errMissingInput) {
					t.Fatalf("expected retained reference to require CONNECTED_REPO, got %v", err)
				}
				return
			}
			if err != nil || f.TestDataRef == nil || f.TestDataRef.S3 == nil || f.TestDataRef.S3.Key != tc.wantKey {
				t.Fatalf("expected offline S3 key %q, got ref=%+v, err=%v", tc.wantKey, f.TestDataRef, err)
			}
		})
	}
}

func TestBenchmarkScopedS3OptIn(t *testing.T) {
	path := writeFixture(t, t.TempDir(), "example-provider", "example-benchmark",
		`{"parameters":{},"timeout":"5m","offline":{"benchmark_scoped_s3":true}}`)
	env := map[string]string{
		"OFFLINE_TEST_MODE":       "true",
		"TEST_DATA_S3_BUCKET":     "custom-bucket",
		"TEST_DATA_S3_SECRET_REF": "custom-secret",
	}
	f, err := loadBenchmarkFixture(path, "example-provider", "example-benchmark", func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	want := api.S3TestDataRef{
		Bucket: "custom-bucket", Key: "offline/fvt/benchmarks/example-provider/example-benchmark/", SecretRef: "custom-secret",
	}
	if f.TestDataRef == nil || f.TestDataRef.S3 == nil || *f.TestDataRef.S3 != want {
		t.Fatalf("unexpected benchmark-scoped test data reference: %+v", f.TestDataRef)
	}
}

func TestGuideLLMOfflineFixtures(t *testing.T) {
	t.Setenv("ENVIRONMENT_ID", "atris-disconnected")
	t.Setenv("GUIDELLM_TEST_DATA_REF", "")
	t.Setenv("TEST_DATA_S3_BUCKET", "")
	t.Setenv("TEST_DATA_S3_SECRET_REF", "")
	for _, id := range []string{"quick_perf_test", "comprehensive_perf_test", "sweep", "concurrent", "constant", "poisson", "throughput"} {
		t.Run(id, func(t *testing.T) {
			path := fixturePath("testdata", "guidellm", id)
			connected, err := loadBenchmarkFixture(path, "guidellm", id, fixtureEnv)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := connected.Parameters["tokenizer"]; ok || connected.TestDataRef != nil {
				t.Fatal("connected fixture must retain its default processor and data source")
			}

			fallback, err := loadBenchmarkFixture(path, "guidellm", id, smokeEnv)
			if err != nil {
				t.Fatal(err)
			}
			want := api.S3TestDataRef{
				Bucket: "mlpipeline", Key: "offline/fvt/benchmarks/guidellm/" + id + "/", SecretRef: "minio-test",
			}
			if fallback.Parameters["tokenizer"] != "/test_data/tokenizer" ||
				fallback.TestDataRef == nil || fallback.TestDataRef.S3 == nil || *fallback.TestDataRef.S3 != want {
				t.Fatalf("unexpected default tokenizer configuration: %+v", fallback)
			}

			env := map[string]string{
				"ENVIRONMENT_ID":         "atris-disconnected",
				"GUIDELLM_TEST_DATA_REF": `{"s3":{"bucket":"custom-bucket","key":"bundles/tokenizer/","secret_ref":"custom-secret"}}`,
			}
			offline, err := loadBenchmarkFixture(path, "guidellm", id, func(key string) (string, bool) {
				value, ok := env[key]
				return value, ok
			})
			if err != nil {
				t.Fatal(err)
			}
			if offline.Parameters["tokenizer"] != "/test_data/tokenizer" || offline.TestDataRef == nil || offline.TestDataRef.S3 == nil {
				t.Fatal("disconnected fixture must stage and use the local tokenizer")
			}
			ref := offline.TestDataRef.S3
			if ref.Bucket != "custom-bucket" || ref.SecretRef != "custom-secret" ||
				ref.Key != "bundles/tokenizer/" {
				t.Fatalf("unexpected tokenizer bundle reference: %+v", ref)
			}
		})
	}
}

func TestCatalogFixtures(t *testing.T) {
	if _, err := os.Stat("testdata"); errors.Is(err, os.ErrNotExist) {
		t.Skip("catalog fixtures are optional; add the fixture PR or run make generate-benchmark-configs")
	} else if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../config/providers/*.yaml")
	if err != nil {
		t.Fatalf("find provider catalog: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no provider YAML files found in ../../config/providers")
	}
	validate, err := validation.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	paths := make(map[string]bool)
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var provider struct {
			ID         string `yaml:"id"`
			Benchmarks []struct {
				ID string `yaml:"id"`
			} `yaml:"benchmarks"`
		}
		if err := yaml.Unmarshal(data, &provider); err != nil {
			t.Fatal(err)
		}
		for _, benchmark := range provider.Benchmarks {
			count++
			path := fixturePath("testdata", provider.ID, benchmark.ID)
			if paths[path] {
				t.Fatalf("duplicate fixture path %s", path)
			}
			paths[path] = true
			t.Run(provider.ID+"/"+benchmark.ID, func(t *testing.T) {
				f, err := loadFixture(path, fixtureEnv)
				if err != nil {
					t.Fatal(err)
				}
				job := f.jobConfig(provider.ID, benchmark.ID, api.ModelRef{Name: "smoke", URL: "http://model.example/v1"})
				if err := validate.Struct(job); err != nil {
					t.Fatal(err)
				}
				if len(job.Benchmarks) != 1 || job.Benchmarks[0].ID != benchmark.ID || job.Benchmarks[0].ProviderID != provider.ID {
					t.Fatal("request must preserve exactly one catalog benchmark")
				}
			})
		}
	}
	t.Logf("validated %d fixtures across %d providers", count, len(files))
}

func TestLoadFixture(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		missing    bool
	}{
		{"null root", `null`, false},
		{"missing parameters", `{"timeout":"1m"}`, true},
	} {
		t.Run(tc.name+" classification", func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "p", "b", tc.body)
			_, err := loadFixture(path, fixtureEnv)
			if err == nil || errors.Is(err, errMissingInput) != tc.missing {
				t.Fatalf("expected error with missing input=%v, got %v", tc.missing, err)
			}
		})
	}
	for _, tc := range []struct{ name, body string }{
		{"malformed", `{"parameters":`},
		{"unknown field", `{"config":{},"timeout":"1m"}`},
		{"missing parameters", `{"timeout":"1m"}`},
		{"null parameters", `{"parameters":null,"timeout":"1m"}`},
		{"zero timeout", `{"parameters":{},"timeout":"0s"}`},
		{"trailing document", `{"parameters":{},"timeout":"1m"} {}`},
		{"missing env", `{"parameters":{"task":"${MISSING}"},"timeout":"1m"}`},
		{"invalid data ref", `{"parameters":{},"timeout":"1m","test_data_ref_env":"BAD_REF"}`},
		{"conflicting refs", `{"parameters":{},"timeout":"1m","test_data_ref":{},"test_data_ref_env":"REF"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "p", "b", tc.body)
			if _, err := loadFixture(path, func(string) (string, bool) { return "", false }); err == nil {
				t.Fatal("expected invalid fixture error")
			}
		})
	}
	if _, err := loadFixture(filepath.Join(t.TempDir(), "missing.json"), fixtureEnv); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing fixture must remain distinguishable: %v", err)
	}
	path := writeFixture(t, t.TempDir(), "p", "b", `{"parameters":{"nested":["${VALUE}"]},"timeout":"1m"}`)
	value := "quoted \"value\"\n${DO_NOT_EXPAND_AGAIN}"
	f, err := loadFixture(path, func(string) (string, bool) { return value, true })
	if err != nil {
		t.Fatal(err)
	}
	if f.Parameters["nested"].([]any)[0] != value {
		t.Fatal("environment strings must be substituted safely without JSON injection or recursive expansion")
	}
}

func TestExperimentName(t *testing.T) {
	for _, tc := range []struct {
		name, fields, want string
		invalid            bool
	}{
		{name: "disabled", fields: ``, want: ""},
		{name: "generated", fields: `,"experiment":true`, want: "generated"},
		{name: "literal", fields: `,"experiment_name":"shared-smoke"`, want: "shared-smoke"},
		{name: "environment", fields: `,"experiment_name":"${MLFLOW_EXPERIMENT_NAME}"`, want: "team-smoke"},
		{name: "overrides generated", fields: `,"experiment":true,"experiment_name":"shared-smoke"`, want: "shared-smoke"},
		{name: "overrides disabled", fields: `,"experiment":false,"experiment_name":"shared-smoke"`, want: "shared-smoke"},
		{name: "empty literal", fields: `,"experiment_name":""`, want: ""},
		{name: "blank", fields: `,"experiment_name":"  "`, invalid: true},
		{name: "missing environment", fields: `,"experiment_name":"${MISSING}"`, invalid: true},
		{name: "empty environment", fields: `,"experiment_name":"${EMPTY}"`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "p", "b", `{"parameters":{},"timeout":"1m"`+tc.fields+`}`)
			f, err := loadFixture(path, func(key string) (string, bool) {
				switch key {
				case "MLFLOW_EXPERIMENT_NAME":
					return "team-smoke", true
				case "EMPTY":
					return "", true
				default:
					return "", false
				}
			})
			if tc.invalid {
				if err == nil {
					t.Fatal("expected invalid experiment configuration")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			job := f.jobConfig("p", "b", api.ModelRef{Name: "model", URL: "http://model.example"})
			if tc.want == "" {
				if job.Experiment != nil {
					t.Fatal("experiment should be disabled")
				}
				return
			}
			if job.Experiment == nil {
				t.Fatal("experiment reference missing")
			}
			want := tc.want
			if want == "generated" {
				want = job.Name
			}
			if job.Experiment.Name != want {
				t.Fatalf("experiment name = %q; want %q", job.Experiment.Name, want)
			}
		})
	}
}

func TestFixturePaths(t *testing.T) {
	if got, want := fixturePath("testdata", "provider:name", "arc:challenge"), filepath.Join("testdata", "provider%3Aname", "arc%3Achallenge.json"); got != want {
		t.Fatalf("fixture path = %q; want %q", got, want)
	}
	seen := make(map[string]bool)
	for _, id := range []string{"../escape", "..", ".", "a/b", "a%2Fb", "a:b", "a%3Ab", "a.b", "a%2Eb"} {
		path := fixturePath("testdata", id, id)
		rel, err := filepath.Rel("testdata", path)
		if err != nil || strings.HasPrefix(rel, "..") || len(strings.Split(rel, string(filepath.Separator))) != 2 {
			t.Fatalf("unsafe fixture path for %q: %s", id, path)
		}
		if seen[path] {
			t.Fatalf("filename collision for %q", id)
		}
		seen[path] = true
	}
}

func TestDiscover(t *testing.T) {
	for _, mode := range []string{"pagination", "repeated", "empty-page", "http-error", "duplicate-benchmark"} {
		t.Run(mode, func(t *testing.T) {
			var offsets []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/providers") {
					offset := r.URL.Query().Get("offset")
					offsets = append(offsets, offset)
					if r.URL.Query().Get("limit") != "100" {
						t.Error("missing page limit")
					}
					if mode == "http-error" {
						w.WriteHeader(503)
						return
					}
					if mode == "empty-page" {
						_, _ = fmt.Fprint(w, `{"total_count":2,"items":[]}`)
						return
					}
					id := "p1"
					if offset == "1" && mode != "repeated" {
						id = "p2"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 2, "items": []any{map[string]any{"resource": map[string]any{"id": id}}}})
					return
				}
				id := filepath.Base(r.URL.Path)
				benchmarks := []any{map[string]any{"id": "b"}}
				if mode == "duplicate-benchmark" {
					benchmarks = append(benchmarks, benchmarks[0])
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"resource": map[string]any{"id": id}, "benchmarks": benchmarks})
			}))
			defer server.Close()
			client := evalhubclient.NewClient(server.URL).WithMaxRetries(0)
			providers, err := discover(t.Context(), client)
			if mode != "pagination" {
				if err == nil {
					t.Fatal("expected discovery error")
				}
				return
			}
			if err != nil || len(providers) != 2 || strings.Join(offsets, ",") != "0,1" {
				t.Fatalf("pagination providers=%v offsets=%v err=%v", providers, offsets, err)
			}
		})
	}
}

func TestRetryableSmokePollTransportErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"request timeout", context.DeadlineExceeded, true},
		{"DNS failure", &net.DNSError{Err: "no such host", IsNotFound: true}, false},
		{"connection refused", errors.New("connection refused"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &url.Error{Op: "Get", URL: "http://evalhub.test", Err: tc.err}
			if got := retryableSmokePoll(t.Context(), err); got != tc.want {
				t.Errorf("retryableSmokePoll = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestRetryableSmokePollHTTPStatuses(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{
		{408, true}, {429, true}, {502, true}, {503, true}, {504, true},
		{400, false}, {401, false}, {404, false}, {500, false},
	} {
		if got := retryableSmokePoll(t.Context(), &evalhubclient.APIError{StatusCode: tc.status}); got != tc.want {
			t.Errorf("HTTP %d: retryableSmokePoll = %t, want %t", tc.status, got, tc.want)
		}
	}
}

func TestWaitForCompletion(t *testing.T) {
	for _, mode := range []string{"completed", "failed", "partially_failed", "cancelled", "timeout", "wrong-status", "wrong-result", "no-results", "http-error", "transient-408", "persistent-503"} {
		t.Run(mode, func(t *testing.T) {
			var polls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt := polls.Add(1)
				if mode == "transient-408" && attempt == 1 {
					w.WriteHeader(http.StatusRequestTimeout)
					return
				}
				if mode == "persistent-503" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if mode == "http-error" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				state := mode
				if strings.HasPrefix(mode, "wrong-") || mode == "no-results" || mode == "transient-408" {
					state = "completed"
				}
				if mode == "timeout" {
					state = "running"
				}
				job := api.EvaluationJobResource{
					Status:  &api.EvaluationJobStatus{EvaluationJobState: api.EvaluationJobState{State: api.OverallState(state)}, Benchmarks: []api.BenchmarkStatus{{ID: "b", ProviderID: "p", Status: api.StateCompleted}}},
					Results: &api.EvaluationJobResults{Benchmarks: []api.BenchmarkResult{{ID: "b", ProviderID: "p"}}},
				}
				if mode == "wrong-status" {
					job.Status.Benchmarks[0].ProviderID = "other"
				}
				if mode == "wrong-result" {
					job.Results.Benchmarks[0].ID = "other"
				}
				if mode == "no-results" {
					job.Results = nil
				}
				_ = json.NewEncoder(w).Encode(job)
			}))
			defer server.Close()
			timeout := time.Second
			if mode == "timeout" || mode == "persistent-503" {
				timeout = 50 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			err := waitForCompletion(ctx, evalhubclient.NewClient(server.URL).WithMaxRetries(0), "job", "p", "b", time.Millisecond)
			wantSuccess := mode == "completed" || mode == "transient-408"
			if wantSuccess && err != nil {
				t.Fatal(err)
			}
			if !wantSuccess && err == nil {
				t.Fatal("expected failure")
			}
			wantDeadline := mode == "timeout" || mode == "persistent-503"
			if errors.Is(err, context.DeadlineExceeded) != wantDeadline {
				t.Fatalf("deadline error = %v, want deadline: %t", err, wantDeadline)
			}
			switch mode {
			case "http-error":
				if got := polls.Load(); got != 1 {
					t.Errorf("polls = %d, want 1", got)
				}
			case "transient-408":
				if got := polls.Load(); got != 2 {
					t.Errorf("polls = %d, want 2", got)
				}
			case "persistent-503":
				if !strings.Contains(err.Error(), "last poll error") || !strings.Contains(err.Error(), "HTTP 503") {
					t.Errorf("expected last HTTP 503 poll error in deadline diagnostic: %v", err)
				}
			}
		})
	}
}

func TestCleanupJob(t *testing.T) {
	// Pin the backoff so the 500 case does not sleep through ambient exponential
	// backoff (default 500ms+1s+2s, worse if FVT_RETRY_DELAY is exported). The
	// outcome assertions hold for any retry count, so FVT_MAX_RETRIES stays ambient.
	t.Setenv("FVT_RETRY_DELAY", "1ms")
	for _, status := range []int{204, 404, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.Query().Get("hard_delete") != "true" {
					t.Error("cleanup must hard-delete runtime resources and record")
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			err := cleanupJob(t.Context(), server.Client(), server.URL, "job")
			if (err != nil) != (status == 500) {
				t.Fatalf("unexpected cleanup outcome: %v", err)
			}
		})
	}
}

// A stalled first DELETE attempt must not consume the overall cleanup budget:
// the per-attempt deadline fires, and the retry helper still sends a second
// DELETE within the shared context. Pin the retry budget: the test expects a
// second DELETE, so it must pass regardless of the caller's environment.
func TestCleanupJobRetriesAfterAttemptTimeout(t *testing.T) {
	t.Setenv("FVT_MAX_RETRIES", "1")
	t.Setenv("FVT_RETRY_DELAY", "1ms")
	var mu sync.Mutex
	var deletes int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Error("cleanup must hard-delete runtime resources and record")
			return
		}
		mu.Lock()
		deletes++
		attempt := deletes
		mu.Unlock()
		if attempt == 1 {
			// Stall until the client gives up on this attempt; the shared
			// cleanup context must still be active afterwards.
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := cleanupJobWithTimeout(ctx, server.Client(), server.URL, "job", 100*time.Millisecond); err != nil {
		t.Fatalf("cleanupJobWithTimeout: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if deletes != 2 {
		t.Fatalf("expected a second DELETE after the first attempt timed out, got %d DELETE attempt(s)", deletes)
	}
}

// Exercise the actual test entry point in a child process so skips, failures,
// t.Parallel and cleanup are checked without contaminating the parent result.
func TestSmokeHarness(t *testing.T) {
	for _, mode := range []string{"parallel", "zero-configured", "missing-input", "missing-data-ref", "missing-parameters", "missing-timeout", "missing-model", "malformed", "failed", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			if mode != "zero-configured" {
				for _, provider := range []string{"p1", "p2"} {
					timeout := "5s"
					if mode == "timeout" {
						timeout = "100ms"
					}
					extra := `{"parameters":{"task":"${BENCHMARK_REQUIRED_INPUT}"},"timeout":"1m"}`
					switch mode {
					case "missing-data-ref":
						extra = `{"parameters":{},"timeout":"1m","test_data_ref_env":"BENCHMARK_REQUIRED_INPUT"}`
					case "missing-parameters":
						extra = `{"timeout":"1m"}`
					case "missing-timeout":
						extra = `{"parameters":{}}`
					case "missing-model":
						extra = `{"parameters":{},"timeout":"1m","model":{}}`
					case "malformed":
						extra = `{"parameters":`
					}
					writeFixture(t, root, provider, "missing", extra)
					writeFixture(t, root, provider, "b", fmt.Sprintf(`{"parameters":{"num_examples":1},"timeout":%q}`, timeout))
				}
			}
			var mu sync.Mutex
			jobs := make(map[string]string)
			created, deleted, active, maxActive := 0, 0, 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-Tenant") != "tenant" || r.Header.Get("X-User") != "user" {
					t.Error("missing API identity headers")
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/providers"):
					_, _ = fmt.Fprint(w, `{"total_count":2,"items":[{"resource":{"id":"p1"}},{"resource":{"id":"p2"}}]}`)
				case strings.Contains(r.URL.Path, "/providers/"):
					id := filepath.Base(r.URL.Path)
					_ = json.NewEncoder(w).Encode(map[string]any{"resource": map[string]any{"id": id}, "benchmarks": []any{map[string]any{"id": "b"}, map[string]any{"id": "missing"}}})
				case r.Method == http.MethodPost:
					var job api.EvaluationJobConfig
					if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					if len(job.Benchmarks) != 1 || job.Benchmarks[0].ID != "b" || job.Benchmarks[0].Parameters["num_examples"] != float64(1) {
						t.Error("incorrect single-benchmark request")
						w.WriteHeader(400)
						return
					}
					created++
					active++
					if active > maxActive {
						maxActive = active
					}
					id := fmt.Sprint(created)
					jobs[id] = job.Benchmarks[0].ProviderID
					w.WriteHeader(202)
					_ = json.NewEncoder(w).Encode(map[string]any{"resource": map[string]any{"id": id}})
				case r.Method == http.MethodDelete:
					if r.URL.Query().Get("hard_delete") != "true" {
						t.Error("expected hard delete")
					}
					deleted++
					active--
					w.WriteHeader(204)
				default:
					id := filepath.Base(r.URL.Path)
					state := "running"
					if created == 2 && mode != "timeout" {
						state = "completed"
					}
					if mode == "failed" {
						state = "failed"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"status":  map[string]any{"state": state, "benchmarks": []any{map[string]any{"provider_id": jobs[id], "id": "b", "status": "completed"}}},
						"results": map[string]any{"benchmarks": []any{map[string]any{"provider_id": jobs[id], "id": "b"}}},
					})
				}
			}))
			defer server.Close()
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBenchmarkSmoke$", "-test.v", "-test.parallel=2", "-test.timeout=1m")
			overrides := map[string]string{"BENCHMARK_SMOKE": "1", "SERVER_URL": server.URL, "MODEL_NAME": "smoke", "MODEL_URL": "http://model.example/v1", "BENCHMARK_CONFIG_DIR": root, "BENCHMARK_POLL_INTERVAL": "1ms", "EVALHUB_TOKEN": "test-token", "X_TENANT": "tenant", "X_USER": "user", "EVALHUB_CA_CERT_PATH": "", "MODEL_AUTH_SECRET_REF": "", "BENCHMARK_REQUIRED_INPUT": ""}
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				if _, ok := overrides[key]; !ok {
					cmd.Env = append(cmd.Env, entry)
				}
			}
			for key, value := range overrides {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			output, err := cmd.CombinedOutput()
			wantSuccess := mode == "parallel" || strings.HasPrefix(mode, "missing-")
			if wantSuccess && err != nil {
				t.Fatalf("smoke suite failed: %v\n%s", err, output)
			}
			if !wantSuccess && err == nil {
				t.Fatalf("smoke suite should fail:\n%s", output)
			}
			mu.Lock()
			defer mu.Unlock()
			if mode == "zero-configured" {
				if created != 0 || !strings.Contains(string(output), "no configured benchmarks were submitted") {
					t.Fatalf("zero-configured run: created=%d\n%s", created, output)
				}
				for _, message := range []string{"missing JSON fixture for provider", "benchmark", "make generate-benchmark-configs", root} {
					if !strings.Contains(string(output), message) {
						t.Fatalf("missing fixture diagnostic %q:\n%s", message, output)
					}
				}
			} else if created != 2 || deleted != 2 {
				t.Fatalf("created=%d deleted=%d\n%s", created, deleted, output)
			}
			if wantSuccess && (!strings.Contains(string(output), "missing required") || !strings.Contains(string(output), "skipped=2 submitted=2")) {
				t.Fatalf("missing input diagnostic or counts absent:\n%s", output)
			}
			if mode == "malformed" && !strings.Contains(string(output), "unexpected EOF") {
				t.Fatalf("malformed fixture did not fail clearly:\n%s", output)
			}
			if mode == "parallel" && maxActive != 2 {
				t.Fatalf("cross-provider parallelism was %d\n%s", maxActive, output)
			}
			if mode != "zero-configured" && mode != "malformed" && !strings.Contains(string(output), "--- SKIP:") {
				t.Fatalf("missing input was not skipped:\n%s", output)
			}
		})
	}
}

func TestSmokeEnvAliases(t *testing.T) {
	for _, tc := range []struct{ primary, alias string }{
		{"EVALHUB_TOKEN", "AUTH_TOKEN"},
		{"JUDGE_MODEL_NAME", "JUDGE_MODEL"},
		{"JUDGE_BASE_URL", "JUDGE_API_BASE"},
		{"JUDGE_BASE_URL", "JUDGE_PROXY_URL"},
	} {
		t.Run(tc.alias, func(t *testing.T) {
			for _, key := range []string{"EVALHUB_TOKEN", "AUTH_TOKEN", "JUDGE_MODEL_NAME", "JUDGE_MODEL", "JUDGE_BASE_URL", "JUDGE_API_BASE", "JUDGE_PROXY_URL"} {
				t.Setenv(key, "")
			}
			t.Setenv(tc.alias, "alias-value")
			if got, ok := smokeEnv(tc.primary); !ok || got != "alias-value" {
				t.Fatalf("alias lookup = %q, %v", got, ok)
			}
			t.Setenv(tc.primary, "primary-value")
			if got, _ := smokeEnv(tc.primary); got != "primary-value" {
				t.Fatalf("primary must win: %q", got)
			}
		})
	}
}

func TestProgressInterval(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		want    time.Duration
		wantErr bool
	}{
		{"default", "", 5 * time.Minute, false},
		{"disabled", "0", 0, false},
		{"explicit", "30s", 30 * time.Second, false},
		{"whitespace", " 1m ", time.Minute, false},
		{"invalid", "soon", 0, true},
		{"negative", "-1m", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BENCHMARK_PROGRESS_INTERVAL", tc.value)
			got, err := progressInterval()
			if (err != nil) != tc.wantErr {
				t.Fatalf("progressInterval() error = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && got != tc.want {
				t.Fatalf("progressInterval() = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestBenchmarkProgressLine(t *testing.T) {
	progress := &benchmarkProgress{}
	progress.selected.Add(3)
	progress.running.Add(1)
	progress.finished.Add(1)
	progress.passed.Add(1)
	want := "benchmarks: total=3 finished=1 running=1 passed=1 failed=0 skipped=0 remaining=2"
	if got := progress.line(); got != want {
		t.Fatalf("line() = %q, want %q", got, want)
	}
}

func TestBenchmarkProgressHeartbeatStops(t *testing.T) {
	progress := &benchmarkProgress{}
	progress.selected.Add(1)
	stop := progress.heartbeat(t, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	stop()
	// A disabled heartbeat must still return a usable stop function.
	progress.heartbeat(t, 0)()
}
