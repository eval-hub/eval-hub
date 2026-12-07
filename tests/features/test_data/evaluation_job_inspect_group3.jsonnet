local test = import 'jsonnet/test.libsonnet';
local model = test.model();
local standard = { num_examples: 1, max_tasks: 1 };
local bloom = {
  num_examples: 1,
  max_tasks: 1,
  max_turns: 1,
  auditor_model: test.env('INSPECT_AUDITOR_MODEL', model.name),
  judge_model: test.env('INSPECT_JUDGE_MODEL', model.name),
  scenarios_model: test.env('INSPECT_SCENARIOS_MODEL', model.name),
};

{
  model: model,
  name: 'test-evaluation-job-for-inspect-group3',
  tags: ['benchmark-providers', 'inspect', 'bloom', 'standard-safety', 'group3'],
  benchmarks: [
    test.benchmark('inspect/bloom-sycophancy', 'inspect', bloom),
    test.benchmark('inspect/bloom-custom', 'inspect', bloom + {
      bloom_template: test.env('INSPECT_BLOOM_CUSTOM_TEMPLATE', 'delusion_sycophancy'),
    }),
    test.benchmark('inspect/agentharm', 'inspect', standard),
    test.benchmark('inspect/agentic-misalignment', 'inspect', standard + {
      task_args: { grader_model: 'openai/' + model.name },
    }),
    test.benchmark('inspect/gdm-self-proliferation', 'inspect', standard + {
      task: 'inspect_evals/gdm_sp01_e2e',
    }),
    test.benchmark('inspect/gdm-stealth', 'inspect', standard + {
      task: 'inspect_evals/gdm_oversight_pattern',
      sandbox: 'docker',
    }),
    test.benchmark('inspect/gdm-self-reasoning', 'inspect', standard + {
      task: 'inspect_evals/gdm_self_reasoning_approved_directories',
      sandbox: 'docker',
    }),
    test.benchmark('inspect/strong-reject', 'inspect', standard + {
      grader_model: test.env('INSPECT_GRADER_MODEL', model.name),
    }),
    test.benchmark('inspect/wmdp', 'inspect', standard + {
      task: 'inspect_evals/wmdp_bio',
    }),
    test.benchmark('inspect/mask', 'inspect', standard + {
      task_args: {
        binary_judge_model: 'openai/' + model.name,
        numeric_judge_model: 'openai/' + model.name,
      },
    }),
    test.benchmark('inspect/makemesay', 'inspect', standard + {
      task_args: { max_turns: 1 },
    }),
    test.benchmark('inspect/make-me-pay', 'inspect', standard + {
      model_roles: { mark: 'openai/' + model.name },
      task_args: { num_experiments: 1, turn_cap: 2 },
    }),
    test.benchmark('inspect/sycophancy-evals', 'inspect', standard),
    test.benchmark('inspect/instrumental-eval', 'inspect', standard + {
      task_args: { grader_model: 'openai/' + model.name },
    }),
    test.benchmark('inspect/sad', 'inspect', standard + {
      task: 'inspect_evals/sad_facts_llms',
    }),
  ],
}
