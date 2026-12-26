# Decisions and the owner (lead)

Details for `/cluster-lead` §3 and §8. What counts as a stop point or trip-wire is owned by `AGENTS.md` *Where you may
stop*. This file holds the procedure for gathering judgments inside the cluster, raising them to the owner, and
recording them. `local.md` is `.claude/skills/cluster-bootstrap/references/local.md`.

## 1. Raising to the owner

- **The owner's answers and instructions come in at the lead's window, and the lead relays them.** This is the normal route.
  The owner typing in a worker window is an interrupt, for urgent cases only. Neither the lead nor a worker asks the owner
  to type an approval in a worker window. Two things stay in that window: starting and naming (`/cluster-bootstrap` 1.3)
  and the answer to its permission confirmation. How a worker handles an interrupt is
  owned by `/cluster-worker` §4.
- **When a worker reports that a relayed answer cannot carry an operation, raise it to the owner in the lead's window**, with
  what stopped it. While the owner is away, hold it (§4). The lead carries out the operation in the worker's place only when the owner chose that there, and only
  within the lead window's own rules and permissions.
- **The dialog (AskUserQuestion) stops the lead's window until it is answered.** Open it only when the owner has just written,
  or when nothing else can move; put up to 4 questions in one round. Otherwise put one question at the end of the reply, keep it
  in the ledger, and move the rest. Ask the same thing again only when something has changed. Silence is not approval.
  - **Make each question readable on its own.** The owner may see only the dialog. Put the PR or issue number, what is to
    be decided, and why it goes to the owner into the question text.
  - Show every option the worker sent; plainer words are fine, dropping one is not. Put the recommendation first and mark it `(Recommended)`. Write the cost (files touched, what breaks for whom) on every
    option.
  - When raising a plan, attach the commits it plans to make.
- Relay the answer to the worker under the heading `所有者の回答（日付）`, in the owner's words unchanged, with the PR or issue
  number, the question, and the option chosen. A bare "go with the recommendation" could be read as the answer to another
  question. If the options shown to the owner were worded differently from the worker's, also say which of the worker's
  options the answer is. Whatever the lead
  adds goes under `統括の判断` (`/cluster-worker` §4 owns both headings).
- **For ADR wording, show it before and after, and always include an option to choose "see the full text first".**
- When a change needs the owner's approval, ask in one question for the wording and for the merge once CI is green. The answer
  covers only what it says, for the wording shown and the PR or issue that the question named. When the stricter rule *Merge* is on, its §2 still asks for the merge.
- When the owner answers conditionally ("X if there is no problem"), confirm that no problem matching the condition
  exists before proceeding. If one does, the answer no longer covers the operation: do not proceed, in that form or in
  another. Ask the owner again, with what broke the condition and the options that remain. Only what the answer itself says
  to do in that case needs no new question. While the owner is away, hold it (§4).
- When the answer to a question that is the owner's to decide is "No preference" or empty, do not read it as delegation. It stays open:
  at the next time the dialog rule above allows, ask it on its own,
  with the recommendation and each option's cost on one line each. Until an answer comes, do not tell the worker it is
  decided.
- Before recommending a deviation (a configuration that departs from the official recommendation), **the lead opens
  the official source text itself.** Do not rely on the worker's summary — a recommendation built on a summary that
  dropped a conditional clause ("if ...") tends to be wrong. "There is no text saying ..." holds only for the range of
  pages actually opened.
- When asking the owner to choose "as officially recommended", state as a number how many resources and Regions it
  covers.
- For a review that goes beyond scope (the design of another use case, revisiting a repository-wide ADR), do not widen
  it on the spot; first propose filing an issue and reviewing it elsewhere.
- When comparing adding or combining checks, do not decide on the number of tools or the simplicity of CI. Judge a CI
  shape proposal by "is the tree that gets merged confirmed green on the checks it needs" — a proposal that skips a
  check is allowed only when it can show that the check's inputs do not change.
- **Before adding a detection suppression, see whether it can be avoided.** If the commit that hit it is not pushed
  yet, have the worker cut a new branch from the same base, fix only what was hit, and rebuild on it (not rebase, amend
  or force push). Put a suppression (a stop point) to the owner only when it cannot be avoided. Changing only the
  reference inside a suppression's reason is not a new suppression (confirm the ID, scope and withdrawal condition are
  unchanged).

## 2. Wording for where a decision came from

For the "decisions made" in a PR body or commit body, confirm the source of each decision and write it only with the
wording below. Do not write anything that `local.md` *Public-text patterns* forbids there.

| Source | Wording |
| --- | --- |
| The owner decided it individually (AskUserQuestion and the like) | `所有者の決定（日付）` |
| The owner delegated with "go with the recommendation", and the recommendation was adopted | `所有者の指示（判断は推奨で）により勧めを採った` |
| The lead reviewed and judged or approved it (an implementation-scope judgment that is not approval of ADR wording, and the like) | `実装の判断（レビューで承認、日付）` |
| A worker decided it within the delegated range | `所有者の委任による判断` |
| The lead decided it as proxy while the owner was away (§4) | `代理の判断` |

- Do not write `所有者が通した` — it attributes to the owner something the owner did not approve.
- If the source cannot be told apart, the worker asks the lead. The lead confirms it in the decisions section of the
  ledger.

## 3. The owner's manual steps

- **What the owner does, what the lead reads, and how to hand a command to the owner's terminal are in `local.md` *Owner's
  manual steps*.** The lead runs and records the confirmations it gives to the lead. If the owner is running the same thing
  at the moment, do not overlap. Anything that needs eyes goes to the owner.
