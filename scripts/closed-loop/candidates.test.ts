import { describe, expect, it } from "vitest";

import { parseClaudeLine } from "./events";
import type { Event } from "./events";
import {
  CORRECTIVE_MARKERS,
  INJECTED_MARKERS,
  DEFAULT_LIMIT,
  excerpt,
  isCorrective,
  isHumanPrompt, isInjected,
  looksSecret,
  SECRET_PATTERNS,
  selectCandidates, selectMaterial, startsInjected,
} from "./candidates";
import type { Candidate } from "./candidates";

const prompt = (at: number, text: string): Event => ({ client: "claude", kind: "prompt", at, text });
const interrupt = (at: number): Event => ({ client: "claude", kind: "interrupt", at });
const failure = (at: number): Event => ({ client: "claude", kind: "tool_result", at, ok: false });
const success = (at: number): Event => ({ client: "claude", kind: "tool_result", at, ok: true });

describe("CORRECTIVE_MARKERS", () => {
  describe("正常系", () => {
    it("重複した語を持たない", () => {
      expect(new Set(CORRECTIVE_MARKERS).size).toBe(CORRECTIVE_MARKERS.length);
    });
  });
});

describe("DEFAULT_LIMIT", () => {
  describe("正常系", () => {
    it("1 窓ぶんとして読ませられる程度に抑えてある", () => {
      expect(DEFAULT_LIMIT).toBeGreaterThan(0);
      expect(DEFAULT_LIMIT).toBeLessThanOrEqual(20);
    });
  });
});

describe("INJECTED_MARKERS", () => {
  describe("正常系", () => {
    it("重複した目印を持たない", () => {
      expect(new Set(INJECTED_MARKERS).size).toBe(INJECTED_MARKERS.length);
    });
  });
});

describe("isInjected", () => {
  describe("正常系", () => {
    it.each(["task-notification", "bash-input", "bash-stdout", "bash-stderr", "local-command-stdout", "local-command-stderr"])("通知とコマンドの入出力を注入と判定する (%s)", (tag) => {
      expect(isInjected(`<${tag}> 設定が間違っています`)).toBe(true);
    });

    it("再開時の要約を注入と判定する", () => {
      expect(isInjected("This session is being continued from a previous conversation")).toBe(true);
    });
  });

  describe("異常系", () => {
    it("人の発話は注入と判定しない", () => {
      expect(isInjected("それは違う")).toBe(false);
    });
  });
});

describe("SECRET_PATTERNS", () => {
  describe("正常系", () => {
    it("重複した検出式を持たない", () => {
      const sources = SECRET_PATTERNS.map((r) => r.source);
      expect(new Set(sources).size).toBe(sources.length);
    });
  });
});

