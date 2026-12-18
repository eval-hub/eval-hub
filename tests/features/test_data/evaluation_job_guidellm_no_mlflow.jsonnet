local test = import 'test.libsonnet';

{
  model: test.model(),
  name: 'test-evaluation-job-for-guidellm-without-mlflow',
  tags: ['benchmark-providers', 'guidellm', 'no-mlflow'],
  benchmarks: [
    test.benchmark('throughput', 'guidellm', {
      profile: 'throughput',
      num_examples: 10,
      max_requests: 10,
      max_seconds: 30,
      rate: 1,
    }),
  ],
}
