#!/usr/bin/env -S tsx

import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";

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
  const docs = JSON.parse(readFileSync("docs/portal/docs.json", "utf8")) as DocsJson;
  const revision = process.env.GITHUB_SHA || git("rev-parse", "HEAD");
  writeFileSync("docs/portal/index.html", renderStaticIndex(docs, repository(), revision));
}

main();