describe("looksSecret", () => {
  describe("正常系", () => {
    it("OpenAI 形式の鍵を検出する", () => {
      expect(looksSecret("なんで sk-abcdefghijklmnop0123 が通らないの")).toBe(true);
    });

    it("GitHub token を検出する", () => {
      expect(looksSecret("ghp_0123456789abcdefghij を使って")).toBe(true);
    });

    it("AWS のアクセスキー ID を検出する", () => {
      expect(looksSecret("AKIAIOSFODNN7EXAMPLE が違う")).toBe(true);
    });

    it("JWT を検出する", () => {
      expect(looksSecret("eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r")).toBe(true);
    });

    it("秘密鍵のヘッダを検出する", () => {
      expect(looksSecret("-----BEGIN RSA PRIVATE KEY-----")).toBe(true);
    });

    it("URL に埋め込まれた資格情報を検出する", () => {
      expect(looksSecret("postgres://admin:hunter2secret@db.internal/app が繋がらない")).toBe(true);
    });

    it("キー名と値の組を検出する", () => {
      expect(looksSecret("SONAR_TOKEN=squ_0123456789abcdefghij を渡した")).toBe(true);
    });

    it("Bearer トークンを検出する", () => {
      expect(looksSecret("Authorization: Bearer abcdefghij0123456789KLMNOP")).toBe(true);
    });

    it("Slack のトークンを検出する", () => {
      expect(looksSecret("xoxb-0123456789-abcdefghij")).toBe(true);
    });

    it("credential という名の組を検出する", () => {
      expect(looksSecret("credential=0123456789abcdef を置いた")).toBe(true);
    });

    it("環境変数名の形をした pass を検出する", () => {
      expect(looksSecret("DB_PASS=hunter2secret で繋いだ")).toBe(true);
    });

    it("pwd という短い名の組も検出する", () => {
      expect(looksSecret("pwd: hunter2secret を渡している")).toBe(true);
    });

    it("curl の -u に渡した資格情報を検出する", () => {
      expect(looksSecret("curl -u alice:hunter2secret https://example.com/api")).toBe(true);
    });

    it("小文字の bearer も検出する", () => {
      expect(looksSecret("authorization: bearer abcdefghij0123456789KLMNOP")).toBe(true);
    });

    // 以下は正規表現の内部分岐。alternation と文字クラスはコード側の分岐として
    // 計測されないため、1 つ通しただけでは他が壊れても緑のままになる。
    it("GitHub の fine-grained PAT を検出する", () => {
      expect(looksSecret("github_pat_11ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 を使った")).toBe(true);
    });

    it("AWS の一時認証情報を検出する", () => {
      expect(looksSecret("ASIAIOSFODNN7EXAMPLE が違う")).toBe(true);
    });

    it("OpenAI 系の pk- 形式を検出する", () => {
      expect(looksSecret("pk-abcdefghijklmnop0123 が通らない")).toBe(true);
    });

    it("OpenAI 系の rk- 形式を検出する", () => {
      expect(looksSecret("rk-abcdefghijklmnop0123 が通らない")).toBe(true);
    });

    it("GitHub の OAuth トークンを検出する", () => {
      expect(looksSecret("gho_0123456789abcdefghij を渡した")).toBe(true);
    });

    it("GitHub のユーザートークンを検出する", () => {
      expect(looksSecret("ghu_0123456789abcdefghij を渡した")).toBe(true);
    });

    it("GitHub のサーバートークンを検出する", () => {
      expect(looksSecret("ghs_0123456789abcdefghij を渡した")).toBe(true);
    });

    it("GitHub のリフレッシュトークンを検出する", () => {
      expect(looksSecret("ghr_0123456789abcdefghij を渡した")).toBe(true);
    });

    it("Slack の他形式のトークンも検出する", () => {
      expect(looksSecret("xoxa-0123456789-abcdefghij")).toBe(true);
      expect(looksSecret("xoxp-0123456789-abcdefghij")).toBe(true);
      expect(looksSecret("xoxo-0123456789-abcdefghij")).toBe(true);
      expect(looksSecret("xoxs-0123456789-abcdefghij")).toBe(true);
      expect(looksSecret("xoxr-0123456789-abcdefghij")).toBe(true);
    });

    it("secret という鍵名の代入を検出する", () => {
      expect(looksSecret("secret=abcdefghijklmnop")).toBe(true);
    });

    it("password という鍵名の代入を検出する", () => {
      expect(looksSecret("password: abcdefghijklmnop")).toBe(true);
    });

    it("passwd という鍵名の代入を検出する", () => {
      expect(looksSecret("passwd=abcdefghijklmnop")).toBe(true);
    });

    it("api_key / api-key / apikey のいずれの綴りも検出する", () => {
      expect(looksSecret("api_key=abcdefghijklmnop")).toBe(true);
      expect(looksSecret("api-key=abcdefghijklmnop")).toBe(true);
      expect(looksSecret("apikey=abcdefghijklmnop")).toBe(true);
    });
  });

  describe("異常系", () => {
    it("ふつうの発話を秘密と判定しない", () => {
      expect(looksSecret("それは違う。CommandService に移さなくてよかった")).toBe(false);
    });

    it("token という語だけでは判定しない", () => {
      expect(looksSecret("token の扱いをどうするか相談したい")).toBe(false);
    });

    it("短い識別子を秘密と判定しない", () => {
      expect(looksSecret("sk-abc の話")).toBe(false);
    });

    it("pass を含むだけの語では判定しない", () => {
      expect(looksSecret("テストが passing になった")).toBe(false);
    });

    it("pwd に似た語では判定しない", () => {
      expect(looksSecret("cwd=/Users/tomy/dev/src/go-boilerplate で実行した")).toBe(false);
    });

    it("値の短い組は判定しない", () => {
      expect(looksSecret("pass: short")).toBe(false);
    });
  });
});

