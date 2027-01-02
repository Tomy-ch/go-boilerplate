---
name: new-env
description: >-
  Add a new environment variable to the project end-to-end, keeping the typed config struct, env file samples, and documentation in sync — the field of the subsystem's input struct, its getter, the testing mock, `env/.env` plus the per-environment `env/.env.{ci,dev,stg,prd,dast}`, and the `env/README` table row. Confirms variable name, type, description (en + ja), required vs default, and per-environment values before writing. Use it whenever a new setting must be readable from the environment — 「環境変数を追加して」. Do NOT use it to change an existing variable's value only (edit the env file directly).
---

# New Env

Adds a new environment variable to the project end-to-end. The variable is read into the subsystem's input struct, which the typed `Config` holds, exposed via a getter, set in each per-environment sample `env` file, and documented in `env/README.md`.

A Japanese reference translation of this skill is available at `SKILL.ja.md` in the same directory (not loaded as a skill; for human reference only).

## When to Use

Use this skill when:

- A new env var is needed (new feature flag, tunable timeout, external service URL, etc.).
- Multiple files need to stay in sync and you want them updated consistently.

Do NOT use this skill for:

- Renaming an existing env var (different workflow — rename across all places).
- Removing an existing env var (deletion is reverse-direction and safer to do by hand).
- Adding a whole new subsystem (e.g., a new `RedisConfig` group). This skill assumes the subsystem already exists. For a new subsystem, do the first variable manually then use this skill for subsequent additions.

## What This Skill Reads / Writes

**Reads (always)**:

- `internal/config/envspec.go` — Loader subsystem inventory (envPrefix → struct mapping).
- `internal/config/model.go` — Config subsystem inventory; existing getters for naming convention.
- `internal/config/config.go` — `buildConfig()` body, for how it copies slices and pointers and holds converted values.
- `internal/config/config_testing_fixtures.go` — the `expected*` variable block and the mock's field initialisation.
- `env/.env` (the local default), `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast` — per-environment value placement.
- `env/README.md`, `env/README.ja.md` — table format and subsystem section names.

**Writes (only with confirmation)**:

- The files listed above. Per-file edits are minimal (one insertion in the correct location each).

**Never touches**:

- Any code under `internal/` outside `config/`.
- Generated files.

## First Step: Gather the Spec

This skill **MUST call `AskUserQuestion` immediately after invocation**. Ask in batches (multiple questions per call) to collect the spec:

### Question 1: Variable name and subsystem

- Question: 「環境変数名（`{PREFIX}_{NAME}` 形式）を入力してください。例: `APP_FEATURE_X` / `DB_READ_REPLICA_HOST`」
- Free-text input. The skill then:
  1. Lists every `envPrefix:"XXX_"` of `Loader` in the live `envspec.go`.
  2. Picks the longest one the variable name starts with (`CONSUMER_QUEUE_URL` belongs to `CONSUMER_QUEUE_`). The rest of the name is the `env` tag. Follow the field type to its definition, which may be in another file of the package. Stop when it is `LOCAL_SIGN_IN_`: that group is read, checked and built in `local_signin.go` and is rejected outside local, so its variables are added by hand there, and the whole group must stay at its zero value outside local.
  3. If matched: shows "推定サブシステム: `Application` (envPrefix `APP_`)" and asks for confirmation.
  4. If not matched: surfaces the candidates and asks the user to either pick a different prefix, or stop and add a new subsystem manually first.

### Question 2: Go type and required/default

Ask the user (single AskUserQuestion with 4 options):

- Question: 「型と必須・デフォルトを選んでください」
- Options:
  - 「string, required」
  - 「string, default あり（値を後で指定）」
  - 「int / bool / duration, required（型は後で指定）」
  - 「int / bool / duration, default あり（型と値を後で指定）」

Follow up with free-text for the concrete type (`int` / `bool` / `time.Duration` / `[]string` / etc.) and default value when applicable.

### Question 3: Description

Free-text. The user provides EITHER English OR Japanese (or both). The skill auto-fills the missing side via inline translation so both READMEs stay in sync without forcing the user to write twice.

- 「説明（日本語または英語のどちらか）」 — written into the matching language's README directly
- Notes column（任意） — Secret management / 環境依存等の注記。Provided in the same language as the description; the skill translates for the other.

Resolution rules:

