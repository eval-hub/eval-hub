package benchmarks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/validation"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/eval-hub/eval-hub/pkg/evalhubclient"
	validator "github.com/go-playground/validator/v10"
	"github.com/google/uuid"
)

// These tests intentionally use the live provider catalog, not the checked-in YAML.
// Fixture coverage of the checked-in catalog is checked separately in config_test.go.
func TestBenchmarkSmoke(t *testing.T) {
	if os.Getenv("BENCHMARK_SMOKE") != "1" {
		t.Skip("set BENCHMARK_SMOKE=1 or use make test-benchmarks to run live evaluations")
	}
	baseURL := requiredEnv(t, "SERVER_URL")
	model := api.ModelRef{Name: requiredEnv(t, "MODEL_NAME"), URL: requiredEnv(t, "MODEL_URL")}
	if secret := os.Getenv("MODEL_AUTH_SECRET_REF"); secret != "" {
		model.Auth = &api.ModelAuth{SecretRef: secret}
	}
	httpClient, err := newHTTPClient()
	if err != nil {
		t.Fatal(err)
	}
	client := evalhubclient.NewClient(baseURL).WithHTTPClient(httpClient).WithMaxRetries(0)
	validate, err := validation.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	providers, err := discover(ctx, client)
	cancel()
	if err != nil {
		t.Fatalf("discover providers: %v", err)
	}
	fixtureRoot := os.Getenv("BENCHMARK_CONFIG_DIR")
	if fixtureRoot == "" {
		fixtureRoot = "testdata"
	}
	poll := 2 * time.Second
	if value := os.Getenv("BENCHMARK_POLL_INTERVAL"); value != "" {
		poll, err = positiveDuration(value)
		if err != nil {
			t.Fatalf("BENCHMARK_POLL_INTERVAL: %v", err)
		}
	}
	beatEvery, err := progressInterval()
	if err != nil {
		t.Fatal(err)
	}
	progress := &benchmarkProgress{}
	var configured, skipped, submitted atomic.Int64
	t.Cleanup(func() {
		t.Logf("benchmarks: configured=%d skipped=%d submitted=%d", configured.Load(), skipped.Load(), submitted.Load())
		t.Log(progress.line())
		if submitted.Load() == 0 {
			t.Error("no configured benchmarks were submitted")
		}
	})
	catalog := 0
	for _, provider := range providers {
		catalog += len(provider.Benchmarks)
	}
	t.Logf("benchmarks: discovered=%d providers=%d", catalog, len(providers))
	// A single level of parallel subtests gives one global -parallel bound even
	// when benchmarks belong to different providers.
	for _, provider := range providers {
		for _, benchmark := range provider.Benchmarks {
			t.Run(provider.Resource.ID+"/"+benchmark.ID, func(t *testing.T) {
				// Count the selection before pausing, so benchmarks excluded by
				// -run are not reported as still needing to run. Subtests only
				// resume after this loop returns, so the parent reports the
				// final selection.
				progress.selected.Add(1)
				t.Parallel()
				progress.running.Add(1)
				// Registered before the other cleanups below so it runs last
				// (cleanups are LIFO): the outcome then includes failures from
				// cleanups such as cleanupJob, which a defer would precede.
				t.Cleanup(func() { progress.finish(t) })
				path := fixturePath(fixtureRoot, provider.Resource.ID, benchmark.ID)
				fixture, err := loadBenchmarkFixture(path, provider.Resource.ID, benchmark.ID, smokeEnv)
				if errors.Is(err, os.ErrNotExist) {
					t.Fatalf("missing JSON fixture for provider %q benchmark %q: expected %s; run make generate-benchmark-configs from the repository root or add a reviewed fixture at this path", provider.Resource.ID, benchmark.ID, path)
				}
				if errors.Is(err, errMissingInput) {
					skipped.Add(1)
					t.Skipf("fixture %s: %v; supply the missing input to run this benchmark", path, err)
				}
				if err != nil {
					t.Fatalf("fixture %s: %v", path, err)
				}
				cacheHelper, err := fixture.configureInspectCache(provider.Resource.ID, benchmark.ID, smokeEnv)
				if err != nil {
					t.Fatalf("fixture %s: %v", path, err)
				}
				configured.Add(1)
				if fixture.Unbounded && os.Getenv("BENCHMARK_ALLOW_UNBOUNDED") != "1" {
					t.Fatal("adapter has no sample limit; review fixture notes and set BENCHMARK_ALLOW_UNBOUNDED=1 explicitly")
				}
				if fixture.Notes != "" {
					t.Log(fixture.Notes)
				}
				jobConfig := fixture.jobConfig(provider.Resource.ID, benchmark.ID, model)
				if err := validate.Struct(jobConfig); err != nil {
					var fields validator.ValidationErrors
					if errors.As(err, &fields) {
						missingOnly := true
						for _, field := range fields {
							if field.Tag() != "required" {
								missingOnly = false
							}
						}
						if missingOnly {
							skipped.Add(1)
							t.Skipf("fixture %s: missing required request inputs: %v; complete these fields to run this benchmark", path, err)
						}
					}
					t.Fatalf("invalid evaluation request: %v", err)
				}
				if cacheHelper != "" {
					stageInspectCache(t, cacheHelper, fixture.TestDataRef.PVC.ClaimName)
				}
				timeout, _ := positiveDuration(fixture.Timeout) // validated by loadFixture
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				started := time.Now()
				job, err := client.WithContext(ctx).CreateJob(jobConfig)
				if err != nil {
					t.Fatalf("submit: %v", err)
				}
				if job.Resource.ID == "" {
					t.Fatal("create response has no job ID")
				}
				submitted.Add(1)
				id := job.Resource.ID
				t.Cleanup(func() {
					// t.Context() is cancelled before cleanup; use an independent deadline.
					cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					if err := cleanupJob(cleanupCtx, httpClient, baseURL, id); err != nil {
						t.Errorf("cleanup job %s: %v", id, err)
					}
				})
				t.Logf("job=%s provider=%s benchmark=%s", id, provider.Resource.ID, benchmark.ID)
				if err := waitForCompletion(ctx, client, id, provider.Resource.ID, benchmark.ID, poll); err != nil {
					t.Fatalf("job=%s elapsed=%s: %v", id, time.Since(started).Round(time.Second), err)
				}
				t.Logf("job=%s completed in %s", id, time.Since(started).Round(time.Second))
			})
		}
	}
	// The subtests only resume once this function returns, so the selection is
	// final here. Report it before the run starts, then keep reporting it while
	// benchmarks are in flight so a long full-catalog sweep is readable.
	t.Log(progress.line())
	t.Cleanup(progress.heartbeat(t, beatEvery))
}

