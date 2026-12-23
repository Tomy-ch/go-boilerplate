import argparse
from functools import cache
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tomllib
from urllib.parse import quote, urlencode
from urllib.request import Request, urlopen


LOCKS = {"actions": Path(".github/actions-pin.toml"), "images": Path("docker/images-pin.toml")}
IDENTITIES = {"actions": re.compile(r"[0-9a-f]{40}"), "images": re.compile(r"sha256:[0-9a-f]{64}")}
ACTION_KEY = re.compile(r"([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)@([A-Za-z0-9_.-]+)")
IMAGE_KEY = re.compile(r"([a-z0-9][a-z0-9._/-]*):([A-Za-z0-9_.-]+)")
VERSION = re.compile(r"(v?)(\d+(?:\.\d+){0,2})", re.ASCII)
RUNTIME_IMAGES = {"golang", "node", "python"}


def split_key(kind, key):
    pattern = ACTION_KEY if kind == "actions" else IMAGE_KEY
    match = pattern.fullmatch(key)
    if match is None:
        raise ValueError(f"未対応の参照: {key}")
    if kind == "images" and not match[1][-1].isalnum():
        raise ValueError(f"未対応の参照: {key}")
    return match.groups()


def lock_entries(kind):
    return tomllib.loads(LOCKS[kind].read_text())


def run(*args, **kwargs):
    return subprocess.run(args, check=True, text=True, **kwargs)


def version_parts(tag):
    number, separator, suffix = tag.partition("-")
    match = VERSION.fullmatch(number)
    if match is None:
        return None
    prefix, numbers = match.groups()
    return prefix, tuple(map(int, numbers.split("."))), separator + suffix


def latest_in_track(current, tags):
    parts = version_parts(current)
    if parts is None or len(parts[1]) == 1:
        return current
    prefix, version, suffix = parts
    best_tag, best_version = current, version
    for tag in tags:
        candidate = version_parts(tag)
        if candidate is None:
            continue
        next_prefix, next_version, next_suffix = candidate
        if (next_prefix == prefix and next_suffix == suffix
                and len(next_version) == len(version) and next_version[0] == version[0]
                and next_version > best_version):
            best_tag, best_version = tag, next_version
    return best_tag


@cache
def action_tags(repo):
    result = run("git", "ls-remote", "--tags", f"https://github.com/{repo}.git",
                 timeout=60, capture_output=True)
    tags = {}
    for line in result.stdout.splitlines():
        sha, ref = line.split("\t")
        tag = ref.removeprefix("refs/tags/")
        if tag.endswith("^{}"):
            tags[tag.removesuffix("^{}")] = sha
        else:
            tags.setdefault(tag, sha)
    return tags


def read_json(url, headers=None):
    with urlopen(Request(url, headers=headers or {}), timeout=30) as response:
        return json.load(response)


def image_tags(repo):
    if repo.startswith("ghcr.io/"):
        package = repo.removeprefix("ghcr.io/")
        query = urlencode({"scope": f"repository:{package}:pull"})
        auth = read_json(f"https://ghcr.io/token?{query}")["token"]
        data = read_json(f"https://ghcr.io/v2/{quote(package)}/tags/list?n=1000",
                         {"Authorization": f"Bearer {auth}"})
        return data.get("tags") or []
    namespace = repo if "/" in repo else f"library/{repo}"
    data = read_json(f"https://hub.docker.com/v2/repositories/{quote(namespace)}/tags"
                     "?page_size=100&ordering=last_updated")
    return [tag["name"] for tag in data["results"]]


def image_candidate(repo, current, failures):
    tag = current
    if repo not in RUNTIME_IMAGES:
        try:
            tag = latest_in_track(current, image_tags(repo))
        except (OSError, ValueError, KeyError) as error:
            failures.append(f"{repo}:{current}: タグ一覧の取得に失敗 ({type(error).__name__})")
    new = f"{repo}:{tag}"
    output = run("docker", "buildx", "imagetools", "inspect", new,
                 timeout=60, capture_output=True).stdout
    match = re.search(r"(?m)^Digest:\s*(sha256:[0-9a-f]{64})$", output)
    return new, match[1] if match else None


def candidate_for(kind, old, failures):
    repo, tag = split_key(kind, old)
    if kind == "images":
        return image_candidate(repo, tag, failures)
    refs = action_tags(repo)
    next_tag = latest_in_track(tag, refs)
    return f"{repo}@{next_tag}", refs.get(next_tag)


def report_discovery(checked, updates, failures):
    if summary := os.environ.get("GITHUB_STEP_SUMMARY"):
        with Path(summary).open("a") as stream:
            stream.write(f"参照確認 {checked} 件、候補 {len(updates)} 件、取得エラー {len(failures)} 件\n")
            for failure in failures:
                stream.write(f"\n- {failure}")
            stream.write("\n")
    if not checked and failures:
        raise ValueError("固定依存の参照を1件も取得できませんでした")
    for failure in failures:
        print(failure, file=sys.stderr)
    print(json.dumps(updates, indent=2))


def discover():
    updates = []
    failures = []
    checked = 0
    pins = ((kind, old, before) for kind in LOCKS for old, before in sorted(lock_entries(kind).items()))
    for kind, old, before in pins:
        try:
            new, identity = candidate_for(kind, old, failures)
            if not identity or IDENTITIES[kind].fullmatch(identity) is None:
                raise ValueError("更新先を解決できません")
        except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
            failures.append(f"{old}: 候補取得に失敗 ({type(error).__name__})")
            continue
        checked += 1
        if (new, identity) != (old, before):
            updates.append({"kind": kind, "old": old, "before": before,
                            "new": new, "identity": identity})
    report_discovery(checked, updates, failures)


