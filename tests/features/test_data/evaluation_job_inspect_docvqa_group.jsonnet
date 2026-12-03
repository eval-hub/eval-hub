local test = import 'jsonnet/test.libsonnet';
local model = test.model() + {
  name: test.env('INSPECT_VISION_MODEL_NAME', test.env('MODEL_NAME', 'test')),
  url: test.env('INSPECT_VISION_MODEL_URL', test.env('MODEL_URL', 'http://test.com')),
};

{
  model: model,
  name: 'test-evaluation-job-for-inspect-docvqa-group',
  tags: ['benchmark-providers', 'inspect', 'multimodal', 'docvqa'],
  benchmarks: [
    test.benchmark('inspect/docvqa', 'inspect', { num_examples: 1, max_tasks: 1 }),
  ],
}
