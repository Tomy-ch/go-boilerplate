import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

import { listFilesRecursive, toRelativePath } from "../lib/file-utils";
import { stripMarkers } from "../lib/markers";
import { ROOT_DIR } from "../lib/runtime";
import {
  BOILERPLATE_DELETE_PATHS,
  BOILERPLATE_MARKER,
  BOILERPLATE_PROSE_MARKERS,
  EXCLUDED_DIRECTORIES,
  EXCLUDED_PATH_PREFIXES,
  MARKER_LITERAL_FILES,
  SELF_DIR,
  containsBoilerplateMarker,
  isScanTarget,
} from "./targets";

/** 走査対象ファイルの絶対パス。除去側と同じ経路で列挙する。 */
function scanTargets(): string[] {
  return listFilesRecursive(ROOT_DIR, {
    excludedDirectories: EXCLUDED_DIRECTORIES,
    shouldIncludeFile: (entryPath) => isScanTarget(toRelativePath(entryPath)),
  });
}

function read(relativePath: string): string {
  return fs.readFileSync(path.join(ROOT_DIR, relativePath), "utf8");
}

describe("isScanTarget", () => {
  describe("正常系", () => {
    it("除外に当たらないパスを対象にする", () => {
      expect(isScanTarget("docs/adr/README.md")).toBe(true);
      expect(isScanTarget("README.md")).toBe(true);
    });

    // 拡張子でも名前でも絞らない。絞り込みは「マーカーを書いたのに除去されない」を静かに作る。
    it("拡張子を持たないファイルも対象にする", () => {
      expect(isScanTarget("makefile")).toBe(true);
    });

    it("Windows 形式の区切りでも除外を判定する", () => {
      expect(isScanTarget("docs\\portal\\guides\\index.md")).toBe(false);
    });
  });

  describe("異常系", () => {
    // 生成物はマーカーを持っていても再生成で戻るため、除去の対象にしてはいけない。
    it("生成物の接頭辞を対象から外す", () => {
      for (const prefix of EXCLUDED_PATH_PREFIXES) {
        expect(isScanTarget(`${prefix}anything.md`), prefix).toBe(false);
      }
    });

    it("接頭辞が途中まで一致するだけのパスは外さない", () => {
      expect(isScanTarget("docs/portal/manifest.yaml")).toBe(true);
      expect(isScanTarget("docs/coverage-policy.md")).toBe(true);
    });

    it("自分自身のディレクトリを対象から外す", () => {
      expect(isScanTarget(`${SELF_DIR}/targets.ts`)).toBe(false);
      expect(isScanTarget(`${SELF_DIR}/targets.test.ts`)).toBe(false);
    });

    it("丸ごと消えるパスの配下を対象から外す", () => {
      for (const target of BOILERPLATE_DELETE_PATHS) {
        expect(isScanTarget(target), target).toBe(false);
        expect(isScanTarget(`${target}/anything.ts`), target).toBe(false);
      }
    });
  });
});

describe("EXCLUDED_DIRECTORIES", () => {
  describe("正常系", () => {
    // 依存の取得物を走査すると、他人のコードのコメントを誤って落としうる。
    it("依存の取得物と VCS の内部を挙げている", () => {
      expect(EXCLUDED_DIRECTORIES.has("node_modules")).toBe(true);
      expect(EXCLUDED_DIRECTORIES.has("vendor")).toBe(true);
      expect(EXCLUDED_DIRECTORIES.has(".git")).toBe(true);
    });
  });

  describe("異常系", () => {
    it("本文の居るディレクトリを外していない", () => {
      expect(EXCLUDED_DIRECTORIES.has("docs")).toBe(false);
      expect(EXCLUDED_DIRECTORIES.has("internal")).toBe(false);
      expect(EXCLUDED_DIRECTORIES.has("scripts")).toBe(false);
    });
  });
});

describe("containsBoilerplateMarker", () => {
  describe("正常系", () => {
    it("コメント記号を伴うマーカーを検出する", () => {
      expect(containsBoilerplateMarker("<!-- boilerplate-only:begin -->")).toBe(true);
      expect(containsBoilerplateMarker("x # boilerplate-only:line")).toBe(true);
    });
  });

  describe("異常系", () => {
    // コメント記号を必須にしないと、規約を説明している散文を境界と誤認する。
    it("コメント記号の無い同名トークンを検出しない", () => {
      expect(containsBoilerplateMarker('grep -rn "boilerplate-only:line" docs/')).toBe(false);
    });

    it("接頭辞が一致するだけの別マーカーを検出しない", () => {
      expect(containsBoilerplateMarker("<!-- boilerplate:begin -->")).toBe(false);
    });
  });
});

describe("MARKER_LITERAL_FILES", () => {
  describe("正常系", () => {
    it("挙げた対象がすべて実在する", () => {
      for (const target of MARKER_LITERAL_FILES) {
        expect(fs.existsSync(path.join(ROOT_DIR, target)), target).toBe(true);
      }
    });

    // 除去を止める宣言なので、対象がもうマーカーを持たないなら宣言のほうが古い。
    // 放置すると「なぜ除去されないのか」が誰にも分からないファイルが増える。
    it("挙げた対象が実際にマーカー文字列を持つ", () => {
      for (const target of MARKER_LITERAL_FILES) {
        expect(containsBoilerplateMarker(read(target)), target).toBe(true);
      }
    });
  });
});

