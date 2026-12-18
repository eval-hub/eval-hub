local test = import 'test.libsonnet';

test.mergeOptional(
  {
    model: test.model(),
    name: 'test-evaluation-job-for-inspect-report-dual-export',
    tags: ['benchmark-providers', 'inspect', 'dual-export'],
    benchmarks: [
      test.benchmark('inspect/arc', 'inspect', {
        task: 'inspect_evals/arc_easy',
        num_examples: 1,
        epochs: 1,
        max_tasks: 1,
      }),
    ],
    exports: {
      oci: {
        coordinates: {
          oci_host: test.env('OCI_REGISTRY'),
          oci_repository: test.env('OCI_REPOSITORY'),
          oci_tag: test.env('OCI_TAG_INSPECT_DUAL', 'inspect-dual-export-fvt'),
        },
        k8s: {
          connection: test.env('OCI_SECRET_NAME'),
        },
      },
    },
  },
  test.experiment('my-test-experiment-inspect-dual-export'),
)
