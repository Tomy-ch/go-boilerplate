#!/usr/bin/env -S tsx

import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import type { DocsJson } from "./docs-json";
import { renderStaticIndex } from "./static-index";

function git(...args: string[]): string {
  return execFileSync("git", args, { encoding: "utf8" }).trim();
}

function repository(): string {
  const fromEnvironment = process.env.GITHUB_REPOSITORY;
  if (fromEnvironment) return fromEnvironment;

  const origin = process.env.GIT_ORIGIN_URL || git("remote", "get-url", "origin");
  const match = origin.match(/github\.com[:/]([\w.-]+\/[\w.-]+?)(?:\.git)?$/);
  if (!match) throw new Error("Cannot resolve GitHub repository from origin");

  return match[1];
}

function main(): void {
  const portal = join(process.env.PORTAL_DOCS_DIR ?? "docs", "portal");
  const docs = JSON.parse(readFileSync(join(portal, "docs.json"), "utf8")) as DocsJson;
  const revision = process.env.GITHUB_SHA || git("rev-parse", "HEAD");
  writeFileSync(join(portal, "index.html"), renderStaticIndex(docs, repository(), revision));
}

main();
