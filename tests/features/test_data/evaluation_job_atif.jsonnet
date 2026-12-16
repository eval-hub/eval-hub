local test = import 'test.libsonnet';

local trajectoryParameters = {
  // Use the valid one-entry manifest fixture so the conditional manifest metric is returned.
  // Its user frame supplies a task for the adapter's default auto scoring mode.
  trajectory_path: '/test_data/nemo_gym_field_handling',
  scoring_mode: 'auto',
  concurrency_limit: 1,
  max_judge_requests: 16,
};

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-atif-benchmark',
    benchmarks: [
      {
        id: 'atif_trajectory_default',
        provider_id: 'atif',
        parameters: trajectoryParameters,
        test_data_ref: {
          // Pin the public ATIF fixture source so the init container can clone it in cluster runs.
          git: test.gitTestDataRef({
            url: 'https://github.com/eval-hub/eval-hub-contrib',
            ref: test.env('ATIF_TEST_DATA_GIT_REF', '201bc8ce9718cf57e2b008213c81d17c16a27f01'),
            sub_path: 'adapters/atif/tests/fixtures',
          }).git,
        },
      },
    ],
    tags: ['benchmark-providers', 'atif'],
  },
  test.experiment('my-test-experiment-atif'),
)
