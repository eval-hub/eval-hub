local test = import 'test.libsonnet';

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-lighteval-samples-invalid-type',
    tags: ['benchmark-providers', 'lighteval', 'samples-invalid-type'],
    benchmarks: [
      test.benchmark('hellaswag', 'lighteval', {
        num_examples: 1,
        save_sample_results: 'true',
      }),
    ],
  },
  test.experiment('my-test-experiment-lighteval-samples-invalid-type'),
)
