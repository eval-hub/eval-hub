# OpenShell proposal diagrams

The `openshell-*.mmd` files are the editable sources. Keep their SVG counterparts in sync whenever the ADRs or implementation plan change.

The [agent evaluation Developer Preview for the RHOAI 3.7 GA release](../design/openshell-rhoai-3.7-developer-preview.md) has two diagrams for [RHAI-151961](https://redhat.atlassian.net/browse/RHAI-151961). The [architecture](openshell-preview-architecture.svg) shows how EvalHub selects a benchmark’s native OpenShell policy under Option B. A trusted launcher runs in a separate namespace and each sandbox supervisor enforces the selected policy. The [sequence](openshell-preview-sequence.svg) follows an agent evaluation through tenant authorization, policy verification, tenant-scoped callbacks, tool use, scoring and cleanup, including administrator recovery. The other six diagrams describe the longer-term architecture.

From the repository root, install the locked development dependencies with `npm ci` if needed, then regenerate all diagrams with the repository's Mermaid CLI:

```sh
for diagram in docs/diagrams/openshell-*.mmd; do
    name="${diagram##*/}"
    node_modules/.bin/mmdc -i "$diagram" -o "${diagram%.mmd}.svg" \
        -t neutral --no-font-embed -I "${name%.mmd}"
done
```

Rendering requires the local Puppeteer browser. The pinned `mmdc` does not write a trailing newline while the committed SVGs end with one, so append a newline after regenerating; otherwise an unchanged diagram shows a one-byte diff. Review the rendered SVGs as well as the sources: verify participant names, message order, admission and failure branches, and that finalizer removal appears only after verified cleanup or an explicit administrator transfer of responsibility. Check that admission refusals appear before any sandbox is created — including a Kueue-enabled installation with no qualified admission adapter — and that the class path keeps its phase gate, because a class benchmark is refused in Phases 1 and 2. The two evaluation sequences describe ADR 0002's shared path; the class isolation diagram describes ADR 0003's separate gateway and run boundary. The component ownership diagram is the simplified delivery view of the same system: it classes every node by who delivers it — code that already exists in EvalHub, the pinned OpenShell release together with its platform dependencies, new EvalHub and TrustyAI Service Operator work, new platform-module work, evaluated code, and external endpoints — and it sets `flowchart` layout keys (`wrappingWidth`, `nodeSpacing`, `rankSpacing`) so that a deliberately small node set stays legible on one screen. Mermaid 12 renders the default `neo` look with `filter: drop-shadow(1px 2px 2px rgba(185,185,185,1))` on every node and cluster rect, and tooling that honours `fill` but not the filter's blur paints it as a solid grey rectangle under each box; `look: classic` drops the filter and the gradient stroke instead, and all diagram sources use that setting for consistency. When reviewing it, check that the colour classes and the legend still agree, that no platform capability (provisioning service, interceptor, admission controller, guardrails, TTL sweeper) is drawn as something OpenShell already supplies, that nodes which exist in this repository today stay green, and that ADR 0003's class path remains a refusal rather than a dispatch path.