describe("isCorrective", () => {
  describe("正常系", () => {
    it("是正の合図を含む発話を拾う", () => {
      expect(isCorrective("それは違う")).toBe(true);
      expect(isCorrective("A ではなく B")).toBe(true);
    });
  });

  describe("異常系", () => {
    it("合図を含まない発話は拾わない", () => {
      expect(isCorrective("次へ進めて")).toBe(false);
    });

    it("空文字は拾わない", () => {
      expect(isCorrective("")).toBe(false);
    });

    it("注入された本文は是正の語を含んでいても拾わない", () => {
      expect(isCorrective("<task-notification> それは違う")).toBe(false);
    });
  });
});

describe("excerpt", () => {
  describe("正常系", () => {
    it("空白を潰して 1 行にする", () => {
      expect(excerpt("あ\n\nい  う", 100)).toBe("あ い う");
    });

    it("上限以内ならそのまま返す", () => {
      expect(excerpt("みじかい", 100)).toBe("みじかい");
    });
  });

  describe("異常系", () => {
    it("上限を超えたら切って印を付ける", () => {
      expect(excerpt("あいうえお", 3)).toBe("あいう…");
    });

    it("要約はしない（先頭がそのまま残る）", () => {
      expect(excerpt("結論から言うと駄目です", 4).startsWith("結論から")).toBe(true);
    });
  });
});

