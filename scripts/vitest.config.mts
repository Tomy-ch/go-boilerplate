import { defineConfig } from "vitest/config";

// Modules that hold no decision: entry files that only take arguments, read and write files, run
// external commands and set the exit code.
const NON_DECIDING_MODULES = ["*/index.ts", "*/*/index.ts"];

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
