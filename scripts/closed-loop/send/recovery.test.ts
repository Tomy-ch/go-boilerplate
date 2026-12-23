import { describe, expect, it } from "vitest";
import { renderBody, renderObservation } from "../issue";
import { createdIssue, indexCandidates, matchCandidate, parseAttempt, parseCandidates, parseRepository } from "./recovery";

const repository = parseRepository('{"url":"https://example.invalid/team/gbp"}');
const observation = { windowId: "w1", client: "claude", branch: "feature/original", parentIssue: 4, phases: [] };
const body = renderObservation(observation);
const title = "[feedback] feature/original (w1)";
const normal = { number: 23, title, body, labels: [{ name: "feedback" }] };

function lookup(...rows: unknown[]) {
  return indexCandidates(parseCandidates(JSON.stringify([[], rows])));
}

describe("送出先・索引復旧", () => {
  it("リポジトリを構造化し、有効な作成応答の番号だけを使う", () => {
    expect(repository).toEqual({ origin: "https://example.invalid", host: "example.invalid", slug: "team/gbp" });
    const url = "https://example.invalid/team/gbp/issues/";
    expect(createdIssue(url + "23", repository, new Set())).toBe(23);
    for (const invalid of [url + "0", url + "9007199254740992", url + "23/extra", url + "24?q=1",
      "https://other.invalid/team/gbp/issues/23", "https://example.invalid/team/other/issues/23"]) {
      expect(createdIssue(invalid, repository, new Set())).toBeUndefined();
    }
    expect(createdIssue(url + "23", repository, new Set([23]))).toBeUndefined();
  });

  it.each([
    "null", "{}", '{"url":5}', '{"url":"http://example.invalid/team/gbp"}',
    '{"url":"https://a@example.invalid/team/gbp"}', '{"url":"https://a:b@example.invalid/team/gbp"}',
    '{"url":"https://example.invalid/team/gbp?t=2"}', '{"url":"https://example.invalid/team/gbp#i"}',
    '{"url":"https://example.invalid/team/gbp/issues"}',
  ])("不正な送出先を拒否する %s", (output) => {
    expect(() => parseRepository(output)).toThrow(/送出先/);
  });

  it("試行の窓 ID と関連先を検証する", () => {
    const attempt = { windowId: "w1", repository: "https://example.invalid/team/gbp" };
    expect(parseAttempt(JSON.stringify(attempt), "w1")).toEqual(attempt);
    for (const [raw, id] of [
      ["null", "w1"],
      [JSON.stringify(attempt), "../w1"],
      [JSON.stringify(attempt), "w2"],
      ['{"windowId":"w1","repository":7}', "w1"],
      [JSON.stringify({ ...attempt, extra: 1 }), "w1"],
    ]) expect(() => parseAttempt(raw, id)).toThrow(/試行記録/);
  });

  it("ページをまたぎ閉じた Issue と旧形式を採用し、PR と別窓を除外する", () => {
    const indexed = lookup({ ...normal, number: 5, pull_request: {} },
      { ...normal, state: "closed", body: renderBody(observation).replaceAll("\n", "\r\n"), labels: [] },
      { number: 6, title: "無関係", body: null, labels: [] });
    expect(matchCandidate(indexed, "w1", new Set())).toEqual({
      kind: "found", number: 23, branch: "feature/original", parentIssue: 4,
    });
    expect(matchCandidate(indexed, "w1", new Set([23]))).toEqual({ kind: "conflict" });
    expect(matchCandidate(indexed, "w2", new Set())).toEqual({ kind: "absent" });
    expect(matchCandidate(lookup({ ...normal, title: "改題" }), "w1", new Set())).toMatchObject({ kind: "found" });
  });

  it.each([
    [normal, { ...normal, number: 24 }],
    [{ ...normal, title: "通常 Issue", labels: [] }],
    [{ ...normal, title: "[feedback] other (w2)" }],
    [{ ...normal, body: null }],
    [{ ...normal, title: "改題", body: body.slice(0, -3) }],
    [{ ...normal, body: body + "\n" + body }],
    [{ ...normal, body: body.replace("client:", "window_id: w1\nclient:") }],
    [{ ...normal, body: body.replace("parent_issue: 4", "parent_issue: 1.5") }],
    [{ ...normal, body: body.replace("client: claude\n", "") }],
    [{ ...normal, body: body.replace("window_id: w1", "window_id: invalid_id!") }],
    [normal, { ...normal, number: 24, body: "破損" }],
  ].map((rows) => ({ rows })))("不確かな候補全体を保留する ($rows)", ({ rows }) => {
    expect(matchCandidate(lookup(...rows), "w1", new Set())).toEqual({ kind: "conflict" });
  });

  it.each([
    "null", "[]", "[{}]", "[[null]]", "[[{}]]",
    ...[
      { ...normal, title: null }, { ...normal, body: 0 }, { ...normal, body: undefined },
      { ...normal, labels: null }, { ...normal, labels: [null] }, { ...normal, labels: [{ name: 5 }] },
    ].map((row) => JSON.stringify([[row]])),
    JSON.stringify([[normal], [normal]]),
  ])("壊れた一覧を空の検索結果として扱わない %s", (raw) => {
    expect(() => parseCandidates(raw)).toThrow(/Issue/);
  });
});
