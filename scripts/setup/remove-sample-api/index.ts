#!/usr/bin/env -S tsx
// 再生成・整形・検証（make gen-api / gen-query / fix / lint）は Go ツールチェーンが要るため
// ここでは行わず、ホスト側の make ターゲット（setup-remove-sample-api）が担当する。

import fs from "node:fs";
import path from "node:path";

import { listFilesRecursive, toAbsolutePath, toRelativePath, updateFile } from "../lib/file-utils";
import { readBaseline, scanRepository, writeBaseline } from "../lib/marker-baseline";
import { ROOT_DIR, type SetupOptions, newSetupCommand } from "../lib/runtime";
import { dropWorkflowDeclarations } from "../lib/workflow-declarations";
import {
  emptyDirectoryCandidates,
  isScanTarget,
  isWithinRoot,
  sharedModuleTargets,
  stripSampleMarkers,
} from "./sample-api";
import { BUILD_STEPS, EXCLUDED_DIRECTORIES, SAMPLE_DOMAINS } from "./sample-manifest";

// 削除確認スクリプト（verify-sample-removal.ts）が git status と突き合わせる「登録済み削除対象」の
// スナップショット出力先。manifest（sample-manifest.ts）自身が削除対象で削除後は読めないため、
// 削除時にここへ書き出す。削除確認スクリプトは manifest に依存せずこの JSON だけで照合できる。
const SNAPSHOT_PATH = path.join(ROOT_DIR, "scripts/setup/.sample-removal-snapshot.json");

type DeletedPath = {
  domain: string;
  relativePath: string;
};

type DeletionResult = {
  deleted: DeletedPath[];
  missing: string[];
};

type StrippedFile = {
  relativePath: string;
  removedLines: number;
};

function writeSnapshot(): void {
  const registeredPaths = Object.values(SAMPLE_DOMAINS).flatMap((def) => def.paths);
  fs.writeFileSync(SNAPSHOT_PATH, `${JSON.stringify({ registeredPaths }, null, 2)}\n`);
}

/**
 * マーカー行の分布のベースラインを、除去後のツリーで引き直す。
 *
 * @remarks
 * ベースラインはマーカー行の分布の固定値で、減っても落ちるため、この撤去の後に引き直さないと
 * `scripts/marker-baseline/rules.test.ts` が鳴り続けます。
 *
 * マーカー除去とファイル削除の後に呼びます。この後に走る再生成・整形はマーカー行を動かしません。
 */
function rewriteMarkerBaseline(): void {
  writeBaseline(scanRepository());
  console.log("🧹 マーカー行のベースラインを撤去後のツリーで引き直しました。");
}

function assertWithinRoot(absolutePath: string, relativePath: string): void {
  if (!isWithinRoot(absolutePath, ROOT_DIR, path.sep)) {
    throw new Error(
      `削除対象が ROOT_DIR の外（または ROOT_DIR 自体）を指しています: "${relativePath}"`,
    );
  }
}

// 既に存在しないパスはスキップする（再実行や部分実装でも安全に動かすため）。
function deletePaths(dryRun: boolean): DeletionResult {
  const deleted: DeletedPath[] = [];
  const missing: string[] = [];

  for (const [domain, def] of Object.entries(SAMPLE_DOMAINS)) {
    for (const relativePath of def.paths) {
      const absolutePath = toAbsolutePath(relativePath);
      assertWithinRoot(absolutePath, relativePath);

      if (!fs.existsSync(absolutePath)) {
        missing.push(relativePath);
        continue;
      }

      if (!dryRun) {
        fs.rmSync(absolutePath, { recursive: true, force: true });
      }

      deleted.push({ domain, relativePath });
    }
  }

  return { deleted, missing };
}

/**
 * マーカーを持つファイルを走査して除去する。
 *
 * @remarks
 * 削除登録されたパスは `isScanTarget` が外すので、ここに現れるのは「サンプルの行が core の
 * 内容と混在しているファイル」だけです。
 */
function stripMarkerFiles(dryRun: boolean): StrippedFile[] {
  const changed: StrippedFile[] = [];

  const files = listFilesRecursive(ROOT_DIR, {
    excludedDirectories: EXCLUDED_DIRECTORIES,
    shouldIncludeFile: (entryPath) => isScanTarget(toRelativePath(entryPath)),
  });

  for (const absolutePath of files) {
    const relativePath = toRelativePath(absolutePath);
    let removedLines = 0;

    const updated = updateFile(
      relativePath,
      (original) => {
        const result = stripSampleMarkers(original);
        removedLines = result.removed;

        return result.content;
      },
      dryRun,
    );

    if (updated) {
      changed.push({ relativePath, removedLines });
    }
  }

  return changed;
}

function report(
  { deleted, missing }: DeletionResult,
  stripped: StrippedFile[],
  undeclared: readonly string[],
  dryRun: boolean,
): void {
  const label = dryRun ? "【Dry Run】削除対象" : "削除完了";

  console.log(`\n${label}: ${deleted.length} パス`);
  for (const domain of Object.keys(SAMPLE_DOMAINS)) {
    const items = deleted.filter((d) => d.domain === domain);
    if (items.length === 0) {
      continue;
    }
    console.log(`\n[${domain}] ${SAMPLE_DOMAINS[domain].description}`);
    for (const item of items) {
      console.log(`  - ${item.relativePath}`);
    }
  }

  if (missing.length > 0) {
    console.log(`\n🟡 既に存在しない（スキップ）: ${missing.length} パス`);
    for (const relativePath of missing) {
      console.log(`  - ${relativePath}`);
    }
  }

  console.log(
    `\n${dryRun ? "【Dry Run】マーカー除去対象" : "マーカー除去完了"}: ${stripped.length} ファイル`,
  );
  for (const item of stripped) {
    console.log(`  - ${item.relativePath} (${item.removedLines} 行)`);
  }

  reportUndeclared(undeclared, dryRun);
}

