#!/usr/bin/env sh
set -eu

source_root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
command -v jq >/dev/null
fixture=$(mktemp -d)
trap 'rm -rf -- "${fixture}"' EXIT
fixture=$(CDPATH='' cd -- "${fixture}" && pwd -P)
main="${fixture}/main repo"
linked="${fixture}/linked repo"
outside="${fixture}/outside repo"
router="${main}/.agents/doc-router/doc-router.sh"

mkdir -p "${main}/.agents/doc-router" "${main}/src/nested" "${main}/dest" "${main}/.codex"
cp -p "${source_root}/.agents/doc-router/doc-router.sh" "${router}"
cp "${source_root}/.codex/hooks.json" "${main}/.codex/hooks.json"
printf 'src/* = docs/first.md # Document A\ndest/* = docs/second.md # Document B\n' > "${main}/.agents/doc-router/routes.conf"
touch "${main}/src/README.md" "${main}/dest/README.md"
git -c init.defaultBranch=main init -q "${main}"
git -C "${main}" add -- .agents .codex src/README.md dest/README.md
git -C "${main}" -c core.hooksPath=/dev/null -c commit.gpgSign=false -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm fixture
git -C "${main}" -c core.hooksPath=/dev/null worktree add -q --detach "${linked}" HEAD
git -c init.defaultBranch=main init -q "${outside}"
git -c init.defaultBranch=main init -q "${main}/src/nested"

hook=$(jq -er '.hooks.PreToolUse[] | select(.matcher == "apply_patch") | .hooks[].command' "${main}/.codex/hooks.json")
errors="${fixture}/stderr"
shell=$(command -v sh)

assert_context() {
  jq -e --arg text "$1" '
    .hookSpecificOutput.hookEventName == "PreToolUse" and
    (.hookSpecificOutput | keys == ["additionalContext", "hookEventName"]) and
    (.hookSpecificOutput.additionalContext | contains($text))
  ' >/dev/null
}

assert_once() {
  count=$(jq -r '.hookSpecificOutput.additionalContext' | awk -v word="$1" '
    NR == 1 { sub(/^Read before editing — /, "") }
    index($0, word) == 1 { count++ }
    END { print count + 0 }
  ')
  [ "${count}" -eq 1 ]
}

patch_payload() {
  jq -n --arg cwd "$1" --arg command "$2" '{cwd:$cwd, tool_name:"apply_patch", tool_input:{command:$command}}'
}

invoke_codex() {
  launcher=$1
  shift
  patch_payload "$@" | (CDPATH='' cd -- "${launcher}" && "${shell}" -c "${hook}") 2>"${errors}" || return "$?"
  [ ! -s "${errors}" ]
}

assert_silent() {
  [ -z "$1" ] && [ ! -s "${errors}" ]
}

update='*** Begin Patch
*** Update File: local.ts
*** End Patch'
result=$(invoke_codex "${main}/src" "${main}/src" "${update}")
printf '%s\n' "${result}" | assert_context 'src/local.ts: governed by src/README.md'

result=$(invoke_codex "${main}" "${main}/dest" "${update}")
printf '%s\n' "${result}" | assert_context 'dest/local.ts: governed by dest/README.md'

move="*** Begin Patch
*** Update File: local.ts
*** Move to: ../dest/new folder/moved.ts
*** Add File: ./added.ts
*** Delete File: ${main}/src/deleted.ts
*** Update File: ${main}/src/local.ts
*** Update File: ${linked}/src/local.ts
*** Add File: shared.ts
*** Move to: ../dest/orphan.ts
*** Add File: ${outside}/none.ts
*** Add File: nested/none.ts
*** End Patch"
result=$(invoke_codex "${main}/src" "${main}/src" "${move}")
for expected in \
  'src/local.ts: governed by src/README.md' \
  'dest/new folder/moved.ts: governed by dest/README.md' \
  'src/added.ts: governed by src/README.md' \
  'src/deleted.ts: governed by src/README.md' \
  "${linked}/src/local.ts: governed by src/README.md"; do
  printf '%s\n' "${result}" | assert_context "${expected}"
done
printf '%s\n' "${result}" | assert_once 'src/local.ts: governed by'
printf '%s\n' "${result}" | jq -e --arg link "${linked}" '
  .hookSpecificOutput.additionalContext |
  (split("\n") | map(select(startswith($link) | not)) | join("\n")) |
  (contains("orphan.ts") or contains("none.ts")) | not
' >/dev/null

linked_result=$(invoke_codex "${linked}/src" "${linked}/src" "${update}")
printf '%s\n' "${linked_result}" | assert_context 'src/local.ts: governed by src/README.md'

result=$(invoke_codex "${main}" "${main}" '*** Begin Patch
*** Update File: src/first.ts
*** Move to: src/second.ts
*** End Patch')
printf '%s\n' "${result}" | assert_context 'src/first.ts: governed by src/README.md'
printf '%s\n' "${result}" | assert_context 'src/second.ts: governed by src/README.md'

result=$(invoke_codex "${main}" "${outside}" "${update}")
assert_silent "${result}"
result=$(invoke_codex "${outside}" "${outside}" "${update}")
assert_silent "${result}"
result=$(invoke_codex "${main}/src" "${main}/src" '*** Update File: local.ts')
assert_silent "${result}"
result=$(invoke_codex "${main}" "${main}" '*** Begin Patch
*** Add File: root.ts
*** End Patch')
assert_silent "${result}"

for tool in Edit Write; do
  result=$(jq -n --arg name "${tool}" --arg target "${main}/src/local.ts" \
    '{tool_name:$name, tool_input:{file_path:$target}}' | "${shell}" "${router}" --hook 2>"${errors}")
  printf '%s\n' "${result}" | assert_context 'src/local.ts: governed by src/README.md'
  [ ! -s "${errors}" ]
done

for bad in '{' '{"tool_input":{"file_path":12}}' '{"cwd":7,"tool_input":{"command":"bad"}}' '{"tool_input":{"file_path":"root.ts"}}'; do
  result=$(printf '%s' "${bad}" | "${shell}" "${router}" --hook 2>"${errors}")
  assert_silent "${result}"
done

no_jq="${fixture}/no jq"
mkdir "${no_jq}"
ln -s "$(command -v dirname)" "${no_jq}/dirname"
ln -s "$(command -v git)" "${no_jq}/git"
result=$(patch_payload "${main}/src" "${update}" | PATH="${no_jq}" "${shell}" "${router}" --hook 2>"${errors}")
assert_silent "${result}"

printf '%s\n' 'doc-router の合成フック検証に成功しました'
