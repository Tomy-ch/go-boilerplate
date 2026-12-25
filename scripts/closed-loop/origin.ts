type Run = (args: string[]) => string;

export class OriginError extends Error {}

function originUrl(remote: string): URL | undefined {
  const scp = /^(?:[^@/:\s]+@)?([^@/:\s]+):(?!\/\/)\/?(\S+)$/.exec(remote);
  const url = scp === null ? remote : `ssh://${scp[1]}/${scp[2]}`;
  return URL.canParse(url) ? new URL(url) : undefined;
}

export function parseOrigin(remote: string): string {
  const url = originUrl(remote.trim());
  const [, owner, name] = /^\/([\w.-]+)\/([\w.-]+?)(?:\.git)?\/?$/.exec(url?.pathname ?? "") ?? [];
  if (url === undefined || owner === undefined || name === undefined || name === ".git" ||
      !(url.protocol === "ssh:" || (url.protocol === "https:" && url.port === "")) || url.search !== "" || url.hash !== "") {
    throw new OriginError("origin の URL から GitHub のリポジトリを読み取れません。");
  }
  if (!/^[a-z\d][a-z\d.-]*$/i.test(url.hostname)) {
    throw new OriginError("origin のホスト名を読み取れません。");
  }
  if (!url.hostname.includes(".")) {
    throw new OriginError("origin のホストが SSH の別名に見えます。github.com などの実際のホスト名で指定してください。");
  }
  const host = url.hostname === "ssh.github.com" ? "github.com" : url.hostname;
  return `${host}/${owner}/${name}`;
}

export function readOrigin(git: Run): string {
  let remote: string;
  try {
    remote = git(["remote", "get-url", "origin"]);
  } catch {
    throw new OriginError("この checkout に origin がありません。");
  }
  return parseOrigin(remote);
}

export function viewOrigin(git: Run, gh: Run): string {
  const target = readOrigin(git);
  try {
    return gh(["repo", "view", target, "--json", "url"]);
  } catch {
    throw new OriginError(`origin の ${target} を gh で確認できません。認証と接続、origin のホスト名が SSH の別名でないかを確認してください。`);
  }
}
