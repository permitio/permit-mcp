import assert from "node:assert/strict";
import { it } from "node:test";
import { main, SECRET_NAME } from "./security-slack.ts";
import { posted, recordingIo, RUNNER_ENV, WEBHOOK } from "./slack-testing.ts";
import { TRUNCATED, validatePayload } from "./slack.ts";

const CLEAN = {
  ...RUNNER_ENV,
  [SECRET_NAME]: WEBHOOK,
  VULNERABILITIES: "success",
  CALLED: "0",
  HIGH: "0",
  CRITICAL: "0",
  UNFIXED: "0",
  SECRETS: "success",
  LEAKS: "0",
  WORKING_SECRETS: "success",
  VERIFIED: "0",
  QUEUE: "success",
  OPEN: "2",
  OLDEST_DAYS: "13",
};

for (const [name, change] of Object.entries({
  "every scan is clean": {},
  "no Dependabot pull request is open": { OPEN: "0", OLDEST_DAYS: "" },
})) {
  it(`posts nothing when ${name}`, async () => {
    const { io, recorded } = recordingIo({ ...CLEAN, ...change });
    assert.equal(await main(io), 0);
    assert.equal(recorded.calls.length, 0);
  });
}

const REPORTS: [string, Record<string, string>, string][] = [
  ["a called vulnerability", { CALLED: "1" }, "1 called, 0 critical, 0 high"],
  ["a vulnerable dependency", { HIGH: "3" }, "0 called, 0 critical, 3 high"],
  ["a vulnerability without a fix", { UNFIXED: "1" }, "0 high, 1 without a fix"],
  ["a secret in the history", { LEAKS: "2" }, "2 found"],
  ["a working secret", { WORKING_SECRETS: "failure", VERIFIED: "1" }, "failed, 1 verified"],
  ["a failed scan", { VULNERABILITIES: "failure", HIGH: "" }, "failed, did not complete"],
  ["a cancelled scan", { SECRETS: "cancelled", LEAKS: "" }, "was cancelled, did not complete"],
  ["an overdue pull request", { OLDEST_DAYS: "14" }, "2 open, the oldest for 14 days (overdue)"],
  ["an uncounted queue", { QUEUE: "failure", OPEN: "" }, "not counted"],
];
for (const [name, change, expected] of REPORTS) {
  it(`reports ${name}`, async () => {
    const { io, recorded } = recordingIo({ ...CLEAN, ...change });
    assert.equal(await main(io), 0);
    const posts = posted(recorded);
    assert.equal(posts.length, 1);
    assert.ok(posts[0]?.text.includes("security scan of `main` needs attention"));
    const body = JSON.stringify(validatePayload(posts[0]));
    assert.ok(body.includes(expected), body);
    assert.ok(body.includes("security scan of main needs attention"));
    assert.ok(body.includes("actions/runs/42"));
    assert.ok(!body.includes(TRUNCATED));
  });
}

for (const [name, change] of Object.entries({
  "a count is missing": { HIGH: "" },
  "a count is not a number": { LEAKS: "x" },
  "the queue has no count": { OPEN: "" },
  "a result is unknown": { SECRETS: "unknown" },
})) {
  it(`fails and posts nothing when ${name}`, async () => {
    const { io, recorded } = recordingIo({ ...CLEAN, ...change });
    assert.equal(await main(io), 2);
    assert.equal(recorded.calls.length, 0);
  });
}