function reportUndeclared(undeclared: readonly string[], dryRun: boolean): void {
  if (undeclared.length === 0) {
    return;
  }

  console.log(`\n${dryRun ? "【Dry Run】宣言の除去対象" : "宣言の除去完了"}: ${undeclared.length} ファイル`);
  for (const relativePath of undeclared) {
    console.log(`  - ${relativePath}`);
  }
}

/**
 * 削除で中身が無くなったディレクトリを、深い順に取り除く。
 *
 * @remarks
 * 候補と順序は `emptyDirectoryCandidates` が決め、ここは在否と空判定だけを行います。
 * `rmdir` を使うのは、空でないディレクトリを消せない性質そのものを判定に使うためです
 * （`readdir` で見てから消すと、その間に増えたものを取りこぼします）。
 */
function removeEmptyDirectories(relativePaths: readonly string[]): string[] {
  const removed: string[] = [];

  for (const relativePath of emptyDirectoryCandidates(relativePaths)) {
    const absolutePath = toAbsolutePath(relativePath);
    assertWithinRoot(absolutePath, relativePath);

    try {
      fs.rmdirSync(absolutePath);
      removed.push(relativePath);
    } catch {
      // 空でない・そもそも無い。どちらも掃除の対象外なので黙って次へ進む。
    }
  }

  return removed;
}

/**
 * 共有モジュール（setup/lib）を、使う側が全て消えたときだけ道連れにする。
 *
 * @remarks
 * このツール自身のディレクトリは manifest の宣言に従って削除されるため、ここでは扱いません。
 */
function removeSharedModules(): void {
  const setupDir = path.join(ROOT_DIR, "scripts/setup");
  const setupEntries = fs
    .readdirSync(setupDir, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name);

  for (const target of sharedModuleTargets(setupEntries)) {
    fs.rmSync(path.join(setupDir, target), { force: true, recursive: true });
    console.log(`🧹 初期化ツールは既に消えているため、setup/${target} も撤去しました。`);
  }
}

function run({ dryRun }: SetupOptions): void {
  console.log("🧹 サンプルAPI（user / prefecture / product / order）の削除を開始します。");
  console.log(`   ルート: ${ROOT_DIR}`);
  if (dryRun) {
    console.log("   モード: dry-run（ファイルは変更しません）");
  }

  // 書き換えを始める前に読む。ベースラインが壊れていれば、ここで中断できる。
  const hasBaseline = readBaseline() !== null;

  // マーカーと宣言の除去を先に行う。マーカー不整合や読めない宣言があればここで throw し、
  // ファイル削除前に中断できる（削除済み・未除去の半端な状態を避ける）。
  const stripped = stripMarkerFiles(dryRun);
  const undeclared = dropWorkflowDeclarations(
    Object.values(SAMPLE_DOMAINS).flatMap((def) => def.paths),
    dryRun,
  ).filter((file) => !dryRun || stripped.every((item) => item.relativePath !== file));
  const deletion = deletePaths(dryRun);
  report(deletion, stripped, undeclared, dryRun);

  const buildHint = `make ${BUILD_STEPS.join(" ")}`;
  if (dryRun) {
    console.log(
      `\n次の手順:\n  実削除  : DRY_RUN を外して再実行\n  再生成等: 削除後に \`${buildHint}\`（make setup-remove-sample-api 経由なら自動実行）`,
    );
    return;
  }

  writeSnapshot();
  if (hasBaseline) {
    rewriteMarkerBaseline();
  }

  const emptied = removeEmptyDirectories(deletion.deleted.map((d) => d.relativePath));
  if (emptied.length > 0) {
    console.log(`\n🧹 空になったディレクトリを取り除きました: ${emptied.length} 件`);
    for (const relativePath of emptied) {
      console.log(`  - ${relativePath}`);
    }
  }

  removeSharedModules();

  console.log(
    `\n✅ 削除とマーカー除去が完了しました。\n   続けて再生成・整形・検証を行ってください: \`${buildHint}\`\n   （make setup-remove-sample-api 経由で実行した場合は自動で続行されます）`,
  );
}

const program = newSetupCommand("remove-sample-api");
program
  .description("ボイラープレートのサンプルAPI（user / prefecture / product / order）を一括削除する")
  .addHelpText(
    "after",
    `
動作:
  1. manifest（scripts/setup/remove-sample-api/sample-manifest.ts）の宣言パスを丸ごと削除
  2. 共有ファイル（DI 4 ファイル + openapi.yaml）の sample-api マーカー行を除去
  3. 削除した workflow の宣言を除去

削除後は ${BUILD_STEPS.map((s) => `make ${s}`).join(" → ")} で再生成・整形・検証してください
（このスクリプトは Go ツールチェーンを持たない node_tool_runner で動くため再生成は行いません。
 make setup-remove-sample-api 経由ならホスト側で自動的に続行されます）。

core 基盤の idempotency_keys（migration 000001）は削除しません（prefecture は user サンプルの依存ドメインとして削除対象）。
共有生成物（*.gen.go / openapi.gen.yaml 等）は再生成に任せます。
拡張時は sample-manifest.ts の各ドメイン paths への追記とマーカー付与だけで対象に含まれます。`,
  )
  .action((options: SetupOptions) => {
    try {
      run({ dryRun: options.dryRun });
    } catch (error) {
      program.error(`エラー: ${(error as Error).message}`);
    }
  })
  .parse();