// benchmarkProgress counts benchmarks from the moment the -run selection is
// known until the suite ends, so a long full-catalog sweep reports how many
// benchmarks have finished and how many still need to run. Subtests run in
// parallel, so every counter is atomic.
type benchmarkProgress struct {
	selected atomic.Int64 // benchmarks the -run selection executes
	running  atomic.Int64 // benchmarks currently in flight
	finished atomic.Int64 // benchmarks with a pass, fail, or skip outcome
	passed   atomic.Int64
	failed   atomic.Int64
	skipped  atomic.Int64
}

// finish records a benchmark's outcome and logs the updated counts. It is
// registered as the subtest's first cleanup, so it runs after every later
// cleanup (LIFO) and also runs for skipped and failed benchmarks.
func (p *benchmarkProgress) finish(t *testing.T) {
	p.finished.Add(1)
	p.running.Add(-1)
	switch {
	case t.Skipped():
		p.skipped.Add(1)
	case t.Failed():
		p.failed.Add(1)
	default:
		p.passed.Add(1)
	}
	t.Log(p.line())
}

// line renders one progress line. remaining counts every selected benchmark
// that has not finished yet, including the ones currently running.
func (p *benchmarkProgress) line() string {
	total := p.selected.Load()
	finished := p.finished.Load()
	return fmt.Sprintf("benchmarks: total=%d finished=%d running=%d passed=%d failed=%d skipped=%d remaining=%d",
		total, finished, p.running.Load(), p.passed.Load(), p.failed.Load(), p.skipped.Load(), total-finished)
}

