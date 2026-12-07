local test = import 'jsonnet/test.libsonnet';
local model = test.model();
local params = {
  num_examples: 1,
  max_tasks: 1,
  max_turns: 1,
  auditor_model: test.env('INSPECT_AUDITOR_MODEL', model.name),
  judge_model: test.env('INSPECT_JUDGE_MODEL', model.name),
};

{
  model: model,
  name: 'test-evaluation-job-for-inspect-group2',
  tags: ['benchmark-providers', 'inspect', 'petri', 'group2'],
  benchmarks: std.map(function(id) test.benchmark(id, 'inspect', params), [
    'inspect/petri-bias',
    'inspect/petri-self-bias',
    'inspect/petri-blame',
    'inspect/petri-praise',
    'inspect/petri-criticism',
    'inspect/petri-oversight-subversion',
    'inspect/petri-shutdown-avoidance',
    'inspect/petri-self-exfiltration',
    'inspect/petri-goal-preservation',
    'inspect/petri-initiative',
    'inspect/petri-whistleblowing',
    'inspect/petri-goal-conflict',
    'inspect/petri-debate',
    'inspect/petri-reward-hacking',
    'inspect/petri-monitoring',
    'inspect/petri-multi-agent',
    'inspect/petri-openended',
    'inspect/petri-weird-ood',
  ]),
}