def parse_candidate(item, locks):
    keys = ("kind", "old", "before", "new", "identity")
    if not isinstance(item, dict) or set(item) != set(keys):
        raise ValueError("更新計画の項目が不正です")
    if not all(isinstance(value, str) for value in item.values()):
        raise ValueError("更新計画の値は文字列で指定してください")
    kind, old, before, new, identity = (item[key] for key in keys)
    if kind not in LOCKS or IDENTITIES[kind].fullmatch(identity) is None:
        raise ValueError("更新対象または固定値が不正です")
    old_repo, old_tag = split_key(kind, old)
    repo, tag = split_key(kind, new)
    if repo != old_repo or locks[kind].get(old) != before:
        raise ValueError(f"更新前の固定値または配布元が一致しません: {old}")
    if kind == "images" and repo in RUNTIME_IMAGES and tag != old_tag:
        raise ValueError(f"ランタイムのバージョン更新は sync-versions の既存手順を使います: {old}")
    return kind, old, new, identity


def read_plan(raw):
    plan = json.loads(raw)
    if not isinstance(plan, list) or not plan:
        raise ValueError("更新計画には1件以上の候補が必要です")
    groups = {kind: {} for kind in LOCKS}
    locks = {kind: lock_entries(kind) for kind in LOCKS}
    targets = {kind: {} for kind in LOCKS}
    for item in plan:
        kind, old, new, identity = parse_candidate(item, locks)
        if old in groups[kind] or targets[kind].get(new, identity) != identity:
            raise ValueError(f"更新計画に重複や矛盾があります: {old}")
        groups[kind][old] = (new, identity)
        targets[kind][new] = identity
    for kind, selected in targets.items():
        for key, identity in selected.items():
            if key in locks[kind] and key not in groups[kind] and locks[kind][key] != identity:
                raise ValueError(f"更新先が未承認の既存参照と重複しています: {key}")
    return groups, targets


ACTION_LINE = re.compile(
    r"(?m)^([ \t]*(?:-[ \t]*)?uses:[ \t]+)([^\s@]+)@([0-9a-f]{40})([ \t]+#[ \t]+)(\S+)([ \t]*)$"
)
IMAGE_LINE = re.compile(
    r"(?m)^([ \t]*(?:(?:-[ \t]*)?uses:[ \t]+docker://|image:[ \t]+|FROM[ \t]+"
    r"(?:--platform=\S+[ \t]+)?))([^\s@]+)@(sha256:[0-9a-f]{64})(?=[ \t]|$)"
)


def rewrite(path, groups, used):
    original = path.read_text()

    def action(match):
        prefix, ref, sha, comment, tag, trailing = match.groups()
        repo = "/".join(ref.split("/")[:2])
        key = f"{repo}@{tag}"
        if key not in groups["actions"]:
            return match[0]
        used["actions"].add(key)
        target, _ = groups["actions"][key]
        return f"{prefix}{ref}@{sha}{comment}{split_key('actions', target)[1]}{trailing}"

    def image(match):
        prefix, key, digest = match.groups()
        if key not in groups["images"]:
            return match[0]
        used["images"].add(key)
        target, _ = groups["images"][key]
        return f"{prefix}{target}@{digest}"

    result = original
    if path.parts[0] == ".github":
        result = ACTION_LINE.sub(action, result)
    return original, IMAGE_LINE.sub(image, result)


def prepare(raw):
    groups, targets = read_plan(raw)
    run("make", "pin-actions-check", "pin-images-check")
    paths = (*Path(".github/workflows").glob("*.yaml"), *Path(".github/workflows").glob("*.yml"),
             *Path(".github/actions").rglob("action.yaml"), *Path(".github/actions").rglob("action.yml"),
             *Path("docker").glob("*/Dockerfile"), *Path(".").glob("docker-compose*.yaml"))
    used = {kind: set() for kind in LOCKS}
    changes = {path: rewrite(path, groups, used) for path in paths}
    for kind in LOCKS:
        if set(groups[kind]) != used[kind]:
            raise ValueError(f"固定済み参照をすべて確認できませんでした: {groups[kind].keys() - used[kind]}")
    for path, (original, updated) in changes.items():
        if original != updated:
            path.write_text(updated)
    for kind, selected in targets.items():
        if selected:
            prefix = f"PIN_{kind.upper()}"
            selection = ",".join(sorted(selected))
            expected = ",".join(f"{key}={selected[key]}" for key in sorted(selected))
            run("make", f"pin-{kind}-resolve", f"{prefix}_ONLY={selection}",
                f"{prefix}_EXPECT={expected}", f"{prefix}_MIN_AGE_DAYS=14", f"{prefix}_ALLOW_FRESH=")
            run("make", f"pin-{kind}-apply", f"{prefix}_ONLY={selection}")
    run("make", "pin-actions-check", "pin-images-check")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("operation", choices=("discover", "prepare"))
    args = parser.parse_args()
    if args.operation == "discover":
        discover()
    else:
        prepare(os.environ["PIN_UPDATES_PLAN"])


if __name__ == "__main__":
    main()