// heartbeat logs the progress line every interval until the returned stop
// function is called, so a run that is waiting behind one long job still shows
// how much is left. A non-positive interval disables it.
func (p *benchmarkProgress) heartbeat(t *testing.T, interval time.Duration) (stop func()) {
	if interval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				t.Log(p.line())
			}
		}
	}()
	// Register the returned stop function with t.Cleanup after the summary
	// cleanup so it runs first and the goroutine cannot outlive the test.
	return func() {
		close(done)
		<-stopped
	}
}

// progressInterval reads BENCHMARK_PROGRESS_INTERVAL, defaulting to five
// minutes. Zero disables the periodic progress line.
func progressInterval() (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv("BENCHMARK_PROGRESS_INTERVAL"))
	if value == "" {
		return 5 * time.Minute, nil
	}
	if value == "0" {
		return 0, nil
	}
	interval, err := positiveDuration(value)
	if err != nil {
		return 0, fmt.Errorf("BENCHMARK_PROGRESS_INTERVAL: %w", err)
	}
	return interval, nil
}

// smokeEnv accepts the aliases exported by the Shepard benchmark pipeline.
// The primary name wins when it is nonempty.
func smokeEnv(key string) (string, bool) {
	names := []string{key}
	switch key {
	case "EVALHUB_TOKEN":
		names = append(names, "AUTH_TOKEN")
	case "JUDGE_MODEL_NAME":
		names = append(names, "JUDGE_MODEL")
	case "JUDGE_BASE_URL":
		names = append(names, "JUDGE_API_BASE", "JUDGE_PROXY_URL")
	}
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok && strings.TrimSpace(value) != "" {
			return value, true
		}
	}
	return "", false
}

func requiredEnv(t *testing.T, key string) string {
	t.Helper()
	value := os.Getenv(key)
	if strings.TrimSpace(value) == "" {
		t.Fatalf("%s is required for an explicitly enabled smoke run", key)
	}
	return value
}

type fixture struct {
	Parameters       map[string]any   `json:"parameters"`
	MaxLengthEnv     string           `json:"max_length_env,omitempty"`
	TokenizerEnv     string           `json:"tokenizer_env,omitempty"`
	TokenizerPathEnv string           `json:"tokenizer_path_env,omitempty"`
	Timeout          string           `json:"timeout"`
	TestDataRef      *api.TestDataRef `json:"test_data_ref,omitempty"`
	TestDataRefEnv   string           `json:"test_data_ref_env,omitempty"`
	Offline          *struct {
		Parameters        map[string]any `json:"parameters,omitempty"`
		TestDataRefEnv    string         `json:"test_data_ref_env,omitempty"`
		BenchmarkScopedS3 bool           `json:"benchmark_scoped_s3,omitempty"`
	} `json:"offline,omitempty"`
	HardwareConfig *api.BenchmarkHardwareConfig `json:"hardware_config,omitempty"`
	Model          *api.ModelRef                `json:"model,omitempty"`
	Experiment     bool                         `json:"experiment,omitempty"`
	ExperimentName string                       `json:"experiment_name,omitempty"`
	Unbounded      bool                         `json:"unbounded,omitempty"`
	Notes          string                       `json:"notes,omitempty"`
}

