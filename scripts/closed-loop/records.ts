import fs from "node:fs";
import path from "node:path";

import type { MarksReader } from "./windows";

/** 打刻と送出の状態の置き場。 */
export type Records = {
  /** ここより上は検査しない、信頼する起点。 */
  readonly base: string;
  readonly marks: string;
  readonly attempts: string;
  readonly lock: string;
  readonly index: string;
};

export function gitCommonDirectory(git: (args: string[]) => string): string {
  const directory = git(["rev-parse", "--path-format=absolute", "--git-common-dir"]).trim();
  if (!path.isAbsolute(directory)) throw new Error("git の共通ディレクトリを確認できません");
  return directory;
}

export function loopDirectory(commonDirectory: string): string {
  return path.join(commonDirectory, "gbp-closed-loop");
}

function recordsIn(base: string, directory: string, index: string): Records {
  return {
    base, index,
    marks: path.join(directory, "marks"),
    attempts: path.join(directory, "send-attempts"),
    lock: path.join(directory, "send.flock"),
  };
}

export function cloneRecords(commonDirectory: string): Records {
  const directory = loopDirectory(commonDirectory);
  return recordsIn(commonDirectory, directory, path.join(directory, "index.json"));
}

/** checkout ごとに記録していたときの置き場。新しい打刻は入らず、残った窓を読むためだけにある。 */
export function checkoutRecords(checkout: string): Records {
  return recordsIn(checkout, path.join(checkout, "tmp", "closed-loop"),
    path.join(checkout, ".agents", "private", "closed_loop_index.json"));
}

export function marksReader({ marks }: Records): MarksReader {
  return {
    listWindowIds: () =>
      fs.existsSync(marks)
        ? fs.readdirSync(marks, { withFileTypes: true }).filter((e) => e.isDirectory()).map((e) => e.name)
        : [],
    listFiles: (id) => fs.readdirSync(path.join(marks, id)),
    readFile: (id, file) => fs.readFileSync(path.join(marks, id, file), "utf8"),
  };
}
