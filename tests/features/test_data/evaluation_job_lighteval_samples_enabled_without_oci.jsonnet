local test = import 'test.libsonnet';

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-lighteval-samples-enabled-without-oci',
    tags: ['benchmark-providers', 'lighteval', 'samples-enabled-without-oci'],
    benchmarks: [
      test.benchmark('hellaswag', 'lighteval', {
        num_examples: 1,
        save_sample_results: true,
      }),
    ],
  },
  test.experiment('my-test-experiment-lighteval-samples-enabled-without-oci'),
)
