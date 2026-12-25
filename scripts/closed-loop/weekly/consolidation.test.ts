import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderIntegrationBody } from "../integration";
import { IMPROVEMENT_SECTION, renderBody, renderObservation } from "../issue";
import { consolidationStatus, runConsolidation } from "./consolidation";

const repository = "https://github.com/example/feedback";
const concerns = [
  { title: "タイムアウト", body: "上限を確認する", sources: [7] },
  { title: "進捗表示", body: "処理状況を表示する", sources: [7] },
];

function fakeGitHub() {
  const issues: { number: number; title: string; body: string }[] = [];
  const source = { closed: false, comments: [] as string[] };
  const github = {
    listDestinations: vi.fn(() => issues),
    createDestination: vi.fn((title: string, body: string) => {
      const number = 100 + issues.length;
      issues.push({ number, title, body });
      return number;
    }),
    readSource: vi.fn((_issue: number) => source),
    commentSource: vi.fn((_issue: number, body: string) => { source.comments.push(body); }),
    closeSource: vi.fn((_issue: number) => { source.closed = true; }),
  };
  return { issues, source, github };
}

let directory: string;
beforeEach(() => { directory = mkdtempSync(path.join(os.tmpdir(), "closed-loop-test-")); });
afterEach(() => { rmSync(directory, { recursive: true, force: true }); });

const claudeInput = () => path.join(directory, "claude-input");
const ghCalls = () => readFileSync(path.join(directory, "gh-calls"), "utf8").trim().split("\n");

function weeklyCommand(args: string[], destinations?: object[][], feedback: object[][] | "failed" = [[]],
  origin = "https://github.com/example/feedback.git") {
  const calls = path.join(directory, "gh-calls");
  const feedbackFile = path.join(directory, "feedback.json");
  writeFileSync(feedbackFile, JSON.stringify(feedback === "failed" ? [[]] : feedback));
  writeFileSync(path.join(directory, "gh"), `#!/bin/sh
printf '%s %s\\n' "$1" "$2" >> "$FAKE_GH_CALLS"
case "$1 $2" in
  'repo view') test "$3" = 'github.com/example/feedback' && printf '%s\\n' '{"url":"https://github.com/example/feedback"}' ;;
  'api --hostname')
    test "$3 $4 $5" = 'github.com --paginate --slurp' || exit 1
    case "$6" in
      'repos/example/feedback/issues?state=all&labels=feedback&sort=created&direction=asc&per_page=100')
        cat "$FAKE_GH_FEEDBACK"
        if [ "$FAKE_GH_FAILED" = yes ]; then echo 'page failed' >&2; exit 1; fi
        ;;
      *) test -n "$FAKE_GH_DESTINATIONS" && printf '%s\\n' "$FAKE_GH_DESTINATIONS" ;;
    esac
    ;;
  'issue view') test "$3 $4 $5" = '--repo github.com/example/feedback 7' && printf '%s\\n' '{"state":"OPEN","comments":[]}' ;;
  'issue comment') test "$3 $4 $5 $6" = '--repo github.com/example/feedback 7 --body' ;;
  'issue close') test "$3 $4 $5 $6 $7" = '--repo github.com/example/feedback 7 --reason duplicate' ;;
  *) exit 1 ;;
esac
`, { mode: 0o700 });
  writeFileSync(path.join(directory, "git"), `#!/bin/sh
test "$(pwd -P)" = "$FAKE_REPO_ROOT" || exit 1
case "$*" in
  'rev-parse --path-format=absolute --git-common-dir') printf '%s\\n' "$FAKE_GIT_DIR" ;;
  'remote get-url origin') test -n "$FAKE_GIT_ORIGIN" && printf '%s\\n' "$FAKE_GIT_ORIGIN" ;;
  *) exit 1 ;;
esac
`, { mode: 0o700 });
  writeFileSync(path.join(directory, "claude"), `#!/bin/sh
cat > "$FAKE_CLAUDE_INPUT"
exit 1
`, { mode: 0o700 });
  const entry = fileURLToPath(new URL("./index.ts", import.meta.url));
  const output = execFileSync(process.execPath, ["--import", import.meta.resolve("tsx"), entry, ...args], {
    cwd: directory,
    encoding: "utf8",
    env: {
      ...process.env,
      PATH: `${directory}${path.delimiter}${process.env.PATH ?? ""}`,
      FAKE_GH_CALLS: calls,
      FAKE_GH_DESTINATIONS: JSON.stringify(destinations ?? []),
      FAKE_GH_FEEDBACK: feedbackFile,
      FAKE_GH_FAILED: feedback === "failed" ? "yes" : "no",
      FAKE_GIT_DIR: directory,
      FAKE_GIT_ORIGIN: origin,
      FAKE_REPO_ROOT: realpathSync(fileURLToPath(new URL("../../..", import.meta.url))),
      FAKE_CLAUDE_INPUT: claudeInput(),
    },
  });
  return { output, calls: ghCalls() };
}

