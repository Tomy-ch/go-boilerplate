import { defineConfig } from "vitest/config";

// Entry files that load their dependencies, read files, print and set the exit code. Each is named, so
// that a new entry is measured until someone declares it here.
const NON_DECIDING_MODULES = ["codegen/openapi-client-check/index.ts", "lint/mermaid-lint/index.ts"];

export default defineConfig({
  root: import.meta.dirname,
  test: {
    environment: "node",
    include: ["**/*.test.ts"],
    // Some suites start git and node in temporary repositories, so their time depends on the load of
    // the machine. vitest's 5s default is sized for a unit test.
    testTimeout: 10_000,
    coverage: {
      provider: "v8",
      include: ["**/*.ts"],
      exclude: NON_DECIDING_MODULES,
      reporter: ["text", "lcovonly"],
      thresholds: { statements: 100, branches: 100, functions: 100, lines: 100 },
    },
  },
});