describe("selectCandidates", () => {
  describe("正常系", () => {
    it("是正した発話を選ぶ", () => {
      const got = selectCandidates([prompt(100, "それは違う")]);
      expect(got).toEqual([{ at: 100, reason: "corrective", text: "それは違う" }]);
    });

    it("中断の直前の発話を選ぶ", () => {
      const got = selectCandidates([prompt(100, "これをやって"), interrupt(200)]);
      expect(got[0]).toMatchObject({ at: 100, reason: "before-interrupt" });
    });

    it("失敗の直後の発話を選ぶ", () => {
      const got = selectCandidates([failure(100), prompt(200, "なおして")]);
      expect(got[0]).toMatchObject({ at: 200, reason: "after-failure" });
    });

    it("是正を中断や失敗より先に並べる", () => {
      const got = selectCandidates([failure(50), prompt(100, "なおして"), prompt(300, "それは違う")]);
      expect(got[0]?.reason).toBe("corrective");
    });

    it("時刻順でない入力でも並べ直して扱う", () => {
      const got = selectCandidates([interrupt(200), prompt(100, "これをやって")]);
      expect(got[0]).toMatchObject({ at: 100, reason: "before-interrupt" });
    });

    it("上限を超えたら切り捨てる", () => {
      const many = Array.from({ length: 30 }, (_, i) => prompt(i + 1, "それは違う"));
      expect(selectCandidates(many, 5)).toHaveLength(5);
    });
  });

  describe("異常系", () => {
    it("上限がカテゴリの境目を跨いでも優先順位どおりに残す", () => {
      const events = [
        prompt(10, "それは違う"),
        prompt(20, "そうじゃなくて"),
        prompt(30, "中断前の発話"),
        interrupt(35),
        prompt(40, "失敗後の発話"),
      ];
      const picked = selectCandidates([failure(38), ...events], 3);
      expect(picked.map((c) => c.reason)).toEqual(["corrective", "corrective", "before-interrupt"]);
    });

    it("同じ発話が中断前かつ失敗直後でも一度しか選ばない", () => {
      const picked = selectCandidates([failure(10), prompt(20, "ふつうの発話"), interrupt(30)]);
      expect(picked).toHaveLength(1);
      expect(picked[0]?.reason).toBe("before-interrupt");
    });

    it("同じ発話を理由違いで二重に選ばない", () => {
      const got = selectCandidates([prompt(100, "それは違う"), interrupt(200)]);
      expect(got).toHaveLength(1);
      expect(got[0]?.reason).toBe("corrective");
    });

    it("成功した tool_result では選ばない", () => {
      expect(selectCandidates([success(100), prompt(200, "つづけて")])).toEqual([]);
    });

    it("中断より後にしか発話が無ければ選ばない", () => {
      expect(selectCandidates([interrupt(100), prompt(200, "つづけて")])).toEqual([]);
    });

    it("失敗より前にしか発話が無ければ選ばない", () => {
      expect(selectCandidates([prompt(100, "やって"), failure(200)])).toEqual([]);
    });

    it("本文を持たない発話は選ばない", () => {
      expect(selectCandidates([{ client: "claude", kind: "prompt", at: 100 }])).toEqual([]);
    });

    it("人のものでないと記録された文は、是正の語を含んでも候補にしない", () => {
      const events = [{ ...prompt(100, "違う、付随の文です"), human: false }];
      expect(selectCandidates(events)).toEqual([]);
      expect(selectMaterial(events, 12, 300)).toEqual([]);
    });

    it("本文が空の発話は選ばない", () => {
      expect(selectCandidates([prompt(100, "")])).toEqual([]);
    });

    it("注入された本文は中断や失敗の文脈でも選ばない", () => {
      expect(selectCandidates([prompt(100, "<task-notification> done"), interrupt(200)])).toEqual([]);
    });

    it("同じセッションに記録されたエージェント通知を読み飛ばし利用者の訂正だけを残す", () => {
      const turns = [
        [20, "違う。[Subagent hand-back] と Another Claude session sent a message: の直前を見てください"],
        [30, "[Subagent hand-back] そこは違うという確認結果"],
        [40, "\n  Another Claude session sent a message: <agent-message>結果が違う</agent-message>"],
      ] as const;
      const events = turns.flatMap(([at, content]) => parseClaudeLine(JSON.stringify({
        type: "user",
        sessionId: "synthetic-session",
        timestamp: new Date(at * 1000).toISOString(),
        message: { content },
      })));

      const selected: Candidate[] = selectCandidates([...events, failure(25), interrupt(50)]);

      expect(selected).toEqual([{ at: 20, reason: "corrective", text: turns[0][1] }]);
      expect(selected.map((candidate) => candidate.text).join("\n")).not.toContain("確認結果");
      expect(selected.map((candidate) => candidate.text).join("\n")).not.toContain("結果が違う");
    });

    it("秘密情報を含む発話は是正の語を含んでいても選ばない", () => {
      expect(selectCandidates([prompt(100, "なんで ghp_0123456789abcdefghij が通らないの")])).toEqual([]);
    });

    it("秘密情報を含む発話は中断や失敗の文脈でも選ばない", () => {
      expect(selectCandidates([prompt(100, "AKIAIOSFODNN7EXAMPLE を試す"), interrupt(200)])).toEqual([]);
      expect(selectCandidates([failure(100), prompt(200, "Bearer abcdefghij0123456789KLMNOP で再試行")])).toEqual([]);
    });

    it("イベントが無ければ空になる", () => {
      expect(selectCandidates([])).toEqual([]);
    });

    it("上限が 0 以下なら何も返さない", () => {
      expect(selectCandidates([prompt(100, "それは違う")], -1)).toEqual([]);
    });
  });
});

