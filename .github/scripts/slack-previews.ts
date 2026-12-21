import { RUNNER_ENV, WEBHOOK } from "./slack-testing.ts";
import { SECRET_NAME } from "./security-slack.ts";

const clean = {
  ...RUNNER_ENV,
  [SECRET_NAME]: WEBHOOK,
  DEPENDENCIES: "success",
  HIGH: "0",
  CRITICAL: "0",
  SECRETS: "success",
  LEAKS: "0",
  QUEUE: "success",
  OPEN: "2",
  OLDEST_DAYS: "9",
};

export const MESSAGES = [
  {
    workflow: "security.yml",
    job: "notify",
    cases: [
      { name: "quiet", env: clean, expected: "" },
      { name: "dependencies", env: { ...clean, HIGH: "1" }, expected: "1 high" },
      { name: "secrets", env: { ...clean, LEAKS: "2" }, expected: "2 matches" },
      { name: "queue", env: { ...clean, QUEUE: "failure" }, expected: "queue unavailable" },
      {
        name: "cancelled",
        env: { ...clean, SECRETS: "cancelled", LEAKS: "" },
        expected: "was cancelled",
      },
      {
        name: "skipped",
        env: { ...clean, DEPENDENCIES: "skipped", HIGH: "" },
        expected: "did not run",
      },
      {
        name: "failed",
        env: { ...clean, DEPENDENCIES: "failure", CRITICAL: "2" },
        expected: "2 critical",
      },
    ],
  },
];