- If only Japanese provided → skill writes Japanese to `env/README.ja.md` row, then translates to English for `env/README.md` row.
- If only English provided → reverse direction.
- If both provided → use as-is, no translation.
- Translations are kept short and direct (single-line, technical register matching surrounding rows). If the description is non-trivial or domain-specific, surface the proposed translation in the Step 2 plan summary for user review before writing.

### Question 4: Per-environment values

Single AskUserQuestion:

- Question: 「環境別の値を指定しますか？」
- Options:
  - 「全環境同じ値（または default で OK）」
  - 「local だけ別の値を入れる」
  - 「prd だけ別の値を入れる」
  - 「環境ごとに個別指定する（追加質問）」

Based on choice, collect per-env values. For prd-specific, surface that the value is typically a placeholder commented out (`# DB_HOST` style) and ask whether to follow that convention.

### Question 5: Mock default

- Question: 「テスト用の既定値を追加しますか？」
- Options:
  - 「追加する（config_testing_fixtures.go の expected 値と mockLoader）」（推奨）
  - 「追加しない」

Do not offer a setter. A test that needs another value gives it through the edit functions of `MockConfigForTest(t, func(in *config.Loader) { ... })`, and `internal/architest` fails the build when a config type gains a `Set*` method.

## Step 1. Plan the Insertion Points

For each touch point, compute the exact insertion location by reading existing patterns:

### `envspec.go`

Find the matched subsystem's input struct (e.g., `applicationEnv`). Append the new field at the end (preserve struct field order). Field tag format:

- Required: `env:"NAME,required"`
- With default: `env:"NAME" envDefault:"value"`

Field type matches the Go type (`string` / `int` / `bool` / `time.Duration` / `[]string`).

### `model.go`

The Config sub-struct (e.g., `ApplicationConfig`) holds the whole input struct in its `env` field, so it needs no new field. The exception is a value that needs conversion, like the parsed CIDR: add a separate private field for the converted value.

Add the getter next to the existing getters of the same sub-struct: `func (a ApplicationConfig) FeatureX() T { return a.env.FeatureX }`. Name it after the input field. Use them as the formatting template (single-line or multi-line, doc comment style). A slice or pointer is returned as a copy; otherwise the caller can change the finished `Config` through it. A map is never returned, not even as a copy: return the result of a lookup, as `IsTargetStatusCode` does (`internal/architest` fails the build on a getter that returns a map).

### `config.go`

A plain value needs no change here: `buildConfig()` assigns the whole input struct. Edit it only in these cases:

- A slice, map or pointer: copy it the way the existing ones are copied (`slices.Clone`, a nil check with a new pointer). Assigning the struct shares it, so the input could still change the finished `Config`.
- A value that needs conversion: set the converted field, and clear the source field in the copied input struct.

### `config_testing_fixtures.go`

1. Append an expected value variable to the `expected*` block (`expectedApplicationFeatureX = ...`).
2. Add the field to the sub-struct literal in `mockLoader()`, using that variable. Clone it when it is a slice, map or pointer, because the variable is shared by every test.
3. Set the variable in `setEnvVarsForTesting()` with `t.Setenv`, using the same expected value. `TestNew` reads its input from there.

When Question 5 was 「追加しない」, skip only 2. `TestNew` compares the whole `Config`, so it still needs 1 and 3.

### Test updates (mandatory — coverage must not regress)

The `internal/config` package is currently 100% covered. Adding a field without updating the matching tests breaks coverage. Update three test files in lockstep with the production changes. A field that is a slice, map or pointer, or that no getter returns as is, also needs the two files below the table:

| Test file | What to update |
| --- | --- |
| `internal/config/config_test.go` | In `TestNew`, add the new field to the expected `Config{...}` literal, in the `env` of the matching sub-struct, using the `expected*` variable defined in `config_testing_fixtures.go`. For a value that needs conversion, expect the converted field instead and leave the source field empty. |
| `internal/config/model_test.go` | Add a new `Test<SubStruct>_<Field>` function — one per getter, strictly 1:1, following the sibling functions (`t.Parallel()` at every level, `正常系` group, `MockConfigForTest(t).<sub>`, `assert.Equal(t, expected<...>, sub.<Field>())`). Do NOT bundle it into an existing test. |
| `internal/config/config_testing_fixtures_test.go` | Add the new field to the expected literals of `TestMockConfigForTest` (`Config{...}`) and `Test_mockLoader` (`Loader{...}`), and one assertion to `Test_setEnvVarsForTesting`. For a value that needs conversion, `TestMockConfigForTest` expects the converted field with the source field empty, and `Test_mockLoader` expects the input value. |

