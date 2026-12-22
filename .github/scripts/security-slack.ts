// Posts the result of security.yml to Slack: which scans found something or did not complete.
// Nothing is posted when every scan completed and found nothing and no Dependabot pull request is
// overdue. Exit codes are those of runStep (slack.ts).
import { pathToFileURL } from "node:url";
import {
  codeSpan,
  contextBlock,
  ended,
  header,
  InputError,
  jobResult,
  optionalCount,
  processIo,
  runContext,
  runStep,
  section,
  type Env,
  type Io,
  type Message,
} from "./slack.ts";

export const SECRET_NAME = "SECURITY_SLACK_WEBHOOK_URL";

/** An open Dependabot pull request of this age is overdue. */
const OVERDUE_DAYS = 14;

interface Source {
  readonly name: string;
  /** The variable that holds the result of the scan's job. */
  readonly result: string;
  /** The variables that hold the job's counts, each with what it counts. */
  readonly counts: Readonly<Record<string, string>>;
}

const SOURCES: readonly Source[] = [
  {
    name: "Vulnerabilities",
    result: "VULNERABILITIES",
    counts: { CALLED: "called", CRITICAL: "critical", HIGH: "high", UNFIXED: "without a fix" },
  },
  { name: "Secrets in the history", result: "SECRETS", counts: { LEAKS: "found" } },
  {
    name: "Secrets that still work",
    result: "WORKING_SECRETS",
    counts: { VERIFIED: "verified" },
  },
];

interface Line {
  readonly text: string;
  readonly attention: boolean;
}

function sourceLine(env: Env, source: Source): Line {
  const result = jobResult(env, source.result);
  const counts = Object.entries(source.counts).map(([variable, unit]) => ({
    unit,
    count: optionalCount(env, variable),
  }));
  const known = counts.every(({ count }) => count !== null);
  if (result === "success" && !known) {
    throw new InputError(`${source.result} passed, but it reported no counts.`);
  }
  const found = known
    ? counts.map(({ unit, count }) => `${count} ${unit}`).join(", ")
    : "did not complete";
  return {
    text: `• *${source.name}*: ${ended(result)}, ${found}`,
    attention: result !== "success" || counts.some(({ count }) => count !== 0),
  };
}

function queueLine(env: Env): Line {
  const name = "• *Dependabot pull requests*:";
  if (jobResult(env, "QUEUE") !== "success") {
    return { text: `${name} not counted`, attention: true };
  }
  const open = optionalCount(env, "OPEN");
  const oldest = optionalCount(env, "OLDEST_DAYS");
  if (open === null || (open > 0 && oldest === null)) {
    throw new InputError("The Dependabot queue was counted, but a count is missing.");
  }
  if (oldest === null) {
    return { text: `${name} none open`, attention: false };
  }
  const overdue = oldest >= OVERDUE_DAYS;
  const age = `the oldest for ${oldest} days${overdue ? " (overdue)" : ""}`;
  return { text: `${name} ${open} open, ${age}`, attention: overdue };
}

export function buildMessage(env: Env): Message | { nothing: string } {
  const run = runContext(env);
  const lines = [...SOURCES.map((source) => sourceLine(env, source)), queueLine(env)];
  if (!lines.some(({ attention }) => attention)) {
    return { nothing: "Every scan completed and found nothing." };
  }
  return {
    what: "the security report",
    secretName: SECRET_NAME,
    notConfigured: "Set the security webhook to receive the report.",
    payload: {
      text: `Permit MCP security scan of ${codeSpan(run.branch)} needs attention. ${run.runUrl}`,
      blocks: [
        header(`:rotating_light: Permit MCP security scan of ${run.branch} needs attention`),
        section(lines.map(({ text }) => text).join("\n")),
        contextBlock(run),
      ],
      unfurl_links: false,
      unfurl_media: false,
    },
  };
}

export async function main(io: Io): Promise<number> {
  return runStep(io, async () => buildMessage(io.env));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.exitCode = await main(processIo());
}
