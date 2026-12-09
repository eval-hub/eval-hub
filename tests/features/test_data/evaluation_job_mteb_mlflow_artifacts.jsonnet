local test = import 'test.libsonnet';
local modelName = test.env('MTEB_MODEL_NAME', 'sentence-transformers/all-MiniLM-L6-v2');

test.mergeOptional(
  {
    model: test.model() + { name: modelName },
    name: 'test-evaluation-job-for-mteb-mlflow-artifacts',
    tags: ['benchmark-providers', 'mteb', 'mlflow-artifacts'],
    benchmarks: [
      {
        id: 'mteb_sts',
        provider_id: 'mteb',
        parameters: {
          tasks: ['STS14'],
          languages: ['eng'],
          num_examples: 2,
          batch_size: 1,
          verbosity: 0,
          co2_tracker: false,
        },
      },
    ],
  },
  test.experiment('my-test-experiment-mteb-artifacts'),
)
