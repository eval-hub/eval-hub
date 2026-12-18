local test = import 'jsonnet/test.libsonnet';

{
  model: test.model(),
  name: 'test-evaluation-job-for-ruler-group3',
  tags: ['benchmark-providers', 'ruler', 'group3'],
  benchmarks: [
    test.benchmark('variable-tracking', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('common-words-extraction', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('frequency-words-extraction', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('qa-squad', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('qa-hotpotqa', 'ruler', { context_lengths: [4096], num_samples: 1 }),
  ],
}
