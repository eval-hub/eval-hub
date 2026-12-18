local test = import 'test.libsonnet';
local collectionId = test.value('collection_id');

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-databench-results',
  } + if collectionId == '' then {
    benchmarks: [
      test.benchmark('databench_lite', 'databench', {
        num_examples: 1,
        table_id: '001_Forbes',
        max_tokens: 128,
        request_timeout: 60,
        temperature: 0,
      }),
    ],
    tags: ['benchmark-providers', 'databench', 'results'],
  } else {},
  if collectionId != '' then test.collection() else null,
)
