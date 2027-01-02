# Model routing for issue work

Use this policy in `impl-issue`, `impl-review`, `test-review`, and `settle-comments`.
It assigns models to work stages, not to the whole session. Keep the implementation
worker on the available Sol-family model at medium effort after the plan is approved;
escalate unresolved design to planning and the human decision gate.

## Resolve a model at dispatch time

Inspect the models and effort controls actually available on the current delegation
surface. For each family below, select the newest available compatible model in that
family; do not freeze a versioned model identifier in a skill. Set effort through the
delegation control, not by writing the desired effort in a prompt. Record the resolved
model identifier, requested and actual effort (or `unknown`), and any substitute. If a
family is unavailable, use the closest available model for the same role and record the
deviation. If a required second finder cannot be dispatched, report that the paired
review did not run; do not present one finder as the pair. A separate agent context is
required for review even when it uses the implementer's model.

## Classify each stage separately

Planning is classified from the verified issue and base; review is reclassified from
the actual diff. Do not use the eventual finding severity to choose review difficulty
retroactively. Use the highest applicable row:

| Difficulty | Planning or review signal |
| --- | --- |
| Low | Narrow, mechanical, already-specified change with no contract or design choice |
| Normal | Bounded behavior change with settled design and no high-risk boundary |
| High | Cross-layer contract, authorization/security, aggregate or transaction boundary, migration/data semantics, or an unresolved design choice |

File count alone does not make a change high. Write the signal used for each
classification in the run record or review report. A human can request a different
difficulty; record that override.

## Dispatch matrix

| Stage | Low | Normal | High |
| --- | --- | --- | --- |
| Implementation and test finders | Sol, low | Sol, medium | Astra, medium **and** Sol, medium; independent contexts, findings deduplicated |
| Finding verifiers | Sol, medium | Sol, medium | Sol, medium |
| Comment auditors | Sol, low | Sol, low | Sol, low |
| Plan | Sol, medium drafts | Sol, medium drafts; Astra, low reviews; implementer reads both | Astra, high researches and drafts; a separate Astra, high agent reviews; implementer reads both |

Finders and verifiers receive the evidence independently. A verifier must re-derive a
finding from source, even if its model family matches a finder or the implementer.
Keep the human gate for architecture, domain, and policy choices at every difficulty.

Plan mode controls stage count, not the model family: `single` is the low plan shape,
`draft-review` the normal shape, and `full` the high shape. When the user explicitly
chooses another plan mode, keep that choice and assign the models for the stages that
actually run by their role in the selected shape; state when a requested lower-cost
mode omits the normal or high review pass.
