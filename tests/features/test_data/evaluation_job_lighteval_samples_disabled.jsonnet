local test = import 'test.libsonnet';

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-lighteval-samples-disabled',
    tags: ['benchmark-providers', 'lighteval', 'samples-disabled'],
    benchmarks: [
      test.benchmark('hellaswag', 'lighteval', {
        num_examples: 1,
        save_sample_results: false,
      }),
    ],
  },
  test.experiment('my-test-experiment-lighteval-samples-disabled'),
)
