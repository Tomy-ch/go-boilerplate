# Planning-stage usage measurement

Keep `<issue>-planning-stages.jsonl` beside the worktree's ignored run record. Append one JSON object
per stage outcome or dispatch attempt when it happens. Keep the same unique `run` identifier for
the whole planning run, including after resuming. Use a different identifier for a separately
approved planning run, even for the same issue.

| Field | Values |
| --- | --- |
| `run`, `mode`, `stage` | Stable run identifier, `full` / `draft-review` / `single`, and `3a` / `3b` / `3c` |
| `outcome` | `completed`, `failed`, `omitted` for a stage skipped by the chosen mode or its routing rules, or `unavailable` for a selected stage that could not be dispatched |
| `attempt` | Positive sequential number per dispatched stage. Use `0` for `omitted` and `unavailable`. |
| `requested_model`, `requested_effort` | Settings passed to a dispatch |
| `actual_model`, `actual_effort` | Values confirmed from runtime metadata. Write `unknown` for each unconfirmed value. |
| `reason` | For `omitted` or `unavailable`, record a short reason and omit the requested and actual fields. |

```jsonl
{"run":"example/1528-plan-1","mode":"draft-review","stage":"3a","outcome":"omitted","attempt":0,"reason":"excluded by mode"}
{"run":"example/1528-plan-1","mode":"draft-review","stage":"3b","outcome":"completed","attempt":1,"requested_model":"gpt-6.2-sol","requested_effort":"medium","actual_model":"unknown","actual_effort":"unknown"}
```

Run the report from the repository root and pass the selected JSONL paths explicitly. Use the
output only if `jq` exits successfully. A file read error can leave partial output.

```sh
jq -s -f scripts/agent/plan-stage-usage/plan-stage-usage.jq tmp/1528-planning-stages.jsonl
```

`observed_runs` counts distinct input runs. `missing_runs` under a stage counts observed runs
lacking a record for that stage. The report counts retries as separate dispatch attempts and keeps
`omitted` and `unavailable` outside the attempt totals. An `unknown` in either actual distribution
counts an unconfirmed value, independent of what was requested.

Report how many runs were selected and how many lacked any JSONL record alongside the report's
observed run count. When computing actual model shares, divide each confirmed model count by the
total of the confirmed model counts, and state that denominator and the unknown count. If no
model values are confirmed, the share is unavailable. The record format stores model and effort
settings and outcomes. Keep transcripts, credentials, and payloads outside these files.
