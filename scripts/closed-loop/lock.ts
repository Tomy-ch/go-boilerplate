import { spawnSync } from "node:child_process";
import fs from "node:fs";

export type LockState = "acquired" | "busy" | "unavailable";

const LOCKERS = [
  { command: "flock", args: ["-n", "3"], busy: 1 },
  { command: "lockf", args: ["-s", "-t", "0", "3"], busy: 75 },
] as const;

/**
 * ファイルのロックを、待たずに取る。
 *
 * @remarks
 * 取れたロックはプロセスの終了まで持ち続け、強制終了でも OS が外します。
 * ファイルは消しません。消すと、別々のファイルを 2 つのプロセスが同時にロックできます。
 */
export function tryFileLock(file: string): LockState {
  const { O_APPEND, O_CREAT, O_NOFOLLOW, O_WRONLY } = fs.constants;
  const fd = fs.openSync(file, O_APPEND | O_CREAT | O_NOFOLLOW | O_WRONLY, 0o600);
  for (const { command, args, busy } of LOCKERS) {
    const { error, status } = spawnSync(command, args, { stdio: ["ignore", "ignore", "ignore", fd] });
    if (error !== undefined) continue;
    if (status === 0) return "acquired";
    fs.closeSync(fd);
    return status === busy ? "busy" : "unavailable";
  }
  fs.closeSync(fd);
  return "unavailable";
}