describe("runConsolidation", () => {
  describe("正常系", () => {
    it("週次一覧に失敗しても保存計画から CLI の統合を再開する", () => {
      const { issues, github } = fakeGitHub();
      github.createDestination.mockImplementationOnce((title, body) => {
        issues.push({ number: 100, title, body });
        throw new Error("応答が失われた");
      });
      const planDirectory = path.join(directory, "gbp-closed-loop");
      runConsolidation(planDirectory, repository, github, () => [concerns[0]]);

      const { output, calls } = weeklyCommand(["--consolidate"], [[], issues]);

      expect(output).toContain("元 Issue #7: クローズ済み");
      expect(calls).toEqual(["repo view", "api --hostname", "issue view", "issue comment", "issue close"]);
    });

    it("すべての統合先を参照するコメントの後で元 Issue を閉じる", () => {
      const { source, github } = fakeGitHub();

      const result = runConsolidation(directory, repository, github, () => concerns);

      expect(result.blocked).toEqual([]);
      expect(source.comments).toHaveLength(1);
      expect(source.comments[0]).toContain("#100");
      expect(source.comments[0]).toContain("#101");
      expect(github.commentSource.mock.invocationCallOrder[0]).toBeLessThan(github.closeSource.mock.invocationCallOrder[0]);
      expect(source.closed).toBe(true);
    });

    it("作成直後に応答を失った統合先を再利用し、残りの統合先が揃うまで元 Issue は閉じない", () => {
      const { issues, source, github } = fakeGitHub();
      github.createDestination.mockImplementationOnce((title, body) => {
        issues.push({ number: 100, title, body });
        throw new Error("応答が失われた");
      });
      const makeConcerns = vi.fn(() => concerns);

      const interrupted = runConsolidation(directory, repository, github, makeConcerns);
      expect(interrupted.blocked).toHaveLength(1);
      expect(github.commentSource).not.toHaveBeenCalled();
      expect(source.closed).toBe(false);

      const resumed = runConsolidation(directory, repository, github, makeConcerns);
      expect(resumed.blocked).toEqual([]);
      expect(makeConcerns).toHaveBeenCalledTimes(1);
      expect(github.createDestination).toHaveBeenCalledTimes(2);
      expect(source.comments[0]).toContain("#100");
      expect(source.comments[0]).toContain("#101");
      expect(source.closed).toBe(true);
    });

    it("参照コメントの応答を失ったときは既存のコメントを確認してから閉じる", () => {
      const { source, github } = fakeGitHub();
      github.commentSource.mockImplementationOnce((_issue, body) => {
        source.comments.push(body);
        throw new Error("応答が失われた");
      });
      const makeConcerns = vi.fn(() => concerns);

      expect(runConsolidation(directory, repository, github, makeConcerns).blocked).toHaveLength(1);
      expect(source.closed).toBe(false);
      expect(runConsolidation(directory, repository, github, makeConcerns).blocked).toEqual([]);
      expect(github.commentSource).toHaveBeenCalledTimes(1);
      expect(github.closeSource).toHaveBeenCalledTimes(1);
      expect(makeConcerns).toHaveBeenCalledTimes(1);
    });

    it("クローズの応答を失ってもリモートで完了を確認できればクローズし直さない", () => {
      const { source, github } = fakeGitHub();
      github.closeSource.mockImplementationOnce(() => {
        source.closed = true;
        throw new Error("応答が失われた");
      });

      expect(runConsolidation(directory, repository, github, () => concerns).blocked).toHaveLength(1);
      expect(runConsolidation(directory, repository, github, () => concerns).blocked).toEqual([]);
      expect(github.closeSource).toHaveBeenCalledTimes(1);
      expect(source.closed).toBe(true);
    });

    it("中断時点で未作成の統合先と作成結果が未確定の統合先を区別する", () => {
      const { issues, github } = fakeGitHub();
      github.createDestination.mockImplementationOnce((title, body) => {
        const status = consolidationStatus(directory, repository).join("\n");
        expect(status).toContain("統合先 1: 作成結果未確定");
        expect(status).toContain("統合先 2: 未作成");
        issues.push({ number: 100, title, body });
        return 100;
      });

      expect(runConsolidation(directory, repository, github, () => concerns).blocked).toEqual([]);
    });

    it("一部の元 Issue が完了済みなら再開時は残りだけを処理する", () => {
      const { issues, github } = fakeGitHub();
      const sources = new Map([
        [7, { closed: false, comments: [] as string[] }],
        [8, { closed: false, comments: [] as string[] }],
      ]);
      github.readSource.mockImplementation((issue) => sources.get(issue)!);
      github.commentSource.mockImplementation((issue, body) => { sources.get(issue)!.comments.push(body); });
      github.closeSource.mockImplementation((issue) => { sources.get(issue)!.closed = true; });
      github.createDestination.mockImplementation((title, body) => {
        const number = 100 + issues.length;
        issues.push({ number, title, body });
        if (number === 101) throw new Error("応答が失われた");
        return number;
      });
      const makeConcerns = () => [concerns[0], { ...concerns[1], sources: [8] }];

      expect(runConsolidation(directory, repository, github, makeConcerns).blocked).toHaveLength(1);
      expect(github.closeSource.mock.calls).toEqual([[7]]);
      expect(runConsolidation(directory, repository, github, makeConcerns).blocked).toEqual([]);
      expect(github.closeSource.mock.calls).toEqual([[7], [8]]);
    });

    it("作成結果が未確定の統合先が複数あるときも一覧を一度だけ照合する", () => {
      const { github, issues, source } = fakeGitHub();
      github.createDestination.mockImplementation((title, body) => {
        issues.push({ number: 100 + issues.length, title, body });
        throw new Error("応答が失われた");
      });

      expect(runConsolidation(directory, repository, github, () => concerns).blocked).toHaveLength(2);
      github.listDestinations.mockClear();
      expect(runConsolidation(directory, repository, github, () => concerns).blocked).toEqual([]);
      expect(github.listDestinations).toHaveBeenCalledTimes(1);
      expect(github.createDestination).toHaveBeenCalledTimes(2);
      expect(source.comments[0]).toContain("#100 #101");
    });

    it("前の計画が完了済みなら無関係な元 Issue から新しい計画を開始する", () => {
      const { github, source } = fakeGitHub();
      expect(runConsolidation(directory, repository, github, () => [concerns[0]]).blocked).toEqual([]);
      source.closed = false;
      source.comments = [];
      const next = { ...concerns[1], sources: [8] };

      expect(runConsolidation(directory, repository, github, () => [next]).blocked).toEqual([]);
      expect(github.closeSource.mock.calls).toEqual([[7], [8]]);
      expect(github.createDestination).toHaveBeenCalledTimes(2);
    });
  });

  describe("異常系", () => {
    it.each(["重複", "参照先欠落"])("参照コメントが %s のときはクローズしない", (scenario) => {
      const { source, github } = fakeGitHub();
      github.commentSource.mockImplementationOnce((_issue, body) => {
        if (scenario === "重複") source.comments.push(body, body);
        else source.comments.push(body.split("\n", 1)[0]);
        throw new Error("応答が失われた");
      });

      runConsolidation(directory, repository, github, () => concerns);
      const resumed = runConsolidation(directory, repository, github, () => concerns);

      expect(resumed.blocked[0]).toContain("参照コメントを一意に確認できません");
      expect(github.commentSource).toHaveBeenCalledTimes(1);
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it.each(["件名", "本文"])("統合先の %s が予定と違えば元 Issue を閉じない", (field) => {
      const { issues, github } = fakeGitHub();
      github.createDestination.mockImplementationOnce((title, body) => {
        issues.push({
          number: 100,
          title: field === "件名" ? "別件" : title,
          body: field === "本文" ? body.split("\n", 1)[0] : body,
        });
        throw new Error("応答が失われた");
      });

      runConsolidation(directory, repository, github, () => [concerns[0]]);
      const resumed = runConsolidation(directory, repository, github, () => [concerns[0]]);

      expect(resumed.blocked[0]).toContain("件名・本文と一致しません");
      expect(github.createDestination).toHaveBeenCalledTimes(1);
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it.each([0, 2])("マーカーの照合が %i 件なら作り直さず元 Issue も閉じない", (matches) => {
      const { issues, github } = fakeGitHub();
      github.createDestination.mockImplementationOnce((title, body) => {
        for (let i = 0; i < matches; i++) issues.push({ number: 200 + i, title, body });
        throw new Error("作成結果を確認できない");
      });

      runConsolidation(directory, repository, github, () => concerns);
      const resumed = runConsolidation(directory, repository, github, () => concerns);

      expect(resumed.blocked[0]).toContain(`照合 ${matches} 件`);
      expect(github.createDestination).toHaveBeenCalledTimes(2);
      expect(github.commentSource).not.toHaveBeenCalled();
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it("応答を失った参照コメントが見つからない場合は投稿もクローズも再送しない", () => {
      const { source, github } = fakeGitHub();
      github.commentSource.mockImplementationOnce((_issue, body) => {
        source.comments.push(`別のコメント\n${body}`);
        throw new Error("コメント結果を確認できない");
      });

      runConsolidation(directory, repository, github, () => concerns);
      const resumed = runConsolidation(directory, repository, github, () => concerns);

      expect(resumed.blocked[0]).toContain("参照コメントを確認できません");
      expect(github.commentSource).toHaveBeenCalledTimes(1);
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it("外部で閉じた元 Issue に参照コメントがなければ完了扱いにしない", () => {
      const { source, github } = fakeGitHub();
      source.closed = true;

      const result = runConsolidation(directory, repository, github, () => concerns);

      expect(result.blocked[0]).toContain("クローズ済みですが参照コメントを確認できません");
      expect(github.commentSource).not.toHaveBeenCalled();
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it("計画を保存できなくなった場合は後続の統合先を作らない", () => {
      const { github } = fakeGitHub();
      const plan = path.join(directory, "consolidation-v1.json");
      github.createDestination.mockImplementationOnce(() => {
        renameSync(plan, `${plan}.backup`);
        mkdirSync(plan);
        return 100;
      });

      expect(() => runConsolidation(directory, repository, github, () => concerns)).toThrow("統合計画を保存できません");
      expect(github.createDestination).toHaveBeenCalledTimes(1);
      expect(github.commentSource).not.toHaveBeenCalled();
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it("参照コメント後の保存が失敗したときはクローズしない", () => {
      const { github } = fakeGitHub();
      const plan = path.join(directory, "consolidation-v1.json");
      github.commentSource.mockImplementationOnce(() => {
        renameSync(plan, `${plan}.backup`);
        mkdirSync(plan);
      });

      expect(() => runConsolidation(directory, repository, github, () => concerns)).toThrow("統合計画を保存できません");
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it("クローズの応答を失って元 Issue が開いている場合は自動で再送しない", () => {
      const { github } = fakeGitHub();
      github.closeSource.mockImplementationOnce(() => { throw new Error("クローズ結果を確認できない"); });

      runConsolidation(directory, repository, github, () => concerns);
      const resumed = runConsolidation(directory, repository, github, () => concerns);

      expect(resumed.blocked[0]).toContain("クローズ結果を確認できません");
      expect(github.closeSource).toHaveBeenCalledTimes(1);
    });

    it("同じ元 Issue を参照する旧形式の統合先があるときは要確認にする", () => {
      const { issues, github } = fakeGitHub();
      issues.push({ number: 99, title: concerns[0].title, body: renderIntegrationBody(concerns[0]) });

      expect(runConsolidation(directory, repository, github, () => concerns).blocked[0]).toContain("#99");
      expect(github.createDestination).not.toHaveBeenCalled();
      expect(github.closeSource).not.toHaveBeenCalled();
    });

    it("同じ保存先での並行実行を拒否する", () => {
      const { github } = fakeGitHub();
      const competingPlan = vi.fn(() => concerns);

      runConsolidation(directory, repository, github, () => {
        expect(() => runConsolidation(directory, repository, github, competingPlan)).toThrow("ロック");
        return [];
      });

      expect(competingPlan).not.toHaveBeenCalled();
      expect(github.createDestination).not.toHaveBeenCalled();
      expect(readdirSync(directory)).toEqual([]);
    });

    it("別リポジトリで保存済みの計画を実行できない", () => {
      const { github } = fakeGitHub();
      runConsolidation(directory, repository, github, () => concerns);
      const makeConcerns = vi.fn(() => concerns);

      expect(() => runConsolidation(directory, repository + "-other", github, makeConcerns)).toThrow("一致しません");
      expect(makeConcerns).not.toHaveBeenCalled();
      expect(github.createDestination).toHaveBeenCalledTimes(2);
    });

    it.each([{ numbers: [] }, { numbers: [7, 7] }, { numbers: [7, 9] }])(
      "保存した元 Issue の一覧が壊れていれば GitHub へ書き込まない ($numbers)", ({ numbers }) => {
        const { github } = fakeGitHub();
        runConsolidation(directory, repository, github, () => [{ ...concerns[0], sources: [7, 8] }]);
        const file = path.join(directory, "consolidation-v1.json");
        const plan = JSON.parse(readFileSync(file, "utf8"));
        plan.sources = numbers.map((issue) => ({ ...plan.sources[0], issue }));
        writeFileSync(file, JSON.stringify(plan));
        github.createDestination.mockClear();
        github.commentSource.mockClear();
        github.closeSource.mockClear();

        expect(() => runConsolidation(directory, repository, github, () => concerns)).toThrow();
        expect(github.createDestination).not.toHaveBeenCalled();
        expect(github.commentSource).not.toHaveBeenCalled();
        expect(github.closeSource).not.toHaveBeenCalled();
      },
    );
  });
});

describe("consolidationStatus", () => {
  describe("正常系", () => {
    it("統合先待ちと参照コメント待ちを元 Issue ごとに区別する", () => {
      const { issues, github } = fakeGitHub();
      github.createDestination.mockImplementationOnce(() => { throw new Error("応答が失われた"); });
      github.readSource.mockImplementationOnce(() => { throw new Error("元 Issue を読み取れない"); });
      runConsolidation(directory, repository, github, () => [concerns[0], { ...concerns[1], sources: [8] }]);

      const status = consolidationStatus(directory, repository).join("\n");

      expect(issues).toHaveLength(1);
      expect(status).toContain("元 Issue #7: 統合先待ち");
      expect(status).toContain("元 Issue #8: 参照コメント待ち");
    });

    it("計画が無くてもファイルを作成しない", () => {
      expect(consolidationStatus(directory, repository)).toEqual(["統合: 保存済みの計画がありません"]);
      expect(readdirSync(directory)).toEqual([]);
    });

    it.each(["4567", ""])("中断したロックの保存先と PID を表示しロックは保持する (%j)", (pid) => {
      const file = path.join(directory, "consolidation.lock");
      writeFileSync(file, `${pid}\n`);
      const { github } = fakeGitHub();

      expect(consolidationStatus(directory, repository).join("\n")).toContain(`${file} (PID ${pid || "不明"})`);
      expect(() => runConsolidation(directory, repository, github, () => concerns)).toThrow("ロック");
      expect(readdirSync(directory)).toEqual(["consolidation.lock"]);
      expect(github.listDestinations).not.toHaveBeenCalled();
    });

    it("通常の週次集計は Issue 一覧だけを参照する", () => {
      const { output, calls } = weeklyCommand([]);

      expect(output).toContain("Feedback Issue 0 件");
      expect(calls).toEqual(["repo view", "api --hostname", "api --hostname"]);
    });

    it("統合先の完了日を使い、再開中と重複クローズを着地から除く", () => {
      const feedback = [[7, 8].map((number) => ({
        number,
        title: "feedback",
        body: renderObservation({ windowId: "w" + number, client: "claude", phases: [] }),
        created_at: number === 7 ? "2026-01-01T00:00:00Z" : "2026-01-20T00:00:00Z",
        closed_at: number === 7 ? "2026-01-02T00:00:00Z" : null,
        state_reason: number === 7 ? "duplicate" : null,
        labels: [{ name: "feedback/skill" }],
      }))];
      const destination = {
        number: 100,
        body: renderIntegrationBody(concerns[0]),
        state: "closed",
        state_reason: "completed",
        created_at: "2026-01-02T00:00:00Z",
        closed_at: "2026-01-05T00:00:00Z",
        labels: [{ name: "feedback/skill" }],
      };
      const { output, calls } = weeklyCommand(["--json", "--from", "2026-01-19", "--to", "2026-01-25"], [
        [destination, { ...destination, number: 101, state: "open", closed_at: "2026-01-12T00:00:00Z" }],
        [{ ...destination, number: 102, state_reason: "duplicate", closed_at: "2026-01-13T00:00:00Z" }],
      ], feedback);
      expect(JSON.parse(output)).toMatchObject({
        issues: 1,
        reevaluations: [{ key: "skill", landedIssue: 100, recurred: [8], due: true }],
      });
      expect(calls).toEqual(["repo view", "api --hostname", "api --hostname"]);
    });

    it("201件目を含む全ページを集計し、範囲外と PR を混ぜない", () => {
      const args = ["--from", "2026-09-01", "--to", "2026-09-01", "--json"];
      const body = renderObservation({ windowId: "weekly-fixture", client: "claude", phases: [] });
      const issue = (number: number, created_at = "2026-08-31T15:00:00Z") => ({
        number, title: "feedback", body, created_at, closed_at: null, state_reason: null,
        labels: [{ name: "feedback/skill" }],
      });
      const rows = Array.from({ length: 201 }, (_, index) => issue(index + 1));
      const pages = [
        rows.slice(0, 100),
        rows.slice(100, 200),
        [issue(201), issue(202, "2026-09-01T15:00:00Z"), { ...issue(203), pull_request: {} }],
      ];
      const { output } = weeklyCommand(args, undefined, pages);
      const report = JSON.parse(output) as { issues: number; clusters: { issues: number[] }[] };
      expect(report.issues).toBe(201);
      expect(report.clusters[0]?.issues).toContain(201);
    });

    it("ページの取得に失敗した場合は正常な集計を返さない", () => {
      expect(() => weeklyCommand(["--json"], undefined, "failed")).toThrow("page failed");
    });

    it("統合は201件目の開いた Issue も材料にする", () => {
      const issue = (number: number, closed_at: string | null) => ({
        number, title: "feedback", closed_at, created_at: "2026-01-01T00:00:00Z", state_reason: null, labels: [],
        body: renderBody({ windowId: `w${number}`, client: "claude", phases: [] }, { [IMPROVEMENT_SECTION]: "手順を直す" }),
      });
      const rows = Array.from({ length: 200 }, (_, index) => issue(index + 1, "2026-01-02T00:00:00Z"));

      expect(() => weeklyCommand(["--consolidate"], [[]], [rows.slice(0, 100), rows.slice(100), [issue(201, null)]])).toThrow();

      expect(readFileSync(claudeInput(), "utf8").match(/^## Feedback #\d+$/gm)).toEqual(["## Feedback #201"]);
    });

    it("統合の材料を読み切れなければモデルにも書き込みにも進まない", () => {
      expect(() => weeklyCommand(["--consolidate"], [[]], "failed")).toThrow("page failed");

      expect(readdirSync(directory)).not.toContain("claude-input");
      expect(ghCalls().filter((call) => call.startsWith("issue "))).toEqual([]);
    });

    it.each(["", "git@github-work:example/feedback.git"])("origin から宛先を決められなければ統合も集計も始めない (%j)", (origin) => {
      for (const args of [["--consolidate"], []]) {
        expect(() => weeklyCommand(args, [[]], [[]], origin)).toThrow("origin");
      }

      expect(readdirSync(directory)).not.toContain("gh-calls");
    });

    it("ステータス表示は統合の指定が併記されても保存計画を作らない", () => {
      const { output, calls } = weeklyCommand(["--consolidation-status", "--consolidate"]);

      expect(output).toContain("保存済みの計画がありません");
      expect(calls).toEqual(["repo view"]);
      expect(readdirSync(directory)).not.toContain("gbp-closed-loop");
    });
  });

  describe("異常系", () => {
    it("計画ファイルを読み取れない場合は未保存と表示しない", () => {
      mkdirSync(path.join(directory, "consolidation-v1.json"));

      expect(() => consolidationStatus(directory, repository)).toThrow();
    });
  });
});