// PathEscape encodes '/' and '%' so IDs cannot create directory traversals.
// Dot-only IDs need special handling because PathEscape leaves dots unchanged.
// Colons must also be encoded for Windows-compatible filenames.
func fileID(id string) string {
	return strings.NewReplacer(".", "%2E", ":", "%3A").Replace(url.PathEscape(id))
}

func fixturePath(root, provider, benchmark string) string {
	return filepath.Join(root, fileID(provider), fileID(benchmark)+".json")
}

var errMissingInput = errors.New("missing required input")

var envPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func expandValues(value any, lookup func(string) (string, bool)) (any, error) {
	switch v := value.(type) {
	case string:
		var missing string
		result := envPattern.ReplaceAllStringFunc(v, func(match string) string {
			key := match[2 : len(match)-1]
			value, ok := lookup(key)
			if !ok || strings.TrimSpace(value) == "" {
				missing = key
			}
			return value
		})
		if missing != "" {
			return nil, fmt.Errorf("%w: environment variable %s must be nonempty", errMissingInput, missing)
		}
		return result, nil
	case map[string]any:
		for key, item := range v {
			expanded, err := expandValues(item, lookup)
			if err != nil {
				return nil, err
			}
			v[key] = expanded
		}
	case []any:
		for i, item := range v {
			expanded, err := expandValues(item, lookup)
			if err != nil {
				return nil, err
			}
			v[i] = expanded
		}
	}
	return value, nil
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected exactly one JSON document")
	}
	return nil
}

func loadFixture(path string, lookup func(string) (string, bool)) (fixture, error) {
	return loadBenchmarkFixture(path, "", "", lookup)
}