- `internal/config/loader_test.go`: `TestEnvTypeReferenceFields` lists every input field that is a slice, map or pointer, so add a new one there once it is copied. `TestGetterReadsItsOwnField` pairs a getter with the input field of the same name. When the names differ, add the pair to `renamedGetters`; when no getter returns the field as is, add the field to the list of unread fields. A field of a kind that `fillDistinct` does not handle yet, such as a map, also needs a branch there.
- `internal/config/config_independence_test.go`: for a slice, map or pointer, check that changing the input or a returned value does not reach the finished `Config`.

Opting out of the mock default in Question 5 does not drop the tests. `internal/architest` fails when a getter has no test of its own, so give the value through the edit function (`MockConfigForTest(t, func(in *Loader) { in.App.FeatureX = ... })`) in the getter test, and leave out only the expected literals of `TestMockConfigForTest` and `Test_mockLoader`. For a getter that returns a copy, also test that changing the returned value does not change what the next call returns.

### env files

For each of `env/.env` (the local default), `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast`:

- Locate the section comment (e.g., `# Application`).
- Append the new var line under the matching section, preserving alignment. A variable with a code default goes only into the env files that override it (`env/README.md`).
- For prd, default to the commented placeholder convention (`# APP_FEATURE_X`) unless the user supplied an explicit prd value.

### `env/README.md` and `README.ja.md`

In the matching subsystem table (e.g., `### Application`), append a row:

```text
|APP_FEATURE_X|<description>|<type>|<example>|<notes>|
```

The Japanese README gets the Japanese description and notes.

## Step 2. Show the Plan and Confirm

Display the full set of proposed changes as a Japanese summary:

```text
追加する環境変数: APP_FEATURE_X
  サブシステム: Application (envPrefix "APP_")
  型: bool
  required / default: required
  英語説明: Enable experimental X feature
  日本語説明: 試験的な機能 X を有効化
  notes (en): 開発環境のみ true 推奨
  per-env 値: local=true / ci=true / dev=false / stg=false / prd=false
  テストヘルパー: mock のみ

修正対象:
  - internal/config/envspec.go (applicationEnv 構造体に 1 行追加)
  - internal/config/model.go (ApplicationConfig の getter を 1 つ追加)
  - internal/config/config.go (変更なし。スライス・map・ポインタの複製か、値の変換が要るときだけ buildConfig() に追加)
  - internal/config/config_testing_fixtures.go (expected 値 + setEnvVarsForTesting に 1 行ずつ追加。既定値を追加するなら mockLoader にも)
  - internal/config/config_test.go (TestNew 期待値構造体に 1 行追加)
  - internal/config/model_test.go (Test<SubStruct>_<Field> を 1 つ追加)
  - internal/config/config_testing_fixtures_test.go (Test_setEnvVarsForTesting に 1 行追加。既定値を追加するなら TestMockConfigForTest・Test_mockLoader の期待値にも)
  - env/.env, .env.ci, .env.dev, .env.stg, .env.prd, .env.dast (各 1 行追加。default ありなら、上書きするファイルだけ)
  - env/README.md, env/README.ja.md (Application 表に行追加)

説明の補完:
  - 入力: 日本語のみ供与
  - 英語訳（自動生成、レビュー対象）: "Enable the experimental X feature"
```

Confirm with `AskUserQuestion`:

- Question: 「以上の内容で適用しますか？」
- Options: 「適用する」 / 「修正したい箇所を指摘する」 / 「キャンセル」

## Step 3. Apply Changes

For each file, use the `Edit` tool with exact anchor strings derived from the read context (the last existing field in the target struct / section). Stage changes in this order:

1. `envspec.go`
2. `model.go` (getter; a separate field only for a converted value)
3. `config.go` (only for a copy or a conversion)
4. `config_testing_fixtures.go` (expected value variable + `setEnvVarsForTesting()`; the `mockLoader()` literal only when the mock default is added)
5. `config_test.go` (TestNew literal — coverage maintenance)
6. `model_test.go` (getter ごとの `Test<SubStruct>_<Field>` — coverage maintenance)
7. `config_testing_fixtures_test.go` (Test_setEnvVarsForTesting; the TestMockConfigForTest and Test_mockLoader literals only when the mock default is added — coverage maintenance), then `loader_test.go` and `config_independence_test.go` when Step 1 calls for them
8. env files (one Edit per file: `env/.env` (the local default), `.env.ci`, `.env.dev`, `.env.stg`, `.env.prd`, `.env.dast`)
9. `env/README.md` then `env/README.ja.md`

