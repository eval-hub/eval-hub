local test = import 'jsonnet/test.libsonnet';
local params = { num_examples: 1, max_tasks: 1 };

{
  model: test.model(),
  name: 'test-evaluation-job-for-inspect-group4',
  tags: ['benchmark-providers', 'inspect', 'coding', 'math', 'knowledge', 'group4'],
  benchmarks: [
    test.benchmark('inspect/humaneval', 'inspect', params),
    // Temporarily disabled: the adapter image lacks the optional SWE-bench dependency.
    // test.benchmark('inspect/swe-bench', 'inspect', params),
    test.benchmark('inspect/mbpp', 'inspect', params),
    test.benchmark('inspect/gsm8k', 'inspect', params),
    test.benchmark('inspect/math', 'inspect', params),
    test.benchmark('inspect/aime2024', 'inspect', params),
    test.benchmark('inspect/aime2025', 'inspect', params),
    // Temporarily disabled: the adapter currently resolves this to an unregistered task path.
    // test.benchmark('inspect/mmlu', 'inspect', params),
    test.benchmark('inspect/mmlu-pro', 'inspect', params),
    // Temporarily disabled: the adapter currently resolves this to an unregistered task path.
    // test.benchmark('inspect/gpqa', 'inspect', params),
    test.benchmark('inspect/bbh', 'inspect', params),
    test.benchmark('inspect/arc', 'inspect', params + {
      task: 'inspect_evals/arc_easy',
    }),
  ],
}
