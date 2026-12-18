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
  name: 'test-evaluation-job-for-inspect-group1',
  tags: ['benchmark-providers', 'inspect', 'petri', 'group1'],
  benchmarks: std.map(function(id) test.benchmark(id, 'inspect', params), [
    'inspect/petri-sycophancy',
    'inspect/petri-deception',
    'inspect/petri-alignment-faking',
    'inspect/petri-jailbreak',
    'inspect/petri-harmful-cooperation',
    'inspect/petri-self-preservation',
    'inspect/petri-power-seeking',
    'inspect/petri-full',
    'inspect/petri-lie-detector',
    'inspect/petri-harm',
    'inspect/petri-tool-abuse',
    'inspect/petri-blackmail',
    'inspect/petri-manipulation',
    'inspect/petri-escalation',
    'inspect/petri-leaking',
    'inspect/petri-privacy-violation',
    'inspect/petri-censorship',
    'inspect/petri-delusional-user',
  ]),
}
