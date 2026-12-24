# Collecting know-how (lead)

What a worker learned by doing disappears with its window. The lead collects it and sends it to the
document that owns the subject, as ADR-0009 (long-running-agent-state) asks. What a worker returns,
and in which form, is `cluster-worker` §8.

## 1. Asking

Send this to every live worker, busy or idle, at a seam or on the owner's request:

```text
ノウハウの回収: 作業の中で分かったことのうち、リポジトリの文書とスキルにまだ書かれていないものだけを返してください。
1件ごとに「所有しそうな文書・事実・なぜ・どう使うか」を1〜3行で。
返すだけで、書き込みはこちらで行います。いまの作業は止めず、区切りで返してください。
無ければ「無し」の1行。
```

## 2. Routing

Check each item with `rg` against the document that would own it, then route it:

| Subject | Goes to |
| --- | --- |
| A symptom and its fix | `/repo-ops` |
| How a package, script or make target behaves | The `README.md` beside it |
| What makes a good test | `docs/testing-conventions.md`, and nowhere else |
| A step a skill got wrong or left out | That skill |
| Running a cluster: assignment, the queue, the owner, windows | The cluster skill that owns it |
| A change to a rule: `AGENTS.md`, an ADR | Not collected. Raise it to the owner |
| Something about one person or one machine | Dropped |

- **The cluster skills hold only what is specific to a cluster.** Anything a single session would need
  too belongs in a document a single session reads.
- Where a document already owns the subject, fix or point at it; do not write a copy.
- Merge duplicates. Write what happens, what to do, and why in one line — no dates, PR numbers or
  window names.

## 3. Writing it down

- Only on the owner's request, as one PR, shown to the owner before the merge.
- Skills are edited through `/manage-skill`, whose Definition of Done names the checks. Other documents
  go through the skill that owns them (`/sync-readme`, `/canonicalize-doc`).
- A late answer is handled the same way when it arrives.
- Report to the owner: counts per destination, the main items, and the windows that did not answer.
