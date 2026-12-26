# Stricter rules a repository may set (cluster)

The three cluster skills carry one set of defaults. A repository that keeps more with the owner turns on the rules below, by
name, with a row in `local.md` *Rows added to the standing answers* (`local.md` is
`.claude/skills/cluster-bootstrap/references/local.md`). **A rule that is turned on replaces the text of the three skills that it
conflicts with.** A rule that no row names is not in force, and the default stays.

- The lead does not ask for a standing answer (`/cluster-bootstrap` 1.4) on anything that a rule in force gives to the owner.
- The lead asks the owner in the lead's own window, and the owner's words go to the worker under the usual heading
  (`/cluster-worker` §4).
- While the owner is away, what a rule in force gives to the owner waits. The proxy does not decide it.

| Rule | Default | When turned on |
| --- | --- | --- |
| *Publishing* | The worker pushes and opens the PR | The lead does, after the owner's answer (§1) |
| *Merge* | The lead merges on the standing answer | The owner approves each batch (§2) |
| *Choice of reviews* | Both reviews run without asking | The owner answers per skill, on an estimate (§3) |
| *Plans* | The lead approves every plan short of a stop point | The lead approves only the range the row names (§4) |
| *Delegation* | It holds until the window is replaced | It can have other words, and can end with each assignment (§5) |
| *Unanswered questions* | The lead decides a question with no answer (`/cluster-lead` §3) | Every such question goes to the owner, each time it comes up |
| *Closing finished issues* | The lead closes an issue that triage found already done | The lead puts it to the owner with the grounds |

## 1. Publishing

This covers every push, opening or editing a PR, and posting review findings or answering
threads on it. The worker still commits, reviews, scans
and reads CI.

1. The worker runs `/submit-pr` up to its push and stops there; for a request with no push (an edit of the body, an answer to a
   thread), it starts here. It writes the title and the body to files under `tmp/`, and sends the
   request below. After sending it, the worker does not move the branch until the lead answers.

   ```text
   #<PR か issue の番号>（worker<N>）: 公開可 head <SHA>
   行うこと: <push / PR の作成 / PR の更新 / スレッドへの返事> / branch <名前> → base <名前>
   題と本文: <パス> / スレッド: <ID と返事の文のパス。無ければ省く>
   走査: <`/cluster-worker` §7 の結果>
   ```

2. The lead reads the diff and the text, then asks the owner, showing the branch, the head, the base, the title and what the body
   says.
3. On the owner's answer, the lead publishes exactly that, from a worktree whose HEAD is that head, because the push hooks and the
   secret scans read HEAD. The lead's own worktree will do when it is clean.

   ```sh
   git switch --detach <SHA>
   git push origin HEAD:refs/heads/<branch>
   gh pr create --draft --base <base> --head <branch> --title "<題>" --body-file <本文>
   ```

   `.claude/skills/cluster-worker/references/git-pr.md` §3 applies to this push. If the branch no longer points to that head, ask
   again. If the push went through and the step on the PR failed, repeat only that step. Tell the worker the PR number and what was done; the worker
   then goes on with `/submit-pr` from right after that operation, its stamp and its check of the linked issues included.
4. A fix after a CI failure, taking in the base, an edit of the body and an answer to a review thread are each a new publication.
   Combine them into one request. For a review thread, the worker writes the answer, and the lead posts it and resolves the thread.
5. Run the review skills with the option that keeps them from posting (`--no-comment` where the skill takes it), and give the
   findings to the lead with the report.

## 2. Merge

- After the checks on the stacked tree and before the first merge, the lead shows the owner the PR numbers, their heads and the
  order. The answer covers exactly that list.
- When a head or a base moves, a PR is added, or the order changes, ask again for what changed.
- Where the ruleset requires an up-to-date branch, each merge changes the next PR's head, so an answer carries only the first PR
  through. Ask for the next one when it comes back with its new head and has passed the checks.

## 3. Choice of reviews

- Before the reviews, the worker sends one estimate for each skill: what moved, what the skill is likely to find, and why. The
  lead asks the owner per skill, not "all of them?".
- The worker runs what was approved. For each skill that was not approved, it writes the owner's answer in the
  "省略と見積もり" section of the PR body.

## 4. Plans

- The row says which plans the lead may approve (by path, by size, or by kind). Every other plan goes to the owner, and the
  worker starts only after the owner's answer.
- When it is unclear whether a plan is in the range, it is not.

## 5. Delegation

- **Other words**: when the row gives the text for the `委任` field, the lead puts that text on the startup line
  (`/cluster-bootstrap` 1.3) instead of the one written there. It can grant less than that text, not more.
- **One assignment at a time**: when the row says so, the delegation ends when the assignment does (`merge 済`, the end of
  an assignment that opens no PR, or the lead taking it back). The worker writes the end in its run record, and carries out no relayed answer after it. Before the next
  assignment, the owner types the one line `統括: <統括の窓の名前> / 委任: <文>` in that window. The lead tells the owner when it
  is due. A /compact block that is pasted after the end (from opening
  the PR on, or at the end of an assignment without a PR) says `委任: 無し（担当の終わりで終了）` instead of the old text. Typing it is part of starting a window, so asking the owner to type it there is allowed.
