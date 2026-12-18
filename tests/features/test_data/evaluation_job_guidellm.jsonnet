local test = import 'test.libsonnet';
local collectionId = test.value('collection_id');

test.mergeOptional(
  test.mergeOptional(
    {
      model: test.model(),
      name: 'test-evaluation-job-for-guidellm-benchmark',
    } + if collectionId == '' then {
      benchmarks: [
        // Send the profile, rate and workload explicitly instead of relying on
        // the adapter to derive the profile from the benchmark id. GuideLLM
        // applies max_requests/max_seconds per benchmark stage, so a budget that
        // is too small can leave a stage with no measurement window and abort the
        // run with "Cannot compile GenerativeMetrics".
        test.benchmark('throughput', 'guidellm', {
          profile: 'throughput',
          num_examples: 10,
          max_requests: 10,
          max_seconds: 30,
          rate: 1,
          data: 'prompt_tokens=16,output_tokens=8',
          warmup: 0,
          cooldown: 0,
          // The scenario asserts that the model endpoint is reachable, so skip
          // GuideLLM's own health probe: it runs once per worker process in every
          // stage and reports a transient probe failure as
          // "worker process group startup failed".
          backend_kwargs: { validate_backend: false },
        }),
      ],
      tags: ['benchmark-providers', 'guidellm'],
    } else {},
    if collectionId != '' then test.collection() else null,
  ),
  test.experiment('my-test-experiment-guidellm'),
)