describe("BOILERPLATE_DELETE_PATHS", () => {
  describe("正常系", () => {
    it("挙げた対象がすべて実在する", () => {
      for (const target of BOILERPLATE_DELETE_PATHS) {
        expect(fs.existsSync(path.join(ROOT_DIR, target)), target).toBe(true);
      }
    });

// doc-pair:replace-begin
    it("ファイル指定では正本と対訳を対にして挙げている", () => {
      expect(BOILERPLATE_DELETE_PATHS).toContain("docs/get-started/boilerplate-only-conventions.md");
      expect(BOILERPLATE_DELETE_PATHS).toContain(
        "docs/get-started/boilerplate-only-conventions.ja.md",
      );
    });

    // 対訳は正本と同じディレクトリに居るので、ディレクトリ指定は 1 つで両方を連れて行く。
    it("ディレクトリ指定は対訳の分を重ねて挙げない", () => {
// doc-pair:replace-with
// =     it("ファイル指定は正本を挙げている", () => {
// =       expect(BOILERPLATE_DELETE_PATHS).toContain("docs/get-started/boilerplate-only-conventions.md");
// =     });
// =
// =     it("ディレクトリ指定は配下を重ねて挙げない", () => {
// doc-pair:replace-end
      expect(BOILERPLATE_DELETE_PATHS).toContain("docs/plan");
      expect(BOILERPLATE_DELETE_PATHS).not.toContain("docs/ja/plan");
    });

    it("上流でのみ意味を持つ検査を挙げている", () => {
      expect(BOILERPLATE_DELETE_PATHS).toContain("scripts/lint/premise-lint");
      expect(BOILERPLATE_DELETE_PATHS).toContain("scripts/marker-baseline");
    });

    it("消す workflow の宣言が現物に存在する", () => {
      const read = (file: string): string => fs.readFileSync(path.join(ROOT_DIR, file), "utf8");

      expect(BOILERPLATE_DELETE_PATHS).toContain(".github/workflows/setup-scripts-check.yaml");
      expect(read(".github/egress.toml")).toContain('[job."setup-scripts-check.yaml:');
      expect(read(".github/settings/checks.json")).toContain('"workflow": "setup-scripts-check.yaml"');
    });
  });
});

describe("BOILERPLATE_MARKER", () => {
  describe("正常系", () => {
    it("他の除去マーカーと衝突しない名前である", () => {
      expect(BOILERPLATE_MARKER).not.toBe("sample-api");
      expect(BOILERPLATE_MARKER).not.toBe("setup-localize");
    });

    // 走査は列挙を持たないため、除去が空振りしていても何も出力せず成功する。
    // 「マーカーがリポジトリに 1 つは在る」を固定できるのはここだけ。
    it("マーカーがリポジトリに実在する", () => {
      const found = scanTargets().some((file) => containsBoilerplateMarker(fs.readFileSync(file, "utf8")));

      expect(found).toBe(true);
    });

    // 宣言し忘れると、マーカーの形を「データ」として持つファイルが走査に入り、対応の取れない
    // 片割れとして除去が中断する。走査対象すべてで除去が成立することを、実行せずに確かめる。
    it("走査対象すべてでマーカー除去が成立する", () => {
      const offenders: string[] = [];

      for (const file of scanTargets()) {
        try {
          stripMarkers(fs.readFileSync(file, "utf8"), BOILERPLATE_MARKER);
        } catch (error) {
          offenders.push(`${toRelativePath(file)}: ${(error as Error).message}`);
        }
      }

      expect(offenders).toEqual([]);
    });

    // 素の `boilerplate` へ寄せ戻すと、除去されないマーカーが静かに増える。
    it("素の boilerplate へ寄せ戻していない", () => {
      const pattern = /(?:\/\/|#|<!--)\s*boilerplate:(?:begin|end|line|replace-)/;
      const offenders = scanTargets()
        .filter((file) => pattern.test(fs.readFileSync(file, "utf8")))
        .map((file) => toRelativePath(file));

      expect(offenders).toEqual([]);
    });
  });
});

describe("BOILERPLATE_PROSE_MARKERS", () => {
  describe("正常系", () => {
    it("英日どちらの言い回しも挙げている", () => {
      expect(BOILERPLATE_PROSE_MARKERS).toContain("boilerplate");
      expect(BOILERPLATE_PROSE_MARKERS).toContain("ボイラープレート");
    });

    // 語が README に一度も現れないなら、消すものが無いか、語が変わったかのどちらか。
    it("挙げた語が実際に README へ現れる", () => {
// doc-pair:replace-begin
      const readme = read("README.md") + read("README.ja.md");
// doc-pair:replace-with
// =       const readme = read("README.md");
// doc-pair:replace-end

      expect(BOILERPLATE_PROSE_MARKERS.some((word) => readme.includes(word))).toBe(true);
    });
  });
});