describe("selectMaterial", () => {
  const skill = (at: number): Event => ({ client: "claude", kind: "skill_invoke", at, tool: "Skill", skill: "known" });

  describe("正常系", () => {
    it("スキル呼び出しの前後とそれ以外の発話を時刻順に返す", () => {
      const events = [prompt(400, "ありがとう"), prompt(100, "調べて"), prompt(200, "直して"), skill(250), prompt(300, "次へ")];
      expect(selectMaterial(events, 10, 300)).toEqual([
        { at: 100, reason: "conversation", text: "調べて" },
        { at: 200, reason: "around-skill", text: "直して" },
        { at: 300, reason: "around-skill", text: "次へ" },
        { at: 400, reason: "conversation", text: "ありがとう" },
      ]);
    });

    it("摩擦の兆候に経緯の発話を添え、同じ発話は一度だけ返す", () => {
      const events = [prompt(100, "調べて"), skill(150), prompt(200, "それは違う"), failure(250), prompt(300, "次へ")];
      expect(selectMaterial(events, 10, 300)).toEqual([
        { at: 100, reason: "around-skill", text: "調べて" },
        { at: 200, reason: "corrective", text: "それは違う" },
        { at: 300, reason: "after-failure", text: "次へ" },
      ]);
    });

    it("上限を超えたら摩擦の兆候を最優先で残す", () => {
      const events = [prompt(100, "調べて"), prompt(200, "直して"), skill(250), prompt(300, "次へ"), prompt(400, "それは違う")];
      expect(selectMaterial(events, 1, 300).map(({ reason }) => reason)).toEqual(["corrective"]);
      expect(selectMaterial(events, 3, 300).map(({ at }) => at)).toEqual([200, 300, 400]);
    });

    it("上限を超えたらスキル呼び出しの前後を優先して残す", () => {
      const events = [prompt(100, "調べて"), prompt(200, "直して"), skill(250), prompt(300, "次へ")];
      expect(selectMaterial(events, 2, 300).map(({ at }) => at)).toEqual([200, 300]);
    });

    it("長い発話を指定の長さで切る", () => {
      expect(selectMaterial([prompt(100, "あいうえお")], 10, 3)[0]?.text).toBe("あいう…");
    });
  });

  describe("異常系", () => {
    it.each([
      ["発話がない", [skill(100)]],
      ["本文がない", [{ client: "claude", kind: "prompt", at: 100 }]],
      ["本文が空", [prompt(100, "")]],
      ["注入された本文", [prompt(100, "<task-notification> done")]],
      ["秘密らしき本文", [prompt(100, `${["DB", "PASS"].join("_")}=${"x".repeat(12)}`)]],
    ] as const)("読ませられる発話が無ければ空になる (%s)", (_, events) => {
      expect(selectMaterial(events, 10, 300)).toEqual([]);
    });

    it("上限が 0 以下なら何も返さない", () => {
      expect(selectMaterial([prompt(100, "調べて")], -1, 300)).toEqual([]);
    });
  });
});

describe("isHumanPrompt", () => {
  describe("正常系", () => {
    it.each([true, undefined])("人の記録と、出所の分からない古い記録を人の発話とする (%s)", (human) => {
      expect(isHumanPrompt({ ...prompt(100, "やって"), human })).toBe(true);
    });

    it.each(["<system-reminder>", "<command-name>", "This session is being continued from a previous conversation"])("人の記録なら、途中に目印を引用しても人の発話とする (%s)", (mark) => {
      expect(isHumanPrompt({ ...prompt(100, `これは何ですか: ${mark}`), human: true })).toBe(true);
    });

    it("本文の無い発話の記録も人の発話とする", () => {
      expect(isHumanPrompt({ client: "codex", kind: "prompt", at: 100 })).toBe(true);
    });
  });

  describe("異常系", () => {
    it("人のものでないと記録された文を除く", () => {
      expect(isHumanPrompt({ ...prompt(100, "違う、付随の文です"), human: false })).toBe(false);
    });

    it.each([
      "<command-name>/clear</command-name>",
      "<command-message>known</command-message>\n<command-name>/known</command-name>",
      "<bash-input>ls</bash-input>",
      "\n<task-notification>完了</task-notification>",
    ])("人の記録でも、コマンドや通知で始まれば除く (%j)", (text) => {
      expect(isHumanPrompt({ ...prompt(100, text), human: true })).toBe(false);
    });

    it("出所の分からない記録は、途中に目印があっても除く", () => {
      expect(isHumanPrompt(prompt(100, "前置き <system-reminder>注入</system-reminder>"))).toBe(false);
    });

    it("発話でないイベントを除く", () => {
      expect(isHumanPrompt(interrupt(100))).toBe(false);
    });
  });
});

describe("startsInjected", () => {
  describe("正常系", () => {
    it.each(["\n<system-reminder>注入", "<bash-input>ls", "<command-message>known"])("目印で始まる本文を見分ける (%j)", (text) => {
      expect(startsInjected(text)).toBe(true);
    });
  });

  describe("異常系", () => {
    it("途中の目印は数えない", () => {
      expect(startsInjected("これは何ですか: <system-reminder>")).toBe(false);
    });
  });
});