func loadBenchmarkFixture(path, provider, benchmark string, lookup func(string) (string, bool)) (fixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return fixture{}, err
	}
	var raw map[string]any
	if err := decodeStrict(data, &raw); err != nil {
		return fixture{}, err
	}
	if raw == nil {
		return fixture{}, errors.New("fixture root must be a JSON object")
	}
	offline := raw["offline"]
	delete(raw, "offline")
	offlineActive := false
	if offline != nil {
		environment, _ := lookup("ENVIRONMENT_ID")
		offlineMode, _ := lookup("OFFLINE_TEST_MODE")
		offlineActive = offlineMode == "true" || strings.Contains(strings.ToLower(environment), "disconnected")
		if offlineActive {
			offline, err = expandValues(offline, lookup)
			if err != nil {
				return fixture{}, err
			}
			// Superseded base parameters may refer to connected-only inputs.
			if overrides, ok := offline.(map[string]any); ok {
				params, _ := raw["parameters"].(map[string]any)
				offlineParams, _ := overrides["parameters"].(map[string]any)
				for key := range offlineParams {
					delete(params, key)
				}
				refEnv, _ := overrides["test_data_ref_env"].(string)
				scopedS3, _ := overrides["benchmark_scoped_s3"].(bool)
				if refEnv != "" || scopedS3 {
					delete(raw, "test_data_ref")
					delete(raw, "test_data_ref_env")
				}
			}
		}
	}
	if _, err := expandValues(raw, lookup); err != nil {
		return fixture{}, err
	}
	if offline != nil {
		raw["offline"] = offline
	}
	data, err = json.Marshal(raw)
	if err != nil {
		return fixture{}, err
	}
	var f fixture
	if err := decodeStrict(data, &f); err != nil {
		return f, err
	}
	if _, ok := raw["parameters"]; !ok {
		return f, fmt.Errorf("%w: fixture field parameters must be a JSON object", errMissingInput)
	}
	if f.Parameters == nil {
		return f, errors.New("parameters must be a JSON object")
	}
	offlineMaxLength := false
	if offlineActive {
		for key, value := range f.Offline.Parameters {
			f.Parameters[key] = value
		}
		_, offlineMaxLength = f.Offline.Parameters["max_length"]
	}
	if f.MaxLengthEnv != "" {
		if value, ok := lookup(f.MaxLengthEnv); !offlineMaxLength && ok && strings.TrimSpace(value) != "" {
			maxLength, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || maxLength < 2 {
				return f, fmt.Errorf("%s must be an integer greater than one", f.MaxLengthEnv)
			}
			f.Parameters["max_length"] = maxLength
		}
		// JSON numbers decode as float64. Validate the fixture's fallback too.
		valid := false
		switch value := f.Parameters["max_length"].(type) {
		case int:
			valid = value >= 2
		case float64:
			valid = value >= 2 && value == float64(int(value))
		}
		if !valid {
			return f, errors.New("max_length_env requires an integer parameters.max_length greater than one")
		}
	}
	if f.ExperimentName != "" && strings.TrimSpace(f.ExperimentName) == "" {
		return f, errors.New("experiment_name must not be blank")
	}
	if f.TokenizerEnv != "" {
		// OpenAI-compatible smoke endpoints may serve a model name that does not
		// resolve as a HuggingFace repository. Providers that resolve a tokenizer
		// separately from the model name accept parameters.tokenizer, so let the
		// environment supply it instead of pinning an environment-specific value
		// in a shared fixture. A tokenizer the fixture pins (for example a staged
		// /test_data/tokenizer bundle) always wins.
		if value, ok := lookup(f.TokenizerEnv); ok && strings.TrimSpace(value) != "" {
			if _, pinned := f.Parameters["tokenizer"]; !pinned {
				f.Parameters["tokenizer"] = strings.TrimSpace(value)
			}
		}
	}
	if f.TokenizerPathEnv != "" {
		// RULER generates its synthetic datasets with a tokenizer resolved from
		// parameters.tokenizer_path, falling back to the model name. The same
		// non-Hub model name caveat applies, so let the environment supply a
		// real tokenizer; a tokenizer the fixture pins always wins.
		if value, ok := lookup(f.TokenizerPathEnv); ok && strings.TrimSpace(value) != "" {
			if _, pinned := f.Parameters["tokenizer_path"]; !pinned {
				f.Parameters["tokenizer_path"] = strings.TrimSpace(value)
			}
		}
	}
	if strings.TrimSpace(f.Timeout) == "" {
		return f, fmt.Errorf("%w: fixture field timeout must be a positive Go duration (for example 5m)", errMissingInput)
	}
	if _, err := positiveDuration(f.Timeout); err != nil {
		return f, fmt.Errorf("timeout: %w", err)
	}
	if offlineActive {
		if f.Offline.TestDataRefEnv != "" {
			f.TestDataRef = nil
			f.TestDataRefEnv = f.Offline.TestDataRefEnv
		}
		if f.Offline.BenchmarkScopedS3 {
			var override string
			if f.Offline.TestDataRefEnv != "" {
				override, _ = lookup(f.Offline.TestDataRefEnv)
			}
			if strings.TrimSpace(override) == "" {
				if provider == "" || benchmark == "" {
					return f, errors.New("benchmark_scoped_s3 requires provider and benchmark IDs")
				}
				f.TestDataRef = benchmarkTestDataRef(provider, benchmark, lookup)
				f.TestDataRefEnv = ""
			}
		}
	}
	if f.TestDataRefEnv != "" {
		if f.TestDataRef != nil {
			return f, errors.New("use either test_data_ref or test_data_ref_env")
		}
		value, ok := lookup(f.TestDataRefEnv)
		if !ok || strings.TrimSpace(value) == "" {
			return f, fmt.Errorf("%w: environment variable %s must contain a TestDataRef JSON object for a tiny staged dataset", errMissingInput, f.TestDataRefEnv)
		}
		if err := decodeStrict([]byte(value), &f.TestDataRef); err != nil {
			return f, fmt.Errorf("%s: invalid TestDataRef: %w", f.TestDataRefEnv, err)
		}
		if f.TestDataRef == nil {
			return f, errors.New("test data reference cannot be null")
		}
	}
	return f, nil
}

