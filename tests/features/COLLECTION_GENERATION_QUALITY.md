# Collection generation quality FVT

The dedicated Shepard `Jenkinsfile.evalhub-collection-generation-quality` job selects
the `@collection_quality` scenario in
[`collection_generation.feature`](collection_generation.feature). It uses the existing generation FVT
inputs `SERVER_URL`, `X_TENANT`, `AUTH_TOKEN`, `FVT_GENERATION_MODEL_NAME`, and
`FVT_GENERATION_MODEL_URL`. Supply `FVT_GENERATION_MODEL_SECRET_REF` when the model
requires it. Use a verified HTTPS route for the Jenkins `SERVER_URL` and supply
`FVT_CA_CERT_PATH` when the route uses a private CA.

Each quality FVT run submits the customer-support goal once through the REST
generation API, using a fixed collection name and generation options. It
filters by DeepEval, LM Evaluation Harness, and RULER, and lets the generator
choose from those providers. It checks the proposal contract and verifies that
the generation ID is inaccessible as an evaluation job and that the count of
collections with the proposal name stays the same. It cleans up the generation
record through the generation API. Run the job in a test tenant where other
clients do not create collections with the fixed proposal name during the run.
The functional and quality scenarios share
the REST client, tracking and cleanup steps, and the feature background. The
background defaults `X_USER` to `test-user`, the generation wait deadline to
`10m`, and the poll interval to `2s`.

Before generation, the test saves a normalized snapshot of the three
providers' advertised benchmark IDs and metrics. A second read detects
changes to those IDs and metrics during generation. The scorer uses the first
snapshot and the versioned benchmark capability ratings.
Catalog drift or a failed final catalog read fails the scenario and sets
`catalog_drift` in `scores.json`. When the catalog changes, the job also writes
`evalhub_benchmark_index_after.json`.

## Benchmark capability ratings

`testdata/collection_generation_quality/customer_support_benchmark_capability_ratings.json` contains **draft**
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
`proposal.json`, `scores.json`, and JUnit XML. The score summary contains one
set of scores per build. Compare the archived proposals
and scores across builds. To isolate differences in generation, use the same
prompt, catalog snapshot, ratings, and model configuration. A failed REST or
scoring contract fails the job. Numeric quality scores are reported without
a pass floor.

Validity averages five component fractions. The quality scenario requires the
proposal to supply lowercase snake_case domains, as specified by the Validity
rubric. The deprecated `category` field cannot satisfy that check. Each
benchmark count supplied in a proposal must match its benchmark list. The
current REST collection format omits that optional count. Each benchmark's
primary metric
must be supplied and advertised to earn credit. Each benchmark threshold and
the collection threshold must be supplied and numeric within `[0, 1]`,
inclusive. An explicit zero passes. Each omitted value scores zero for its
check. The REST schema permits these omissions, so they lower the reported
Validity score. Relevance averages the best
capability rating for every selected entry. Coverage weights each capability's
highest rating and multiplies by the fraction of selected entries with positive
support. Overall is the mean of Validity, Relevance, and Coverage in percent.

The default FVT tags exclude the quality scenario. The dedicated job selects
it and supplies `FVT_REPORT_DIR` for the scoring artifacts. The scenario fails
if the directory setting is empty.
Run the offline scoring and REST fixture checks with Go's test filter.

```bash
go test ./tests/features -run '^Test(QualityWorkflowAgainstRESTFixture|PilotRatingsCoverPromptCapabilities|IndexRatingsRejectsNullCapabilityRating|Score)'
```
