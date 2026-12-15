package collectiongenerationquality

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
)

const maxBenchmarks = 12

var domainPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)

type capability struct {
	ID     string  `json:"id"`
	Weight float64 `json:"weight"`
}

type promptProfile struct {
	ID             string       `json:"prompt_id"`
	EvaluationGoal string       `json:"evaluation_goal"`
	ProviderIDs    []string     `json:"provider_ids"`
	Capabilities   []capability `json:"capabilities"`
}

type benchmarkKey struct {
	ProviderID  string `json:"provider_id"`
	BenchmarkID string `json:"benchmark_id"`
}

type catalogEntry struct {
	benchmarkKey
	Metrics []string `json:"metrics"`
}

type benchmarkRating struct {
	benchmarkKey
	Ratings map[string]*float64 `json:"ratings"`
}

type capabilityRatings struct {
	PromptID   string            `json:"prompt_id"`
	Benchmarks []benchmarkRating `json:"benchmarks"`
}

type passCriteria struct {
	Threshold json.RawMessage `json:"threshold"`
}

type proposalBenchmark struct {
	ID           string `json:"id"`
	ProviderID   string `json:"provider_id"`
	PrimaryScore *struct {
		Metric string `json:"metric"`
	} `json:"primary_score"`
	PassCriteria *passCriteria `json:"pass_criteria"`
}

type proposal struct {
	Domains      []string            `json:"domains"`
	Tags         []string            `json:"tags"`
	Benchmarks   []proposalBenchmark `json:"benchmarks"`
	Count        json.RawMessage     `json:"benchmark_count"`
	PassCriteria *passCriteria       `json:"pass_criteria"`
}

type proposalScore struct {
	Validity                float64            `json:"validity"`
	ValidityComponents      map[string]float64 `json:"validity_components"`
	ValidityFailures        []string           `json:"validity_failures,omitempty"`
	Relevance               *float64           `json:"relevance"`
	Coverage                *float64           `json:"coverage"`
	OverallPercentage       *float64           `json:"overall_percentage"`
	CapabilitySupport       map[string]float64 `json:"capability_support,omitempty"`
	MissingBenchmarkRatings []benchmarkKey     `json:"missing_benchmark_ratings,omitempty"`
}

func indexRatings(profile promptProfile, ratings capabilityRatings) (map[benchmarkKey]map[string]float64, error) {
	if profile.ID == "" || ratings.PromptID != profile.ID || len(profile.Capabilities) == 0 {
		return nil, fmt.Errorf("ratings must match a prompt profile with at least one capability")
	}
	capabilities := make(map[string]bool, len(profile.Capabilities))
	var totalWeight float64
	for _, cap := range profile.Capabilities {
		if cap.ID == "" || capabilities[cap.ID] || !(cap.Weight > 0) {
			return nil, fmt.Errorf("invalid or duplicate capability %q", cap.ID)
		}
		capabilities[cap.ID] = true
		totalWeight += cap.Weight
	}
	if math.IsInf(totalWeight, 0) {
		return nil, fmt.Errorf("total capability weight must be finite")
	}
	byBenchmark := make(map[benchmarkKey]map[string]float64, len(ratings.Benchmarks))
	for _, entry := range ratings.Benchmarks {
		key := entry.benchmarkKey
		if key.ProviderID == "" || key.BenchmarkID == "" || byBenchmark[key] != nil {
			return nil, fmt.Errorf("invalid or duplicate ratings for %s/%s", key.ProviderID, key.BenchmarkID)
		}
		if len(entry.Ratings) != len(capabilities) {
			return nil, fmt.Errorf("ratings for %s/%s must cover every prompt capability", key.ProviderID, key.BenchmarkID)
		}
		scores := make(map[string]float64, len(entry.Ratings))
		for id, rating := range entry.Ratings {
			if !capabilities[id] || rating == nil || !(0 <= *rating && *rating <= 1) || math.Trunc(*rating*4) != *rating*4 {
				return nil, fmt.Errorf("invalid %q rating for %s/%s", id, key.ProviderID, key.BenchmarkID)
			}
			scores[id] = *rating
		}
		byBenchmark[key] = scores
	}
	return byBenchmark, nil
}

type validityChecks struct {
	passed int
	total  int
}

func (c *validityChecks) check(passed bool, failures *[]string, field string) {
	c.total++
	if passed {
		c.passed++
	} else {
		*failures = append(*failures, field)
	}
}

func (c validityChecks) score() float64 {
	if c.total == 0 {
		return 1
	}
	return float64(c.passed) / float64(c.total)
}

