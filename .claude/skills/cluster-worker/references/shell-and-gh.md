# Shell and gh pitfalls

General behaviour of the tools, collected because each one produces a wrong answer that looks right. Symptoms
specific to this repository — gates, generation, containers, slots — belong to `repo-ops`.

## 1. Empty or successful output that is not

- A pipe returns the last command's exit code: `go test ... | tail` succeeds when the tests fail. Write the
  output to a file and read the exit code before chaining anything to it.
- A truncated listing (`| head`) cannot show that something is absent. Count, or read all of it, and say how
  far you looked.
- `rg` skips hidden directories, so `.github/`, `.claude/` and `.makefiles/` are missing from a plain search.
  Pass `--hidden`, or use `git grep`.
- `rg` and `grep` exit 1 on no match, which stops an `&&` chain.
- `gh api --paginate` concatenates one JSON document per page. Compare the count with the total before
  concluding that something does not exist.

## 2. gh

- `gh pr view` and `gh issue view` do not accept `--comments` together with `--json`. Use `--json comments`.
- `gh run view --log-failed` has nothing until the run completes. To read a failure earlier, fetch that job's
  log through `gh api repos/<owner>/<repo>/actions/jobs/<job-id>/logs`.
- Before editing a PR body, fetch the current one and edit that. An old local draft erases what was added
  since.
- `Fix: #N` in a commit subject reads as a closing keyword. Put the number at the end, in parentheses.

## 3. zsh and editing tools

- zsh does not split an unquoted variable into words. Use an array, or `bash -c`.
- In zsh, `"$R:c"` applies a modifier. Write `"${R}:path"`, and use braces before a full-width character too.
- `sd` reads a pattern that begins with `-` as a flag. Use `sd -F -- '<old>' '<new>' <file>`.
- After a scripted replacement, check `git diff --stat`: a pattern that matched nothing succeeds silently, and
  one that matched too much removes unrelated code.

## 4. Copying and breaking a tree on purpose

- In a worktree, `.git` is a file that points at the real repository. A copy made with `cp -r` or `rsync` still
  points there, and git commands in the copy change the original's index. Use
  `git archive HEAD | tar -x -C <dir>`.
- When breaking code to see whether a test notices, do it in such a copy, or back the file up first. Restoring
  through git discards uncommitted work.
- Confirm with a diff that the break was applied before reading the result. A mutation that did not apply looks
  like a test that did not notice.
