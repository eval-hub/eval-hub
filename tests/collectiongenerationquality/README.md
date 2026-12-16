# Collection generation quality FVT

The dedicated Shepard `Jenkinsfile.evalhub-collection-generation-quality` job selects
the `@collection_generation_quality` suite. It uses the existing generation FVT
inputs `SERVER_URL`, `X_TENANT`, `AUTH_TOKEN`, `FVT_GENERATION_MODEL_NAME`, and
`FVT_GENERATION_MODEL_URL`. Supply `FVT_GENERATION_MODEL_SECRET_REF` when the model
requires it, and `FVT_CA_CERT_PATH` when the route uses a private CA.

The pilot submits the customer-support goal through the REST generation API
three times with the same catalog, model, and generation options. It filters by
DeepEval, LM Evaluation Harness, and RULER, and lets the generator choose from
those providers. It checks the proposal contract and verifies that the
generation ID is inaccessible as an evaluation job and the proposed collection
is absent from the tenant. Generation records are cleaned up through the
generation API.

Before the first attempt, the test saves a normalized snapshot of the three
providers' advertised benchmark IDs and metrics. A second read detects changes to those IDs and metrics
during the comparison. The frozen catalog is used to score each
proposal immediately after completion. The scorer uses the benchmark capability
ratings JSON file alongside the prompt profile.

## Benchmark capability ratings

`testdata/customer_support_benchmark_capability_ratings.json` contains **draft**
ratings based on catalog task descriptions, plus the ratings supplied in
Kahila's write-up. Each entry identifies its provider and benchmark separately.
The draft includes the catalog IDs on the upstream and RHOAI 3.7 EA1 refs used
to prepare it, including both versions of the DeepEval IDs.

DeepEval Summarization measures source alignment and coverage of key details.
RULER's two QA tasks get 0.75 for answering from supplied passages. Synthetic
RULER retrieval tasks get 0.25 for finding information in context. IFEval gets
0.75 for formatting because it also assesses other instruction types.
JSONSchemaBench gets 0.50 for checking one class of formatting. Benchmarks
whose descriptions show no direct relation receive explicit zeros. Review and
refine these ratings against pinned benchmark items and grading rules before
using the scores to set regression gates.

An unrated catalog entry appears in the run report. If it is selected, the
test records unavailable Relevance, Coverage, and Overall, and fails that
attempt. Removing a benchmark leaves its existing rating unused.

## Results

Jenkins archives the prompt profile, capability ratings, catalog snapshot,
per-attempt proposal and scores, summary, and JUnit XML. The summary reports
score and per-capability support means, minima, and maxima, along with the
number of failed or unscorable attempts.
A failed REST or scoring contract fails the job. Numeric quality scores are
reported for comparison and have no pass floor.

Validity averages five component fractions. Each benchmark's primary metric
must be supplied and advertised to earn credit. Each benchmark threshold and
the collection threshold must be supplied and numeric within `[0, 1]`,
inclusive. An explicit zero passes. Each omitted value scores zero for its
check. The REST schema permits these omissions, so they lower the reported
Validity score. Relevance averages the best
capability rating for every selected entry. Coverage weights each capability's
highest rating and multiplies by the fraction of selected entries with positive
support. Overall is the mean of Validity, Relevance, and Coverage in percent.

Run the offline scoring and fixture checks without contacting an EvalHub service.

```bash
go test ./tests/collectiongenerationquality
```
