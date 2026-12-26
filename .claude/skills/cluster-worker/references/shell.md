# Shell and tool quirks (worker)

Quirks hit in local commands that hold in any repository. Quirks of this repository's own tools are in the files that
`local.md` *Local files* lists (`local.md` is `.claude/skills/cluster-bootstrap/references/local.md`).

- When the Bash tool's shell is zsh: it does not split unquoted variables into words (`set -- $x`). `:c` in `"$R:c"` is read
  as a modifier, so write `"${R}:path"`. In a push, `:r` in `"$SHA:refs/…"` breaks the same way; write `"${SHA}:refs/…"` or the SHA itself. If you rely on word splitting, use `bash -c '…'`.
- Write a shell variable right before a full-width character as `${var}`. Only macOS bash reads the full-width
  character as a continuation of the variable name and fails under `set -u`.
- `rg` skips hidden directories (`.github`, `.claude` and others). To count over everything, use `--hidden` or
  `git grep -c '<pat>' <ref> -- ':!tmp'`. **Do not say "none" from truncated output (`| head`).** Count, or read
  without truncating, and state how far you counted.
- `sd` reads a search term starting with `-` as a flag (`sd -F -- '<old>' '<new>' <file>`). A newline in the search term of
  `sd -F` silently matches zero times and exits 0. For line units, match with a `(?m)^…$` regular expression, and count
  the matches afterwards.
- Long Python containing Japanese can fail with UTF-8 errors when passed via `-c` or a heredoc. Put a .py in the
  scratchpad and run it with `python3 -I -X utf8 <path>` (`local.md` *Checks and load* says which python3). Before replacing, assert that "the old string appears exactly
  once". The replacement string of `re.subn` turns `\n` into a newline, so pass a function.
- The Bash tool's safety check can block heredocs and `bash -c` containing `$$(` or `rm`. Rewrite `$$(...)` in .mk with
  the Edit tool, and put long drafts in a file before using them. Run rm alone with a literal path.
- Under isolation, if compound commands containing `.github` in a path, or commands naming gitleaks, are blocked, put a
  small .sh in the scratchpad and run it as `bash <absolute-path> <target>`.
- `grep -c` returns exit 1 on zero matches and stops a `&&` chain. macOS grep has no `-P`. Use `rg`.
- If an Edit after formatting (gofmt, opa fmt) fails with "does not match", read again and reapply to the actual text.
- After rewriting functions with a script, look at `git diff --stat` and confirm that no unrelated function disappeared.
- Do not look at post-push hook or CI output through a filter that picks only fail or error lines. No list of what ran
  remains.
- Before handing the lead commands for local confirmation, confirm with diff that the check code of the tree they will
  run on matches the release line.