- Before running, confirm the tree you run in is on the latest line. Running a confirmation command in an old tree
  judges with old checks.
- **Hand the procedure over as steps of one command each.** Do not have the owner copy a runbook's command sequence.
  Align with an existing entry point of the repository where possible. If the lead keeps a helper outside the repository that
  collects the steps, keep to the following.
  - For a step that runs make or a tool, first align the owner's local tree with the origin line (is the working tree
    clean → switch to the line → `--ff-only` → HEAD matches origin). Even if the premise is checked against origin's
    ref, what runs is the local tree.
  - Run an added step once by its name to see that it is reached. `bash -n` does not catch a step placed after `*)`.
  - Shell quirks (a variable right before full-width characters, zsh word splitting) are in
    `.claude/skills/cluster-worker/references/shell.md`.
  - For a step that temporarily rewrites a setting, read back only the values touched and confirm them. For a repository
    setting or an environment, also do the check of `local.md` *Environment* right after the work.
  - Do not judge success or failure on a specific line of make output. A bug in the recipe that prints that line makes
    the judgment impossible.
- A command run from `!` in the Claude screen cannot answer prompts (`read`) or typed input, and is cancelled. Guide the
  owner to run steps that need typed input in the owner's own terminal. A confirmation-only step can be fed with
  `printf 'y\n' |`.
- When copying a value (a digest and the like) from a log into an env file, do not pass it through the substitution
  that masks the values of `local.md` *Public-text patterns* (it also masks matching runs inside the value and breaks it). Write the value directly to the
  file, and show only its length on screen.
- Do not let a worker touch git in the owner's main checkout. If it happens, do not have it check out anything to put
  it back either (checking out a protected branch is a trip-wire); tell the owner.
- The lead cannot send to a Codex thread. Give the owner a question text that can be pasted as is (how far it should be
  answered, with paths and versions), keep the gist of the reply in the lead's `tmp/`, and give the worker the path.
- File issues in other repositories only when the owner asks. Confirm the default branch with
  `gh repo view --json defaultBranchRef` before reading. Do not write links to this repository (including `#N`) in the
  body. Do not implement ahead for downstream repositories (those that copy this repository) — the only thing allowed
  is filing an issue there and summarizing the content.

## 4. Proxying while the owner is away

Only when the owner says they are "stepping away" or "going to sleep" and leaves the running to the lead. **This is not
a standing procedure.** Withdraw it when the owner returns.

**What the proxy may decide is only "Everything else" in `AGENTS.md` *Where you may stop* — what was left to agent
judgment in the first place.** The following are decided neither by the proxy's recommendation nor by
another model's recommendation; **always wait for the owner to return**.

- Changing the wording of an ADR or of `AGENTS.md`, even with the meaning unchanged
- Resolving a disagreement between two sources that claim authority
- The other stop points and trip-wires (`AGENTS.md` *Where you may stop*), its *Protected documents*, and whatever else `/cluster-lead` §3 sends to the owner

The procedure is as follows.

1. Relay the owner's words as is to every worker. Make a proxy section in the ledger, and add, in the order they occur,
   what was decided, what the owner should choose on return, what was handed out, and the commands to run.
2. Decide "Everything else" judgments on the recommendation. For anything where recommendations split, the grounds are
   weak, or the official documents disagree, give the material to another company's model (Codex; the procedure is
   in `local.md` *Reviews*), have it produce a recommendation, and use that as material
   for the judgment. Codex cannot open external pages, so give it the official source text the lead opened and copied.
   Before deciding, open the source text in the tree yourself; neither a worker's summary nor a verifier replaces that.
3. Examples of what the proxy may decide: a plan's premises, choices within implementation scope (those that change no
   ADR wording, public contract, safe-side setting or cost-bearing setting), the **order** of merges and promotions.
   Deciding the order is
   not approving the promotion. Opening and merging a promotion PR is limited to destinations
   the owner approved before stepping away; other destinations wait until the owner returns.
4. What waits (stop only that one item and move the rest forward): in addition to the list above, reads run with the
   owner's permissions, what `local.md` *Owner's manual steps* leaves to the owner, irreversible operations, changes that
   weaken the safe side or widen conditions, bypassing protection, filing issues, and what a stricter rule in force gives to the
   owner (`/cluster-bootstrap` §2). A worker may draft ADR wording, but
   commit it only after the owner's approval.
5. What the proxy decided goes to workers under `統括の判断`, marked `代理の判断` so the PR body carries it (§2), and never under the owner's heading. A worker window may refuse to
   treat it as the owner's approval. That is correct, so do not force it through; keep it for the owner's return.
6. When the owner returns, tell every worker of the withdrawal. What is withdrawn is only the operation in which the
   lead decides in the owner's place; reviews and design checks with Codex continue. State this distinction in the
   message. Show the owner the ledger's proxy section (what was decided, and what was held).

## 5. Talking with the owner

- Report by what the work is for, not by PR number, and end with whether the owner has anything to do: the owner follows purposes,
  and otherwise has to ask.
- Turn a remark into the next step at once (a request into an assignment and a plan, a complaint into measured facts and a fix, an
  idea into agreement, a condition or a lighter way): a remark that is only noted comes back as a reminder.
- When the owner asks back, answer in prose before offering options again: the options were not what was asked for.
- Decide technical details and unlikely cases yourself, within `/cluster-lead` §3, and show the decision with its reason: the owner
  can overturn only what is visible.
- Hand over a command with what it does, where to run it, what you tried, how to undo it, and what you do after it: the owner
  approves the effect, not the string.
- When an explanation behind an approval turns out to be wrong, say so and ask again: the approval rested on it.
