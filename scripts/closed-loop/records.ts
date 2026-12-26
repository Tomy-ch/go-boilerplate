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

export function cloneRecords(commonDirectory: string): Records {
  const directory = loopDirectory(commonDirectory);
  return {
    base: commonDirectory,
    marks: path.join(directory, "marks"),
    attempts: path.join(directory, "send-attempts"),
    lock: path.join(directory, "send.flock"),
    index: path.join(directory, "index.json"),
  };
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
