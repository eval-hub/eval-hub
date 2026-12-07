local test = import 'jsonnet/test.libsonnet';

{
  model: test.model(),
  name: 'test-evaluation-job-for-ruler-group1',
  tags: ['benchmark-providers', 'ruler', 'group1'],
  benchmarks: [
    test.benchmark('niah-single-noise', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('niah-single-essay', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('niah-single-uuid', 'ruler', { context_lengths: [4096], num_samples: 1 }),
    test.benchmark('niah-multikey', 'ruler', { context_lengths: [4096], num_samples: 1 }),
  ],
}
