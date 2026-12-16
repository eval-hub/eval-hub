package collectiongenerationquality

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/eval-hub/eval-hub/internal/testhelpers"
	"github.com/eval-hub/eval-hub/pkg/api"
	"github.com/google/uuid"
)

const (
	promptFile  = "customer_support_prompt.json"
	ratingsFile = "customer_support_benchmark_capability_ratings.json"
	catalogFile = "evalhub_benchmark_index.json"
)

type qualityRun struct {
	client         fvtClient
	request        api.CollectionGenerationRequest
	profile        promptProfile
	ratings        map[benchmarkKey]map[string]float64
	catalog        map[benchmarkKey][]string
	catalogEntries []catalogEntry
	reportDir      string
	waitDeadline   time.Duration
	waitInterval   time.Duration
}

type attemptReport struct {
	Attempt      int             `json:"attempt"`
	GenerationID string          `json:"generation_id,omitempty"`
	Collection   json.RawMessage `json:"collection,omitempty"`
	Score        *proposalScore  `json:"score,omitempty"`
	Error        string          `json:"error,omitempty"`
}

type scoreStats struct {
	Count int     `json:"count"`
	Mean  float64 `json:"mean"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
}

func (s *scoreStats) add(value float64) {
	if s.Count == 0 {
		s.Min, s.Max = value, value
	}
	s.Count++
	s.Mean += (value - s.Mean) / float64(s.Count)
	s.Min, s.Max = min(s.Min, value), max(s.Max, value)
}

type runReport struct {
	PromptID          string                `json:"prompt_id"`
	Model             string                `json:"model"`
	ProviderIDs       []string              `json:"provider_ids"`
	MaxBenchmarks     int                   `json:"max_benchmarks"`
	Strictness        string                `json:"strictness"`
	Effort            string                `json:"generation_effort"`
	Attempts          int                   `json:"attempts"`
	Failures          int                   `json:"failures"`
	Unscorable        int                   `json:"unscorable"`
	CatalogDrift      string                `json:"catalog_drift,omitempty"`
	UnratedCatalog    []benchmarkKey        `json:"unrated_catalog_benchmarks,omitempty"`
	Scores            map[string]scoreStats `json:"scores"`
	CapabilitySupport map[string]scoreStats `json:"capability_support"`
}

func TestCollectionGenerationQuality(t *testing.T) {
	reportDir := os.Getenv("FVT_GENERATION_QUALITY_REPORT_DIR")
	if reportDir == "" {
		t.Skip("live collection quality runs are opt-in through the dedicated Jenkins job")
	}
	reportDir, err := filepath.Abs(reportDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reportDir, 0o750); err != nil {
		t.Fatal(err)
	}
	run, err := newQualityRun(reportDir)
	if err != nil {
		t.Fatal(err)
	}
	runQualitySuite(t, run)
}

func runQualitySuite(t *testing.T, run *qualityRun) {
	t.Helper()
	suite := godog.TestSuite{
		Name: "Collection generation quality",
		ScenarioInitializer: func(scenario *godog.ScenarioContext) {
			scenario.Step(`^I capture the catalog for the customer-support prompt$`, run.captureCatalog)
			scenario.Step(`^I generate and score (\d+) independent proposals without persisting a collection$`, run.runAttempts)
		},
		Options: &godog.Options{
			Paths:    []string{"collection_generation_quality.feature"},
			Tags:     "@collection_generation_quality",
			Format:   "junit:" + filepath.Join(run.reportDir, "junit-collection-generation-quality.xml") + ",pretty",
			Strict:   true,
			TestingT: t,
		},
	}
	if status := suite.Run(); status != 0 {
		t.Fatalf("quality FVT exited with status %d", status)
	}
}

func readFixture[T any](name string) (T, error) {
	var fixture T
	files, err := os.OpenRoot("testdata")
	if err != nil {
		return fixture, err
	}
	defer func() { _ = files.Close() }()
	data, err := files.ReadFile(name)
	if err != nil {
		return fixture, err
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		return fixture, fmt.Errorf("decode %s: %w", name, err)
	}
	return fixture, nil
}

func newQualityRun(reportDir string) (*qualityRun, error) {
	required := []string{"SERVER_URL", "X_TENANT", "AUTH_TOKEN", "FVT_GENERATION_MODEL_NAME", "FVT_GENERATION_MODEL_URL"}
	for _, key := range required {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			return nil, fmt.Errorf("%s is required for live generation quality FVT", key)
		}
	}
	baseURL := strings.TrimRight(os.Getenv("SERVER_URL"), "/")
	serverURL, err := url.Parse(baseURL)
	if err != nil || serverURL.Host == "" || serverURL.User != nil || serverURL.RawQuery != "" ||
		serverURL.Fragment != "" || (serverURL.Scheme != "http" && serverURL.Scheme != "https") {
		return nil, fmt.Errorf("SERVER_URL must be an HTTP(S) base URL")
	}
	deadline, err := envDuration("FVT_GENERATION_WAIT_DEADLINE", 10*time.Minute)
	if err != nil {
		return nil, err
	}
	interval, err := envDuration("FVT_GENERATION_WAIT_INTERVAL", 2*time.Second)
	if err != nil {
		return nil, err
	}
	profile, err := readFixture[promptProfile](promptFile)
	if err != nil {
		return nil, err
	}
	ratings, err := readFixture[capabilityRatings](ratingsFile)
	if err != nil {
		return nil, err
	}
	index, err := indexRatings(profile, ratings)
	if err != nil {
		return nil, err
	}
	if err := writeArtifact(reportDir, promptFile, profile); err != nil {
		return nil, err
	}
	if err := writeArtifact(reportDir, ratingsFile, ratings); err != nil {
		return nil, err
	}
	transport, err := testhelpers.NewFVTTransport()
	if err != nil {
		return nil, err
	}
	model := api.ModelRef{Name: os.Getenv("FVT_GENERATION_MODEL_NAME"), URL: os.Getenv("FVT_GENERATION_MODEL_URL")}
	if secret := os.Getenv("FVT_GENERATION_MODEL_SECRET_REF"); secret != "" {
		model.Auth = &api.ModelAuth{SecretRef: secret}
	}
	return &qualityRun{
		client: fvtClient{
			client: &http.Client{
				Transport: transport,
				Timeout:   30 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			},
			baseURL: baseURL,
			tenant:  os.Getenv("X_TENANT"),
			user:    os.Getenv("X_USER"),
			token:   os.Getenv("AUTH_TOKEN"),
		},
		request: api.CollectionGenerationRequest{
			EvaluationGoal:   profile.EvaluationGoal,
			CollectionName:   "EvalHub customer support quality " + uuid.NewString(),
			ProviderFilter:   strings.Join(profile.ProviderIDs, ","),
			MaxBenchmarks:    maxBenchmarks,
			Strictness:       "moderate",
			GenerationEffort: "standard",
			Model:            model,
		},
		profile:      profile,
		ratings:      index,
		reportDir:    reportDir,
		waitDeadline: deadline,
		waitInterval: interval,
	}, nil
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", key)
	}
	return duration, nil
}

func writeArtifact(dir, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	files, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = files.Close() }()
	return files.WriteFile(name, append(data, '\n'), 0o640)
}

func (r *qualityRun) captureCatalog(ctx context.Context) error {
	var err error
	r.catalogEntries, r.catalog, err = r.client.snapshotCatalog(ctx, r.profile.ProviderIDs)
	if err != nil {
		return err
	}
	return writeArtifact(r.reportDir, catalogFile, r.catalogEntries)
}

func (r *qualityRun) runAttempts(ctx context.Context, count int) error {
	report := runReport{
		PromptID: r.profile.ID, Model: r.request.Model.Name, ProviderIDs: r.profile.ProviderIDs,
		MaxBenchmarks: r.request.MaxBenchmarks, Strictness: r.request.Strictness, Effort: r.request.GenerationEffort,
		Scores: make(map[string]scoreStats), CapabilitySupport: make(map[string]scoreStats),
	}
	for _, entry := range r.catalogEntries {
		if _, ok := r.ratings[entry.benchmarkKey]; !ok {
			report.UnratedCatalog = append(report.UnratedCatalog, entry.benchmarkKey)
		}
	}
	var failures []error
	for attempt := 1; attempt <= count; attempt++ {
		result, err := r.attempt(ctx, attempt)
		report.Attempts++
		if err != nil {
			result.Error = err.Error()
			report.Failures++
			failures = append(failures, fmt.Errorf("attempt %d: %w", attempt, err))
		}
		report.addScore(result.Score)
		if err := writeArtifact(r.reportDir, fmt.Sprintf("proposal-%02d.json", attempt), result); err != nil {
			failures = append(failures, err)
		}
	}
	finalCatalog, _, err := r.client.snapshotCatalog(ctx, r.profile.ProviderIDs)
	switch {
	case err != nil:
		report.CatalogDrift = "unable to verify final catalog: " + err.Error()
	case !reflect.DeepEqual(r.catalogEntries, finalCatalog):
		report.CatalogDrift = "catalog changed during the comparison"
		failures = append(failures, writeArtifact(r.reportDir, "evalhub_benchmark_index_after.json", finalCatalog))
	}
	if report.CatalogDrift != "" {
		failures = append(failures, errors.New(report.CatalogDrift))
	}
	failures = append(failures, writeArtifact(r.reportDir, "scores.json", report))
	return errors.Join(failures...)
}

func (r *qualityRun) attempt(ctx context.Context, number int) (report attemptReport, err error) {
	report.Attempt = number
	ctx, cancel := context.WithTimeout(ctx, r.waitDeadline)
	defer cancel()
	collection, id, err := r.client.generate(ctx, r.request, r.waitInterval)
	report.GenerationID = id
	if id != "" {
		defer func() { err = errors.Join(err, r.client.deleteGeneration(id)) }()
	}
	if err != nil {
		return report, err
	}
	report.Collection = collection
	score, err := scoreProposal(report.Collection, r.profile, r.catalog, r.ratings)
	if err != nil {
		return report, err
	}
	report.Score = &score
	if err := r.client.verifyProposal(ctx, r.request, id, collection, r.catalog); err != nil {
		return report, err
	}
	if score.OverallPercentage == nil {
		return report, fmt.Errorf("proposal scores unavailable, missing benchmark capability ratings: %+v", score.MissingBenchmarkRatings)
	}
	return report, nil
}

func (r *runReport) addScore(score *proposalScore) {
	if score == nil || score.OverallPercentage == nil {
		r.Unscorable++
	}
	if score == nil {
		return
	}
	for name, value := range map[string]*float64{
		"validity": &score.Validity, "relevance": score.Relevance, "coverage": score.Coverage,
		"overall_percentage": score.OverallPercentage,
	} {
		if value != nil {
			stats := r.Scores[name]
			stats.add(*value)
			r.Scores[name] = stats
		}
	}
	for capability, value := range score.CapabilitySupport {
		stats := r.CapabilitySupport[capability]
		stats.add(value)
		r.CapabilitySupport[capability] = stats
	}
}