func allNonempty(values []string, valid func(string) bool) bool {
	if len(values) == 0 {
		return false
	}
	for _, value := range values {
		if !valid(value) {
			return false
		}
	}
	return true
}

func checkThreshold(checks *validityChecks, failures *[]string, field string, criteria *passCriteria) {
	if criteria == nil || len(criteria.Threshold) == 0 {
		return
	}
	var value *float64
	valid := json.Unmarshal(criteria.Threshold, &value) == nil && value != nil && 0 <= *value && *value <= 1
	checks.check(valid, failures, field)
}

func scoreValidity(p proposal, catalog map[benchmarkKey][]string) proposalScore {
	var result proposalScore
	failures := &result.ValidityFailures
	var metadata, selection, identities, metrics, thresholds validityChecks
	metadata.check(allNonempty(p.Domains, domainPattern.MatchString), failures, "domains")
	metadata.check(allNonempty(p.Tags, func(tag string) bool { return strings.TrimSpace(tag) != "" }), failures, "tags")
	selection.check(len(p.Benchmarks) > 0 && len(p.Benchmarks) <= maxBenchmarks, failures, "benchmarks length")
	if len(p.Count) != 0 {
		var count *int
		valid := json.Unmarshal(p.Count, &count) == nil && count != nil && *count == len(p.Benchmarks)
		selection.check(valid, failures, "benchmark_count")
	}
	checkThreshold(&thresholds, failures, "pass_criteria.threshold", p.PassCriteria)
	for i, benchmark := range p.Benchmarks {
		advertised, found := catalog[benchmarkKey{ProviderID: benchmark.ProviderID, BenchmarkID: benchmark.ID}]
		path := fmt.Sprintf("benchmarks[%d]", i)
		identities.check(found, failures, path+" provider/benchmark ID")
		if benchmark.PrimaryScore != nil {
			metrics.check(found && slices.Contains(advertised, benchmark.PrimaryScore.Metric), failures, path+".primary_score.metric")
		}
		checkThreshold(&thresholds, failures, path+".pass_criteria.threshold", benchmark.PassCriteria)
	}
	metadataScore, selectionScore, idsScore, metricsScore, thresholdScore := metadata.score(), selection.score(), identities.score(), metrics.score(), thresholds.score()
	result.Validity = (metadataScore + selectionScore + idsScore + metricsScore + thresholdScore) / 5
	result.ValidityComponents = map[string]float64{
		"metadata": metadataScore, "benchmark_selection": selectionScore, "catalog_ids": idsScore,
		"primary_metrics": metricsScore, "thresholds": thresholdScore,
	}
	return result
}

func scoreProposal(raw json.RawMessage, profile promptProfile, catalog map[benchmarkKey][]string, ratings map[benchmarkKey]map[string]float64) (proposalScore, error) {
	var p proposal
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return proposalScore{}, fmt.Errorf("proposal is missing a collection")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return proposalScore{}, fmt.Errorf("decode proposal for scoring: %w", err)
	}
	result := scoreValidity(p, catalog)
	capabilitySupport := make(map[string]float64, len(profile.Capabilities))
	relevanceSum, relevant := 0.0, 0
	for _, benchmark := range p.Benchmarks {
		key := benchmarkKey{ProviderID: benchmark.ProviderID, BenchmarkID: benchmark.ID}
		support, ok := ratings[key]
		if !ok {
			if !slices.Contains(result.MissingBenchmarkRatings, key) {
				result.MissingBenchmarkRatings = append(result.MissingBenchmarkRatings, key)
			}
			continue
		}
		best := 0.0
		for _, cap := range profile.Capabilities {
			rating := support[cap.ID]
			best = max(best, rating)
			capabilitySupport[cap.ID] = max(capabilitySupport[cap.ID], rating)
		}
		relevanceSum += best
		if best > 0 {
			relevant++
		}
	}
	if len(result.MissingBenchmarkRatings) != 0 || len(p.Benchmarks) == 0 {
		return result, nil
	}
	var weightedSupport, totalWeight float64
	for _, cap := range profile.Capabilities {
		weightedSupport += cap.Weight * capabilitySupport[cap.ID]
		totalWeight += cap.Weight
	}
	count := float64(len(p.Benchmarks))
	relevance := relevanceSum / count
	coverage := (weightedSupport / totalWeight) * (float64(relevant) / count)
	overall := (result.Validity + relevance + coverage) / 3 * 100
	result.Relevance, result.Coverage, result.OverallPercentage = &relevance, &coverage, &overall
	result.CapabilitySupport = capabilitySupport
	return result, nil
}
