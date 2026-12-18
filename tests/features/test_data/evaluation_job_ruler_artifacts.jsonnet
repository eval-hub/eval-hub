local test = import 'test.libsonnet';

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-ruler-artifacts',
    tags: ['benchmark-providers', 'ruler', 'mlflow-artifacts'],
    benchmarks: [
      test.benchmark('qa-squad', 'ruler', {
        context_lengths: [4096],
        num_samples: 1,
      }),
    ],
  },
  test.experiment('my-test-experiment-ruler-artifacts'),
)
