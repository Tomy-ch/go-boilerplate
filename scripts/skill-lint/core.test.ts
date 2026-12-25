import { describe, expect, it } from "vitest";

import { CORE_DECLARATION, checkCore, coreHash, isCoreDocument, parseCoreDeclaration } from "./core";

const ENTRY = ".claude/skills/cluster-worker/SKILL.md";
const REFERENCE = ".claude/skills/cluster-worker/references/git.md";
// ハッシュは実装を通さず、`printf '本文\n' | shasum -a 256` のように求めた値。
const TEXT = "本文\n";
const TEXT_HASH = "6b2676d80da84264c9c704f58ab4ba961651f6e4de14d639e54431c44fd5da8e";
const FRONTED = "---\n前置き\n---\n足した本文\n";
const FRONTED_HASH = "18ff5fe063d808e0cc123b8fd5bfc4ea078f66041312c5647f6d47c6ab07794a";

const line = (file: string, hash: string) => `"${file}" = "${hash}"\n`;
const documents = (entries: Record<string, string>) =>
  new Map(Object.entries(entries).map(([file, content]) => [file, Buffer.from(content)]));

describe("isCoreDocument", () => {
  describe("正常系", () => {
    it.each(["SKILL.md", "references/git.md", "references/locale.md", "references/my-local.md"])("%s を数える", (file) => {
      expect(isCoreDocument(file)).toBe(true);
    });
  });

  describe("異常系", () => {
    it.each(["references/local.md", "references/local-checks.md", "scripts/run.sh"])("%s を数えない", (file) => {
      expect(isCoreDocument(file)).toBe(false);
    });
// doc-pair:begin

    it("訳を数えない", () => {
      expect(isCoreDocument("SKILL.ja.md")).toBe(false);
    });
// doc-pair:end
  });
});

describe("coreHash", () => {
  describe("正常系", () => {
    it.each([
      ["frontmatter の無い本文", TEXT],
      ["frontmatter を除いた本文", `---\nname: a\n---\n${TEXT}`],
      ["空の frontmatter を除いた本文", `---\n---\n${TEXT}`],
      ["LF に揃えた本文", "---\r\nname: a\r\n---\r\n本文\r\n"],
    ])("スキルの直下の SKILL.md は、%sで求める", (_, content) => {
      expect(coreHash(ENTRY, Buffer.from(content))).toBe(TEXT_HASH);
    });

    it.each([REFERENCE, ".claude/skills/cluster-worker/references/SKILL.md"])("%s は、先頭が frontmatter の形でも全体で求める", (file) => {
      expect(coreHash(file, Buffer.from(FRONTED))).toBe(FRONTED_HASH);
    });
  });

  describe("異常系", () => {
    it("閉じない frontmatter は本文として残す", () => {
      const open = Buffer.from(`---\nname: a\n${TEXT}`);
      expect(coreHash(ENTRY, open)).toBe(coreHash(REFERENCE, open));
    });

    it("UTF-8 として読めないバイトの違いも区別する", () => {
      expect(coreHash(ENTRY, Buffer.from([0xff]))).not.toBe(coreHash(ENTRY, Buffer.from([0xfe])));
    });
  });
});

describe("parseCoreDeclaration", () => {
  describe("正常系", () => {
    it("注釈と空行を読み飛ばし、CRLF の行も読む", () => {
      const { declared, findings } = parseCoreDeclaration(`# 注釈\r\n\r\n"${ENTRY}" = "${TEXT_HASH}"\r\n`);
      expect([...declared]).toEqual([[ENTRY, TEXT_HASH]]);
      expect(findings).toEqual([]);
    });
  });

  describe("異常系", () => {
    it("注釈だけなら 0 件として違反にする", () => {
      expect(parseCoreDeclaration("# 空\n").findings.map(({ message }) => message)).toEqual(["共通の本文の宣言が 1 件もありません"]);
    });

    it.each([
      ["表の見出し", "[sha256]"],
      ["形にならない行", "壊れた行"],
      ["引用符の無いキー", `version = "${TEXT_HASH}"`],
      ["桁の足りないハッシュ", `"a.md" = "${TEXT_HASH.slice(1)}"`],
      ["16 進でないハッシュ", `"a.md" = "g${TEXT_HASH.slice(1)}"`],
      ["大文字のハッシュ", `"a.md" = "${TEXT_HASH.toUpperCase()}"`],
      ["文字列でないハッシュ", '"a.md" = 1'],
      ["行末の注釈", `"a.md" = "${TEXT_HASH}" # 注釈`],
      ["同じパスの 2 回目", line(ENTRY, TEXT_HASH)],
    ])("正しい行に続く%sを、その行の違反にする", (_, bad) => {
      const { findings } = parseCoreDeclaration(line(ENTRY, TEXT_HASH) + bad);
      expect(findings.map((finding) => [finding.file, finding.line])).toEqual([[CORE_DECLARATION, 2]]);
    });
  });
});

describe("checkCore", () => {
  const sound = line(ENTRY, TEXT_HASH) + line(REFERENCE, FRONTED_HASH);

  describe("正常系", () => {
    it("すべての本文が宣言と一致すれば、違反を返さない", () => {
      expect(checkCore(documents({ [ENTRY]: TEXT, [REFERENCE]: FRONTED }), sound)).toEqual([]);
    });
  });

  describe("異常系", () => {
    const messages = (entries: Record<string, string>, declaration: string | null) =>
      checkCore(documents(entries), declaration).map(({ file, message }) => [file, message]);

    it("ハッシュの違う本文を、新しいハッシュを添えて違反にする", () => {
      expect(messages({ [ENTRY]: TEXT, [REFERENCE]: TEXT }, sound))
        .toEqual([[REFERENCE, expect.stringContaining(`ハッシュを ${TEXT_HASH} に更新`)]]);
    });

    it("宣言に無い本文を、足す行を添えて違反にする", () => {
      expect(messages({ [ENTRY]: TEXT, [REFERENCE]: FRONTED }, line(ENTRY, TEXT_HASH)))
        .toEqual([[REFERENCE, expect.stringContaining(line(REFERENCE, FRONTED_HASH).trim())]]);
    });

    it("本文の無い宣言を違反にする", () => {
      expect(messages({ [ENTRY]: TEXT }, sound)).toEqual([[CORE_DECLARATION, `${REFERENCE} は共通の本文として存在しません`]]);
    });

    it("宣言が無ければ、本文があっても違反にする", () => {
      expect(messages({ [ENTRY]: TEXT }, null)).toEqual([[CORE_DECLARATION, "共通の本文の宣言がありません"]]);
    });

    it("本文が 1 件も無ければ、宣言も無いことと一緒に違反にする", () => {
      expect(messages({}, null)).toEqual([
        [CORE_DECLARATION, expect.stringContaining("共通の本文が 1 件もありません")],
        [CORE_DECLARATION, "共通の本文の宣言がありません"],
      ]);
    });

    it("読めない行があれば、その行だけを違反にし、本文とは照らさない", () => {
      expect(messages({ [ENTRY]: FRONTED }, `${sound}[sha256]\n`)).toEqual([[CORE_DECLARATION, expect.stringContaining("の形ではありません")]]);
    });
  });
});