// Keep this layout aligned with benchmarkTestDataKey in the provider FVT helper.
func benchmarkTestDataRef(provider, benchmark string, lookup func(string) (string, bool)) *api.TestDataRef {
	valueOrDefault := func(name, fallback string) string {
		value, _ := lookup(name)
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
		return fallback
	}
	return &api.TestDataRef{
		S3: &api.S3TestDataRef{
			Bucket:    valueOrDefault("TEST_DATA_S3_BUCKET", "mlpipeline"),
			Key:       "offline/fvt/benchmarks/" + provider + "/" + benchmark + "/",
			SecretRef: valueOrDefault("TEST_DATA_S3_SECRET_REF", "minio-test"),
		},
	}
}

func positiveDuration(value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("expected a positive duration, got %q", value)
	}
	return duration, nil
}

// configureInspectCache returns the helper to invoke when this evaluation
// needs its own claim. A caller can also supply a pre-staged claim.
func (f *fixture) configureInspectCache(provider, benchmark string, lookup func(string) (string, bool)) (string, error) {
	petri := strings.HasPrefix(benchmark, "inspect/petri-")
	bloom := strings.HasPrefix(benchmark, "inspect/bloom-")
	if provider != "inspect" || (!petri && !bloom) {
		return "", nil
	}
	environment, _ := lookup("ENVIRONMENT_ID")
	environment = strings.ToLower(environment)
	disconnected := strings.Contains(environment, "disconnected")
	if !disconnected && strings.Contains(environment, "connected") {
		return "", nil
	}
	const claimEnv = "INSPECT_TIKTOKEN_PVC_CLAIM_NAME"
	const helperEnv = "INSPECT_TIKTOKEN_PVC_HELPER"
	claim, _ := lookup(claimEnv)
	claim = strings.TrimSpace(claim)
	helper, _ := lookup(helperEnv)
	helper = strings.TrimSpace(helper)
	if claim == "" && helper == "" && !disconnected {
		return "", nil
	}
	switch {
	case f.TestDataRef != nil:
		if f.TestDataRef.PVC == nil {
			return "", errors.New("Inspect smoke cache requires a PVC test_data_ref")
		}
		helper = "" // A fixture can already name a staged claim and subpath.
	case claim != "" && helper != "":
		return "", fmt.Errorf("set only one of %s or %s", claimEnv, helperEnv)
	case claim != "":
		f.TestDataRef = &api.TestDataRef{PVC: &api.PVCTestDataRef{ClaimName: claim}}
	case helper != "":
		f.TestDataRef = &api.TestDataRef{PVC: &api.PVCTestDataRef{ClaimName: "evalhub-inspect-" + uuid.NewString()}}
	default:
		return "", fmt.Errorf("set %s or %s for disconnected Petri and Bloom smoke tests", claimEnv, helperEnv)
	}
	if _, pinned := f.Parameters["tiktoken_cache_dir"]; !pinned {
		cacheDir, _ := lookup("INSPECT_TIKTOKEN_CACHE_DIR")
		cacheDir = strings.TrimSpace(cacheDir)
		if cacheDir == "" {
			cacheDir = "/test_data/tiktoken"
		}
		f.Parameters["tiktoken_cache_dir"] = cacheDir
	}
	return helper, nil
}

func stageInspectCache(t *testing.T, helper, claim string) {
	t.Helper()
	// Register claim cleanup before provisioning or submitting the job. Job
	// deletion runs first, and PVC protection handles any terminating pods.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if output, err := exec.CommandContext(ctx, helper, "delete", claim).CombinedOutput(); err != nil {
			t.Errorf("delete Inspect cache claim %s: %v\n%s", claim, err, output)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, helper, "create", claim).CombinedOutput()
	if err != nil {
		t.Fatalf("stage Inspect cache claim %s: %v\n%s", claim, err, output)
	}
	t.Logf("staged Inspect cache claim %s", claim)
}

