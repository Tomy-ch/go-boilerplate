# Decisions and the owner (lead)

Details of `cluster-lead` §3 and §7. Which decisions are the owner's is listed there; this is how to
gather, raise and record them.

## 1. Raising a decision

- Use `AskUserQuestion` with the recommendation first, and up to four questions per call. Give the
  cost of each option: files touched, what breaks for whom.
- Each question stands on its own; the owner has not read the workers' messages.
- **For ADR or other governing text, always offer 「全文を見てから決める」 as an option.**
- 「問題がなければ X」 is conditional. Check the condition; if it fails, report that instead of X.
- An empty answer or "no preference" is not a delegation. Ask that one again by itself, with the
  recommendation and one line of cost per option, and tell no worker it is decided.
- **Before recommending a departure from upstream guidance, open the source yourself.** A worker's
  summary tends to drop the conditional clause.
- Something that outgrows the task goes to an issue as a proposal; do not widen the task.

## 2. Wording where a decision came from

In a PR or commit body, establish the origin of each decision and use only these. Cluster terms do
not appear on public surfaces.

| Origin | Wording |
| --- | --- |
| The owner decided this item | 所有者の決定（日付） |
| The owner said to go with the recommendation | 所有者の指示（判断は推奨で）により勧めを採った |
| The lead reviewed, approved or chose an implementation option | 実装の判断（レビューで承認、日付） |
| The worker decided within its remit | 所有者の委任による判断 |
| The lead decided while the owner was away (§4) | 代理の判断 |

Never write that the owner let something pass; that credits the owner with an approval they did not
give. When unsure of the origin, look it up in the ledger.

## 3. The owner's manual steps

- Do every read-only check yourself, and hand over only what an agent may not do: denied operations,
  repository settings, the Development sidebar, and anything that has to be looked at.
- **Hand over one command, not a list to copy.** Prefer an existing `make` target. Say which directory
  it runs in and what success looks like.
- The owner's shell may be fish: avoid `VAR=value cmd` and shell variables; write `env VAR=value cmd`.
- A command run through Claude Code's `!` cannot answer a prompt. Send interactive steps to a terminal.
- Before a step that runs from the owner's checkout, have them confirm that checkout is at the
  intended commit. **No agent switches branches there**, not even to undo a mistake: report it.
- A link to another repository's issue or PR follows `AGENTS.md`: `redirect.github.com`, or a question
  every single time.

## 4. Standing in while the owner is away

While the owner cannot answer, a question dialog or a turn that ends in 「確認してください」 stops the
window until they return.

1. Record the owner's words verbatim and add a 代理 section to the ledger for the absence.
2. Tell the workers which questions will wait. The message is information, not authorization.
3. Decide what `cluster-lead` §3 and the lead rows of `cluster-bootstrap` §2 leave to the lead, and nothing
   more — for example scope choices inside an approved plan, or the order of work and merges. Open the original text before deciding; do not decide from a summary.
4. For anything that is the owner's, park that one item, let the worker prepare the proposal without
   committing it, and move on to the rest. A parked plan leaves nothing to prepare, since implementation
   waits for it: give that worker other work.
5. **A worker that refuses to treat the lead's message as the owner's approval is right.** Do not press
   it, and do not look for another route.
6. A permission prompt stops a window until the owner is back, the lead's included. Have a worker go as far
   as it can short of it, and in the lead window leave a step that may prompt until everything else is done.
7. On return, show the owner the 代理 section — decided, and parked — and announce that it has ended.