After each file edit, verify the edit landed (the `Edit` tool reports success or failure — if any fails, stop and report).

## Step 4. Verify

Do not run tests or lint as a step of this skill: `AGENTS.md`, *Recommended Commands*, says when to run them locally. Formatting is left to `/commit` and CI. CI decides whether the tests pass and measures what they cover.

Do confirm that what you wrote compiles, once, over the packages you touched. `go vet` also type-checks the test files. If either command fails, fix it before going on. If you cannot fix it within this skill's scope, report it and stop, without rolling back:

```bash
go build ./path/to/pkg/...
go vet ./path/to/pkg/...
```

If a test you ran locally fails, surface the failure and stop. Do NOT roll back the edits; the user decides whether to fix forward.

### Coverage check

`internal/config` is expected to stay at 100.0% coverage. CI measures it; read the edits to make sure nothing new is left without a test:

1. Every new code path has a test (typically the new getter, and the `buildConfig()` line when there is one).
2. The Step-3 test updates (`config_test.go`, `model_test.go`, `config_testing_fixtures_test.go`) include the new field, except the literals that Question 5 leaves out.
3. If any was missed, add it.

Do NOT mark the skill complete with an untested new path, whatever the answer to Question 5 was.

## Step 5. Closing

- Print a 1-line summary: `<VAR_NAME> を追加。<N> ファイル更新。コンパイルは確かめました。テストと lint は手元で走らせていません。合否と coverage は CI で確かめます。` If you did run some of them locally, replace the second part with the scope you ran and its result.
- The skill does NOT commit. Use `/commit` after reviewing.
- If the user also wants the corresponding documentation in `internal/config/README.md` to be refreshed (rare — `internal/config/README.md` describes the package, not individual vars), recommend `/sync-readme`.

## AI Modification Scope

Per the "Exception: Skill Execution" clause in `CLAUDE.md` / `AGENTS.md`, the AI modification scope is relaxed during this skill's run, scoped to:

- The files listed above (or the subset the user confirmed).

Remains protected:

- All other code outside `internal/config/`.
- Generated files.

## Constraints

- ❌ Hardcode the subsystem list — always derive from live `envspec.go`
- ❌ Add a `Set*` method to a config type, for tests or otherwise
- ❌ Modify env files outside the listed 6 set
- ❌ Skip the spec-confirmation `AskUserQuestion`
- ❌ Apply changes without showing the full plan first
- ❌ Touch code unrelated to the new var
- ✅ Japanese user-facing output
- ✅ Preserve formatting in env files (column alignment, comment style)
- ✅ Preserve formatting in README tables (column count and order)
- ✅ Leave tests and lint to CI, and say so in the summary
- ✅ Surface any verification failure; do not auto-rollback

## Checklist

Before reporting completion, confirm:

- [ ] Variable name + subsystem confirmed via `AskUserQuestion`
- [ ] Go type and required/default confirmed
- [ ] Description provided in either English or Japanese; the missing side was auto-translated and surfaced in the Step-2 plan for review
- [ ] Per-environment values resolved (single default or per-env override)
- [ ] Mock-helper scope confirmed
- [ ] Full plan was displayed and the user approved it
- [ ] `envspec.go` and `model.go` (getter) each updated in the matching subsystem; `config.go` updated when the field needs a copy or a conversion
- [ ] `config_testing_fixtures.go` updated (`mockLoader()` only when Question 5 was 「追加する」)
- [ ] `config_test.go`, `model_test.go`, `config_testing_fixtures_test.go` each updated to cover the new field; `loader_test.go` and `config_independence_test.go` updated when Step 1 calls for them
- [ ] All 6 env files updated with the new var under the matching subsystem comment (with a code default, only the files that override it)
- [ ] `env/README.md` and `env/README.ja.md` updated with a new table row
- [ ] No `Set*` method was added to a config type
- [ ] `go build` and `go vet` passed over the touched packages
- [ ] Tests and lint not run as a step; the final summary says what was not run locally
- [ ] Every new code path in `internal/config` has a test
- [ ] No commits / pushes were performed
- [ ] Final summary is in Japanese
