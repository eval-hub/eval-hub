local test = import 'jsonnet/test.libsonnet';

{
  model: test.model(),
  name: 'test-evaluation-job-for-ruler-group2',
  tags: ['benchmark-providers', 'ruler', 'group2'],
  benchmarks: [
    test.benchmark('niah-needle-bg', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('niah-multikey-uuid', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('niah-multivalue', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('niah-multiquery', 'ruler', { context_lengths: [4096], num_samples: 1 }),
  ],
}
