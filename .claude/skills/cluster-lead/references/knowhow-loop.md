# Collecting know-how (lead)

Detail for `cluster-lead` §8. What a worker learns by hand is lost when its window closes. The lead
collects it, and it is written where the next session will read it.

## 1. Ask

Send this to every live worker, busy or idle. Name the ones that did not reply when reporting.

```text
ノウハウの回収: 先に cluster-worker とその references/、repo-ops の Symptom index を読み、まだ書かれていないものだけを返してください。
1 件ごとに「所有しそうな文書・事実（再現する条件）・なぜ・どう使うか」を 1〜3 行で。確かめていないものは「未確認」と付けてください。
返すだけで、書き込みはしないでください。いまの作業は止めず、区切りで。無ければ「無し」。
```

## 2. Sort

Search the skills and the owning documents with `rg --hidden` before adding anything.

| Content | Goes to |
| --- | --- |
| A symptom and its fix | `repo-ops`, which owns the symptom index |
| How a worker reviews, or uses the shell and `gh` | `cluster-worker` and its `references/` |
| How the lead verifies, orders or raises things | `cluster-lead` and its `references/` |
| Setup and wind-down | `cluster-bootstrap` |
| What makes a good test | `docs/testing-conventions.md` |
| How a package, script or make target behaves | The `README.md` beside it |
| A step another skill got wrong or left out | That skill |
| Any other fact a README, `docs/` or an ADR owns | That document, not a skill. Report it as a gap; governing documents go to the owner |
| A change to a rule | Not collected. Raise it to the owner |
| One person's machine, account, paths or preferences | Not collected |

- **These skills hold only what is specific to a cluster.** What a single session needs too belongs where a single
  session reads it.
- Point at an owning document instead of copying it. The copy does not move when the original does.
- Verify a claim against the repository before writing it. Leave out what stays unverified.
- Drop the story: no dates, PR numbers or window names. Keep the condition, the action and the reason.
- Merge duplicates reported by several workers into one line.

## 3. Write it back

Only when the owner asked for it or agreed to the collection. The lead does not edit: hand it to a free worker as
an assignment with no issue (`cluster-worker` §2) and record it under 担当. `.claude/` is outside the default
scope, so the owner approves the plan, pasting the approval into that worker's window. The worker edits through `manage-skill`, in one PR, and the owner sees it
before it merges. When a reference file grows past about 200 lines, propose a split rather
than reorganizing it unasked.

## 4. Report

A table of counts and main items per destination, the windows that did not reply, and what was left out
as unverified.
