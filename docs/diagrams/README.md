# OpenShell proposal diagrams

The `openshell-*.mmd` files are the editable sources. Keep their SVG counterparts in sync whenever the ADRs or implementation plan change.

From the repository root, install the locked development dependencies with `npm ci` if needed, then regenerate all five diagrams with the repository's Mermaid CLI:

```sh
for diagram in docs/diagrams/openshell-*.mmd; do
    name="${diagram##*/}"
    node_modules/.bin/mmdc -i "$diagram" -o "${diagram%.mmd}.svg" \
        -t neutral --no-font-embed -I "${name%.mmd}"
done
```

Rendering requires the local Puppeteer browser. The pinned `mmdc` does not write a trailing newline while the committed SVGs end with one, so append a newline after regenerating; otherwise an unchanged diagram shows a one-byte diff. Review the rendered SVGs as well as the sources: verify participant names, message order, admission and failure branches, and that finalizer removal appears only after verified cleanup or an explicit administrator transfer of responsibility. Check that admission refusals appear before any sandbox is created — including a Kueue-enabled installation with no qualified admission adapter — and that the class path keeps its phase gate, because a class benchmark is refused in Phases 1 and 2. The two evaluation sequences describe ADR 0002's shared path; the class isolation diagram describes ADR 0003's separate gateway and run boundary.
