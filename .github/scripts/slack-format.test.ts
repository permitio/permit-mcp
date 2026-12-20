import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { it } from "node:test";
import { main } from "./security-slack.ts";
import { MESSAGES } from "./slack-previews.ts";
import { posted, recordingIo } from "./slack-testing.ts";
import { TRUNCATED, validatePayload } from "./slack.ts";

for (const message of MESSAGES) {
  it("has a gated notification job with a fallback", () => {
    const workflow = readFileSync(
      new URL(`../workflows/${message.workflow}`, import.meta.url),
      "utf8",
    );
    assert.ok(workflow.includes(`  ${message.job}:`));
    assert.ok(workflow.includes("Post that the run failed"));
    assert.ok(workflow.includes("steps.post.outcome != 'success'"));
  });
  for (const { name, env, expected } of message.cases) {
    it(`renders ${name} without a webhook call`, async () => {
      const { io, recorded } = recordingIo(env);
      assert.equal(await main(io), 0);
      const posts = posted(recorded);
      assert.equal(posts.length, expected ? 1 : 0);
      for (const post of posts) {
        const body = JSON.stringify(validatePayload(post));
        assert.ok(body.includes(expected));
        assert.ok(body.includes("actions/runs/42"));
        assert.ok(!body.includes(TRUNCATED));
        if (env.QUEUE === "success") assert.ok(body.includes("overdue"));
      }
    });
    if (name === "quiet") {
      for (const [key, value] of Object.entries({
        HIGH: "",
        LEAKS: "x",
        OPEN: "",
        QUEUE: "unknown",
      })) {
        it(`rejects malformed ${key} before posting`, async () => {
          const { io, recorded } = recordingIo({ ...env, [key]: value });
          assert.equal(await main(io), 2);
          assert.equal(recorded.calls.length, 0);
        });
      }
    }
  }
}
