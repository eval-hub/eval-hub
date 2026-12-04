local test = import 'test.libsonnet';
local collectionId = test.value('collection_id');

test.mergeOptional(
  test.mergeOptional(
    {
      model: test.model(),
      name: 'test-evaluation-job-for-guidellm-benchmark',
    } + if collectionId == '' then {
      benchmarks: [
        // quick_perf_test runs GuideLLM's sweep profile, which builds a fresh
        // worker group for every stage and applies max_requests/max_seconds per
        // stage. Keep the sweep at its two-stage minimum and give each stage
        // enough requests to produce metrics.
        test.benchmark('quick_perf_test', 'guidellm', {
          profile: 'sweep',
          num_examples: 10,
          max_requests: 10,
          max_seconds: 60,
          // For the sweep profile --rate is the sweep size and must be >= 2.
          rate: 2,
          data: 'prompt_tokens=16,output_tokens=8',
          warmup: 0,
          cooldown: 0,
          // See evaluation_job_guidellm.jsonnet: the scenario asserts endpoint
          // reachability itself, so GuideLLM's per-worker health probe is
          // redundant and only adds startup failure modes.
          backend_kwargs: { validate_backend: false },
        }),
      ],
      tags: ['benchmark-providers', 'guidellm'],
    } else {},
    if collectionId != '' then test.collection() else null,
  ),
  test.experiment('my-test-experiment-guidellm'),
)
