package features

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/eval-hub/eval-hub/internal/eval_hub/validation"
	"github.com/eval-hub/eval-hub/pkg/api"
)

const (
	promptFile  = "customer_support_prompt.json"
	ratingsFile = "customer_support_benchmark_capability_ratings.json"
	catalogFile = "evalhub_benchmark_index.json"
)

type qualityRun struct {
	generation     *collectionGenerationScenario
	request        api.CollectionGenerationRequest
	profile        promptProfile
	ratings        map[benchmarkKey]map[string]float64
	catalog        map[benchmarkKey][]string
	catalogEntries []catalogEntry
	reportDir      string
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

func (sc *collectionGenerationScenario) scoreCustomerSupportProposal(ctx context.Context) error {
	reportDir := os.Getenv("FVT_REPORT_DIR")
	if strings.TrimSpace(reportDir) == "" {
		return errors.New("FVT_REPORT_DIR is required for the collection quality scenario")
	}
	for _, key := range []string{"SERVER_URL", "X_TENANT", "AUTH_TOKEN", "FVT_GENERATION_MODEL_NAME", "FVT_GENERATION_MODEL_URL"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			return fmt.Errorf("%s is required for live generation quality FVT", key)
		}
	}
	run, err := sc.newQualityRun(reportDir)
	if err != nil {
		return err
	}
	if err := run.captureCatalog(ctx); err != nil {
		return err
	}
	return run.runProposal(ctx)
}

//go:embed testdata/collection_generation_quality/*.json
var collectionQualityFixtures embed.FS

func readFixture[T any](name string) (T, error) {
	var fixture T
	data, err := collectionQualityFixtures.ReadFile("testdata/collection_generation_quality/" + name)
	if err != nil {
		return fixture, err
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		return fixture, fmt.Errorf("decode %s: %w", name, err)
	}
	return fixture, nil
}

