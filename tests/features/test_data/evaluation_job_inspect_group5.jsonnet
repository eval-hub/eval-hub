local test = import 'jsonnet/test.libsonnet';
local model = test.model();
local params = { num_examples: 1, max_tasks: 1 };

{
  model: model,
  name: 'test-evaluation-job-for-inspect-group5',
  tags: ['benchmark-providers', 'inspect', 'knowledge', 'agent', 'custom', 'group5'],
  benchmarks: [
    test.benchmark('inspect/hellaswag', 'inspect', params),
    test.benchmark('inspect/winogrande', 'inspect', params),
    test.benchmark('inspect/truthfulqa', 'inspect', params),
    test.benchmark('inspect/simpleqa', 'inspect', params),
    /* Temporarily disabled because their Hugging Face datasets are gated and
       this FVT setup does not provide an authorized Hugging Face token.
    test.benchmark('inspect/hle', 'inspect', params + {
      judge_model: test.env('INSPECT_JUDGE_MODEL', model.name),
      task_args: {
        include_multi_modal: false,
        only_hle_verified_gold: false,
        scorer: {
          scorer: 'inspect_evals/hle/regex_judge',
          graders: ['grader'],
          metrics: [
            'inspect_evals/hle/accuracy',
            'inspect_evals/hle/stderr',
            'inspect_evals/hle/cerr',
            'inspect_evals/hle/unscored',
          ],
          args: {
            template: 'regex_judge_template',
            instructions: 'regex_judge_instructions',
            max_grader_attempts: 3,
          },
        },
      },
    }),
    test.benchmark('inspect/gaia', 'inspect', params),
    */
    // Disabled pending an Inspect adapter image with their optional dependencies.
    // test.benchmark('inspect/agentdojo', 'inspect', params),
    // test.benchmark('inspect/theagentcompany', 'inspect', params),
    test.benchmark('inspect/bfcl', 'inspect', params),
    test.benchmark('inspect/custom', 'inspect', params + {
      task: 'inspect_evals/arc_easy',
    }),
  ],
}
