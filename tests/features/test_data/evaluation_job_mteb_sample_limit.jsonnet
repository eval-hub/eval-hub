local test = import 'test.libsonnet';
local modelName = test.env('MTEB_MODEL_NAME', 'sentence-transformers/all-MiniLM-L6-v2');

{
  model: test.model() + { name: modelName },
  name: 'test-evaluation-job-for-mteb-sample-limit',
  tags: ['benchmark-providers', 'mteb', 'sample-limit'],
  benchmarks: [
    {
      id: 'mteb_sts',
      provider_id: 'mteb',
      parameters: {
        tasks: ['STS12'],
        languages: ['eng'],
        num_examples: 2,
        batch_size: 1,
        verbosity: 0,
        co2_tracker: false,
      },
    },
  ],
}
