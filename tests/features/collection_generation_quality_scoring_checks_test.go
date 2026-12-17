package features

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func loadPilotFixtures(t *testing.T) (promptProfile, map[benchmarkKey]map[string]float64) {
	t.Helper()
	profile, err := readFixture[promptProfile](promptFile)
	if err != nil {
		t.Fatal(err)
	}
	ratings, err := readFixture[capabilityRatings](ratingsFile)
	if err != nil {
		t.Fatal(err)
	}
	index, err := indexRatings(profile, ratings)
	if err != nil {
		t.Fatal(err)
	}
	return profile, index
}

func TestPilotRatingsCoverPromptCapabilities(t *testing.T) {
	profile, ratings := loadPilotFixtures(t)
	covered := make(map[string]bool)
	for benchmark, rating := range ratings {
		if !slices.Contains(profile.ProviderIDs, benchmark.ProviderID) {
			t.Errorf("rating for provider outside the pilot: %s", benchmark.ProviderID)
		}
		for id, value := range rating {
			if value > 0 {
				covered[id] = true
			}
		}
	}
	for _, capability := range profile.Capabilities {
		if !covered[capability.ID] {
			t.Errorf("no benchmark has a positive rating for %s", capability.ID)
		}
	}
}

func TestIndexRatingsRejectsNullCapabilityRating(t *testing.T) {
	profile := promptProfile{ID: "prompt", Capabilities: []capability{{ID: "qa", Weight: 1}}}
	var ratings capabilityRatings
	raw := `{"prompt_id":"prompt","benchmarks":[{"provider_id":"provider","benchmark_id":"b1","ratings":{"qa":null}}]}`
	if err := json.Unmarshal([]byte(raw), &ratings); err != nil {
		t.Fatal(err)
	}
	if _, err := indexRatings(profile, ratings); err == nil {
		t.Fatal("accepted a null rating as an explicit zero")
	}
}

func TestScoreWorkedSelections(t *testing.T) {
	profile, ratings := loadPilotFixtures(t)
	raw := json.RawMessage(`{
		"domains":["grounded_document_understanding"],"tags":["customer-support"],"benchmark_count":4,
		"pass_criteria":{"threshold":0.74},
		"benchmarks":[
			{"provider_id":"deepeval","id":"summarization",
			"primary_score":{"metric":"summarization_score"},"pass_criteria":{"threshold":1.0}},
			{"provider_id":"ruler","id":"qa-squad",
			"primary_score":{"metric":"qa_1.overall"},"pass_criteria":{"threshold":0.60}},
			{"provider_id":"ruler","id":"qa-hotpotqa",
			"primary_score":{"metric":"qa_2.overall"},"pass_criteria":{"threshold":0.60}},
			{"provider_id":"lm_evaluation_harness","id":"ifeval",
			"primary_score":{"metric":"inst_level_strict_acc"},"pass_criteria":{"threshold":0.0}}
		]
	}`)
	index := map[benchmarkKey][]string{
		{ProviderID: "deepeval", BenchmarkID: "summarization"}:       {"summarization_score"},
		{ProviderID: "ruler", BenchmarkID: "qa-squad"}:               {"qa_1.overall"},
		{ProviderID: "ruler", BenchmarkID: "qa-hotpotqa"}:            {"qa_2.overall"},
		{ProviderID: "lm_evaluation_harness", BenchmarkID: "ifeval"}: {"inst_level_strict_acc"},
	}
	score, err := scoreProposal(raw, profile, index, ratings)
	if err != nil {
		t.Fatal(err)
	}
	assertScore(t, "validity", &score.Validity, 1)
	assertScore(t, "relevance", score.Relevance, 0.8125)
	assertScore(t, "coverage", score.Coverage, 2.5/3)
	assertScore(t, "overall", score.OverallPercentage, (1+0.8125+2.5/3)/3*100)
}

func TestScoreWeightedCoverageAndUnratedBenchmarks(t *testing.T) {
	profile, ratings := loadPilotFixtures(t)
	profile.Capabilities[0].Weight = 2
	raw := json.RawMessage(`{"benchmarks":[
		{"provider_id":"deepeval","id":"summarization"},
		{"provider_id":"deepeval","id":"summarization"},
		{"provider_id":"lm_evaluation_harness","id":"arc_easy"}
	]}`)
	score, err := scoreProposal(raw, profile, nil, ratings)
	if err != nil {
		t.Fatal(err)
	}
	assertScore(t, "relevance with duplicates", score.Relevance, 2.0/3)
	assertScore(t, "weighted coverage with relevance penalty", score.Coverage, 1.0/3)

	key := benchmarkKey{ProviderID: "lm_evaluation_harness", BenchmarkID: "arc_easy"}
	delete(ratings, key)
	score, err = scoreProposal(raw, profile, nil, ratings)
	if err != nil {
		t.Fatal(err)
	}
	if score.Relevance != nil || score.Coverage != nil || score.OverallPercentage != nil ||
		len(score.MissingBenchmarkRatings) != 1 || score.MissingBenchmarkRatings[0] != key {
		t.Fatalf("expected unavailable scores and missing rating for %v, got %+v", key, score)
	}
}

func TestScoreValidityDeductsForOmittedAndInvalidFields(t *testing.T) {
	profile, ratings := loadPilotFixtures(t)
	key := benchmarkKey{ProviderID: "lm_evaluation_harness", BenchmarkID: "ifeval"}
	index := map[benchmarkKey][]string{key: {"inst_level_strict_acc"}}
	raw := json.RawMessage(`{
		"domains":["not snake case"],"tags":["customer-support"],"benchmark_count":2,
		"pass_criteria":{"threshold":0},
		"benchmarks":[
			{"provider_id":"lm_evaluation_harness","id":"ifeval",
			"primary_score":{"metric":"inst_level_strict_acc"},"pass_criteria":{"threshold":"1"}},
			{"provider_id":"wrong_provider","id":"ifeval","pass_criteria":{"threshold":null}},
			{"provider_id":"lm_evaluation_harness","id":"ifeval",
			"primary_score":{"metric":"unknown"},"pass_criteria":{"threshold":1.01}},
			{"provider_id":"lm_evaluation_harness","id":"ifeval"}
		]
	}`)
	score, err := scoreProposal(raw, profile, index, ratings)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		"metadata": 0.5, "benchmark_selection": 0.5, "catalog_ids": 0.75, "primary_metrics": 0.25, "thresholds": 0.2,
	}
	for name, value := range want {
		observed := score.ValidityComponents[name]
		assertScore(t, name, &observed, value)
	}
	assertScore(t, "validity", &score.Validity, 0.44)
}

func TestScoreValidityEmptyBenchmarkList(t *testing.T) {
	score := scoreValidity(proposal{Domains: []string{"writing"}, Tags: []string{"writing"}}, nil)
	for _, component := range []string{"benchmark_selection", "catalog_ids", "primary_metrics"} {
		if value := score.ValidityComponents[component]; value != 0 {
			t.Errorf("%s earned %.2f with zero benchmarks", component, value)
		}
	}
}

func assertScore(t *testing.T, name string, actual *float64, want float64) {
	t.Helper()
	if actual == nil {
		t.Errorf("%s unavailable, want %g", name, want)
	} else if math.Abs(*actual-want) > 1e-12 {
		t.Errorf("%s = %g, want %g", name, *actual, want)
	}
}