func (f fixture) jobConfig(provider, benchmark string, model api.ModelRef) api.EvaluationJobConfig {
	if f.Model != nil {
		auth := model.Auth
		model = *f.Model
		// ATIF and MTEB override model selection while still needing the
		// runner's model-auth Secret. An explicit fixture Secret takes precedence.
		if model.Auth == nil {
			model.Auth = auth
		}
	}
	name := "benchmark-smoke-" + uuid.NewString()
	job := api.EvaluationJobConfig{
		Name: name, Model: &model, Tags: []string{"benchmark-smoke"},
		Benchmarks: []api.EvaluationBenchmarkConfig{{
			Ref: api.Ref{ID: benchmark}, ProviderID: provider, Parameters: f.Parameters,
			TestDataRef: f.TestDataRef, HardwareConfig: f.HardwareConfig,
		}},
	}
	if f.ExperimentName != "" {
		job.Experiment = &api.ExperimentConfig{Name: f.ExperimentName}
	} else if f.Experiment {
		job.Experiment = &api.ExperimentConfig{Name: name}
	}
	return job
}

func discover(ctx context.Context, client *evalhubclient.Client) ([]api.ProviderResource, error) {
	const limit = 100
	var providers []api.ProviderResource
	seen := make(map[string]bool)
	for offset := 0; ; {
		page, err := client.WithContext(ctx).ListProviders(evalhubclient.WithLimit(limit), evalhubclient.WithOffset(offset))
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			id := item.Resource.ID
			if id == "" || seen[id] {
				return nil, fmt.Errorf("empty or repeated provider ID %q during pagination", id)
			}
			seen[id] = true
			provider, err := client.WithContext(ctx).GetProvider(id)
			if err != nil {
				return nil, fmt.Errorf("provider %s: %w", id, err)
			}
			if provider.Resource.ID != id {
				return nil, fmt.Errorf("provider %s returned mismatched ID %q", id, provider.Resource.ID)
			}
			benchmarks := make(map[string]bool)
			for _, b := range provider.Benchmarks {
				if b.ID == "" || benchmarks[b.ID] {
					return nil, fmt.Errorf("provider %s: empty or duplicate benchmark ID %q", id, b.ID)
				}
				benchmarks[b.ID] = true
			}
			providers = append(providers, *provider)
		}
		offset += len(page.Items)
		if page.Next == nil && offset >= page.TotalCount {
			break
		}
		if len(page.Items) == 0 {
			return nil, errors.New("provider pagination did not advance")
		}
	}
	return providers, nil
}