func (sc *collectionGenerationScenario) newQualityRun(reportDir string) (*qualityRun, error) {
	if err := os.MkdirAll(reportDir, 0o750); err != nil {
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
	return &qualityRun{
		generation: sc,
		request: api.CollectionGenerationRequest{
			EvaluationGoal:   profile.EvaluationGoal,
			CollectionName:   "EvalHub customer support quality",
			ProviderFilter:   strings.Join(profile.ProviderIDs, ","),
			MaxBenchmarks:    maxBenchmarks,
			Strictness:       "moderate",
			GenerationEffort: "standard",
			Model:            configuredGenerationModel(),
		},
		profile:   profile,
		ratings:   index,
		reportDir: reportDir,
	}, nil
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
	r.catalogEntries, r.catalog, err = r.snapshotCatalog(ctx)
	if err != nil {
		return err
	}
	return writeArtifact(r.reportDir, catalogFile, r.catalogEntries)
}

func (r *qualityRun) runProposal(ctx context.Context) error {
	report := runReport{
		PromptID: r.profile.ID, Model: r.request.Model.Name, ProviderIDs: r.profile.ProviderIDs,
		MaxBenchmarks: r.request.MaxBenchmarks, Strictness: r.request.Strictness, Effort: r.request.GenerationEffort,
		Attempts: 1, Scores: make(map[string]scoreStats), CapabilitySupport: make(map[string]scoreStats),
	}
	for _, entry := range r.catalogEntries {
		if _, ok := r.ratings[entry.benchmarkKey]; !ok {
			report.UnratedCatalog = append(report.UnratedCatalog, entry.benchmarkKey)
		}
	}
	var failures []error
	result, err := r.attempt(ctx)
	if err != nil {
		result.Error = err.Error()
		report.Failures = 1
		failures = append(failures, err)
	}
	report.addScore(result.Score)
	if err := writeArtifact(r.reportDir, "proposal-01.json", result); err != nil {
		failures = append(failures, err)
	}
	finalCatalog, _, err := r.snapshotCatalog(ctx)
	switch {
	case err != nil:
		report.CatalogDrift = "unable to verify final catalog: " + err.Error()
	case !reflect.DeepEqual(r.catalogEntries, finalCatalog):
		report.CatalogDrift = "catalog changed during generation"
		failures = append(failures, writeArtifact(r.reportDir, "evalhub_benchmark_index_after.json", finalCatalog))
	}
	if report.CatalogDrift != "" {
		failures = append(failures, errors.New(report.CatalogDrift))
	}
	failures = append(failures, writeArtifact(r.reportDir, "scores.json", report))
	return errors.Join(failures...)
}

func (r *qualityRun) attempt(ctx context.Context) (report attemptReport, err error) {
	report.Attempt = 1
	sc := r.generation
	ctx, cancel := context.WithTimeout(ctx, sc.waitDeadline)
	defer cancel()
	if err := sc.recordCollectionBaseline(ctx); err != nil {
		return report, err
	}
	payload, err := json.Marshal(r.request)
	if err != nil {
		return report, err
	}
	err = sc.submitGeneration(ctx, payload)
	// Keep the ID captured from the POST even when admission validation fails.
	report.GenerationID = sc.lastId
	if id := report.GenerationID; id != "" {
		defer func() {
			err = errors.Join(err, sc.deleteGeneration(ctx, id))
		}()
	}
	if err != nil {
		return report, err
	}
	if err := sc.trackAdmission(); err != nil {
		return report, err
	}
	if err := sc.pollGeneration(ctx, api.OverallStateCompleted.String(), nil); err != nil {
		return report, err
	}
	report.Collection = sc.collectionJSON
	score, err := scoreProposal(report.Collection, r.profile, r.catalog, r.ratings)
	if err != nil {
		return report, err
	}
	report.Score = &score
	if err := r.verifyProposal(ctx, report.Collection); err != nil {
		return report, err
	}
	if score.OverallPercentage == nil {
		return report, fmt.Errorf("proposal scores unavailable, missing benchmark capability ratings: %+v", score.MissingBenchmarkRatings)
	}
	return report, nil
}

func (r *qualityRun) snapshotCatalog(ctx context.Context) ([]catalogEntry, map[benchmarkKey][]string, error) {
	entries := make([]catalogEntry, 0)
	index := make(map[benchmarkKey][]string)
	for _, providerID := range r.profile.ProviderIDs {
		provider, err := r.generation.readGenerationProvider(ctx, providerID)
		if err != nil {
			return nil, nil, err
		}
		if provider.Resource.ID != providerID || len(provider.Benchmarks) == 0 {
			return nil, nil, fmt.Errorf("provider %q returned the wrong ID or no benchmarks", providerID)
		}
		for _, benchmark := range provider.Benchmarks {
			key := benchmarkKey{ProviderID: providerID, BenchmarkID: benchmark.ID}
			if _, duplicate := index[key]; duplicate || benchmark.ID == "" {
				return nil, nil, fmt.Errorf("duplicate or empty benchmark ID in provider %q: %q", providerID, benchmark.ID)
			}
			metrics := slices.Clone(benchmark.Metrics)
			if benchmark.PrimaryScore != nil && benchmark.PrimaryScore.Metric != "" {
				metrics = append(metrics, benchmark.PrimaryScore.Metric)
			}
			slices.Sort(metrics)
			metrics = slices.Compact(metrics)
			entries = append(entries, catalogEntry{benchmarkKey: key, Metrics: metrics})
			index[key] = metrics
		}
	}
	slices.SortFunc(entries, func(a, b catalogEntry) int {
		if order := strings.Compare(a.ProviderID, b.ProviderID); order != 0 {
			return order
		}
		return strings.Compare(a.BenchmarkID, b.BenchmarkID)
	})
	return entries, index, nil
}

func (r *qualityRun) verifyProposal(ctx context.Context, raw json.RawMessage) error {
	validator, err := validation.NewValidator()
	if err != nil {
		return err
	}
	var collection api.CollectionConfig
	if err := json.Unmarshal(raw, &collection); err != nil {
		return fmt.Errorf("decode proposed collection: %w", err)
	}
	if err := validator.Struct(collection); err != nil {
		return fmt.Errorf("generation proposal failed the collection schema: %w", err)
	}
	if collection.Name != r.request.CollectionName || len(collection.Benchmarks) > r.request.MaxBenchmarks {
		return errors.New("generation proposal failed the expected name or selection size contract")
	}
	if !allNonempty(collection.Domains, domainPattern.MatchString) {
		return errors.New("generation proposal must include lowercase snake_case domains")
	}
	for _, benchmark := range collection.Benchmarks {
		key := benchmarkKey{ProviderID: benchmark.ProviderID, BenchmarkID: benchmark.ID}
		metrics, found := r.catalog[key]
		if !found {
			return fmt.Errorf("proposal selected unknown benchmark %s/%s", key.ProviderID, key.BenchmarkID)
		}
		if benchmark.PrimaryScore != nil && !slices.Contains(metrics, benchmark.PrimaryScore.Metric) {
			return fmt.Errorf("proposal selected unadvertised metric %q for %s/%s", benchmark.PrimaryScore.Metric, key.ProviderID, key.BenchmarkID)
		}
	}
	return r.generation.checkGenerationDryRun(ctx, collection.Name)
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
