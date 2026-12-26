# The know-how collection loop (the lead's side)

The hands-on know-how a worker gains during work is lost when its window closes. The lead collects it and **folds it
into this skill set** — the canonical home of cluster operating know-how is `/cluster-bootstrap`, `/cluster-lead` and
`/cluster-worker`, and it is not left anywhere else (such as each window's private notes). The worker's side (what to
return, in what form, and when) is owned by `/cluster-worker` §9. `local.md` is
`.claude/skills/cluster-bootstrap/references/local.md`.

## 1. When to run it

- When the owner asks.
- At breaks: after a tag, after a phase or a large group of PRs ends, before closing or compacting a worker window. It
  is best to ask in the same round as winding windows down (`/cluster-bootstrap` §4).

## 2. Who to send to

Every live local worker (busy and idle alike). Name the windows not sent to, and the windows that did not reply, in the
report to the owner.

## 3. The request text (fixed form)

```text
ノウハウの回収: 先に /cluster-worker とその references/ を読み、まだ書かれていないものだけを返してください。
1件ごとに「置き場（references のファイル名か SKILL.md の節）・事実・なぜ・どう使うか」を1〜3行で。
返すだけで、スキルへの書き込みは統括が行います。いまの作業は止めず、区切りで返してください。
無ければ「無し」の1行。
```

For busy windows, add that they should not stop their work. If there is a separate matter such as cleanup, add it to
the same text.

## 4. Sorting and removing duplicates

For each reply, check the skill set and the owning documents with `rg`.

| Contents | Where it goes |
| --- | --- |
| A worker's hands-on practice that holds in any repository (git and PRs, reviews, the shell). Practice not limited to clusters also goes here (the `references/` of `/cluster-worker` are read by single windows too) | The matching common file in the `references/` of `/cluster-worker` |
| Hands-on practice specific to this repository (a command, a path, an ADR number, a check name) | The matching section of `local.md`, or the matching file of `local.md` *Local files* |
| The lead's judgments (merge order, how to consult the owner, approval lines) and operations | The body or `references/` of `/cluster-lead` |
| Setup and cleanup | `/cluster-bootstrap` |
| An index row that looks up a fix from a symptom ("fails with ..." → how to fix) | `/repo-ops`. If a README or ADR owns the rule, point to it |
| Anything that changes a rule itself (ADR or `AGENTS.md` wording) | Do not fold it in. Raise it to the owner as a stop point |
| Circumstances specific to a person or machine (paths under the home directory, accounts, session IDs, the lead's private helpers) | Do not fold it in |

- **Keep the common files free of anything specific to a repository.** The common files are the ones whose name is none of
  `local.md` and `local-*`, translations included. Several repositories hold the same common files, and only the one that `local.md`
  *Names* says edits them does so. Elsewhere, do not edit them; write the item in the report to the owner.
- **If a document already owns it, point to it instead of copying.** Copying a rule owned by `AGENTS.md`, an ADR or a
  README into a skill means the skill does not move when the canonical moves.
- When several workers return the same thing, fold it into one line, or split it by angle per destination (the event
  in one section, the prevention in another).
- Do not write the history of an incident (dates, PR numbers, window names). Keep "what happens → what to do → why
  (one line)".

## 5. Folding it in

- **Edit skills with `/manage-skill`.** That skill owns the checks to run (read them by exit code, and match the
  description against the body; their names are in `local.md` *Reviews*). Do not make a separate list here. This is a public surface, so also apply the `/cluster-worker` §7 scan and
  an `rg` confirming there are no personal paths or accounts.
- **Make a fold-in PR only on the owner's request or at a collection break the owner set.** Put it in one PR and show it
  to the owner before merge. It is included neither in the owner's standing answers nor in proxy while the owner is
  away. `local.md` *Public-text patterns* says what its text is exempt from.
- When one `references/` file grows large (about 200 lines as a guide), consult the owner on whether to split it by
  topic or make it an independent skill. Do not reorganize on your own.
- When a reply arrives late, add it by the same procedure when it arrives, and report it in one or two lines.

## 6. Reporting to the owner

A table of counts and main items per destination, the windows that did not reply, and that late replies will be added
later.