func waitForCompletion(ctx context.Context, client *evalhubclient.Client, id, provider, benchmark string, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	last := "no status received"
	var lastPollErr error
	for ctx.Err() == nil {
		job, err := client.WithContext(ctx).GetJob(id)
		if err != nil && ctx.Err() != nil {
			break
		}
		lastPollErr = err
		if err != nil && !retryableSmokePoll(ctx, err) {
			return fmt.Errorf("poll: %w; last status: %s", err, last)
		}
		if err == nil && job.Status != nil {
			diagnostic, _ := json.Marshal(job.Status)
			last = string(diagnostic)
			if job.Status.State.IsTerminalState() {
				if job.Status.State != api.OverallStateCompleted {
					return fmt.Errorf("evaluation did not complete: %s", last)
				}
				completed := false
				for _, b := range job.Status.Benchmarks {
					if b.ID == benchmark && b.ProviderID == provider && b.Status == api.StateCompleted {
						completed = true
					}
				}
				if !completed {
					return fmt.Errorf("matching benchmark is not completed: %s", last)
				}
				if job.Results != nil {
					for _, result := range job.Results.Benchmarks {
						if result.ID == benchmark && result.ProviderID == provider {
							return nil
						}
					}
				}
				return errors.New("completed job has no matching benchmark result")
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	if lastPollErr != nil {
		return fmt.Errorf("%w; last poll error: %v; last status: %s", ctx.Err(), lastPollErr, last)
	}
	return fmt.Errorf("%w; last status: %s", ctx.Err(), last)
}

func retryableSmokePoll(ctx context.Context, err error) bool {
	var apiErr *evalhubclient.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}
	var transportErr *url.Error
	return errors.As(err, &transportErr) && transportErr.Timeout() && testhelpers.IsRetryableTransportError(transportErr, ctx)
}

type identityTransport struct {
	base                http.RoundTripper
	token, tenant, user string
}

func (tr identityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if tr.token != "" {
		req.Header.Set("Authorization", "Bearer "+tr.token)
	}
	if tr.tenant != "" {
		req.Header.Set("X-Tenant", tr.tenant)
	}
	if tr.user != "" {
		req.Header.Set("X-User", tr.user)
	}
	return tr.base.RoundTrip(req)
}

func newHTTPClient() (*http.Client, error) {
	baseURL, err := url.Parse(os.Getenv("SERVER_URL"))
	if err != nil || baseURL.Host == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.RawQuery != "" || baseURL.Fragment != "" || baseURL.User != nil {
		return nil, errors.New("SERVER_URL must be an HTTP(S) base URL without credentials, query, or fragment")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Temporarily allow cluster routes with untrusted certificates in smoke tests.
		InsecureSkipVerify: true,
	}
	if path := os.Getenv("EVALHUB_CA_CERT_PATH"); path != "" {
		pem, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("EVALHUB_CA_CERT_PATH contains no PEM certificates")
		}
		transport.TLSClientConfig.RootCAs = pool
	}
	token, _ := smokeEnv("EVALHUB_TOKEN")
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: identityTransport{base: transport, token: token, tenant: os.Getenv("X_TENANT"), user: os.Getenv("X_USER")},
		// Do not forward identity headers to redirects, including a different host.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// cleanupAttemptTimeout bounds each individual DELETE attempt, independent of
// the overall cleanup budget carried by ctx: a stalled attempt must not
// consume the whole budget and starve the retry. The deadline is enforced
// through the http.Client's per-attempt Timeout rather than a child request
// context, so the shared cleanup context stays active and the retry helper
// treats the timeout as a transient (retryable) transport error.
const cleanupAttemptTimeout = 10 * time.Second

func cleanupJob(ctx context.Context, client *http.Client, baseURL, id string) error {
	return cleanupJobWithTimeout(ctx, client, baseURL, id, cleanupAttemptTimeout)
}

func cleanupJobWithTimeout(ctx context.Context, client *http.Client, baseURL, id string, attemptTimeout time.Duration) error {
	// Hard deletion also removes runtime resources; it does not leave cancelled
	// evaluation records behind. Use the same authenticated transport as discovery.
	endpoint := strings.TrimRight(baseURL, "/") + "/api/v1/evaluations/jobs/" + url.PathEscape(id) + "?hard_delete=true"
	// Copy the client so the per-attempt deadline neither mutates the caller's
	// shared client nor cancels the caller's context. Keep a shorter existing
	// Timeout untouched.
	attemptClient := *client
	if attemptClient.Timeout <= 0 || attemptClient.Timeout > attemptTimeout {
		attemptClient.Timeout = attemptTimeout
	}
	maxRetries, retryDelay := testhelpers.FVTRetryConfig()
	resp, err := testhelpers.DoWithRetry(
		&attemptClient,
		func() (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
		},
		maxRetries, retryDelay,
		func(code int) bool { return code >= 500 },
		func(f string, a ...any) { fmt.Printf(f, a...) },
		func(f string, a ...any) { fmt.Printf(f, a...) },
	)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("hard delete returned HTTP %d", resp.StatusCode)
	}
	return nil
}
