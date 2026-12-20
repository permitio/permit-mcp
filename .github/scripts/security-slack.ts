import { pathToFileURL } from "node:url";
import {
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

export function buildWeeklyMessage(env: Env): Message | { nothing: string } {
  const run = runContext(env);
  const dependencies = jobResult(env, "DEPENDENCIES");
  const secrets = jobResult(env, "SECRETS");
  const queue = jobResult(env, "QUEUE");
  const open = optionalCount(env, "OPEN");
  const oldest = optionalCount(env, "OLDEST_DAYS");
  const high = optionalCount(env, "HIGH");
  const critical = optionalCount(env, "CRITICAL");
  const leaked = optionalCount(env, "LEAKS");
  if (queue === "success" && (open === null || (open > 0 && oldest === null))) {
    throw new InputError("Incomplete Dependabot queue.");
  }
  if (dependencies === "success" && (high === null || critical === null)) {
    throw new InputError("Missing Trivy results.");
  }
  if (secrets === "success" && leaked === null) throw new InputError("Missing Gitleaks results.");
  const failed = [dependencies, secrets, queue].some((result) => result !== "success");
  if (!failed && !high && !critical && !leaked) return { nothing: "All security checks passed." };
  const title = "Permit MCP security checks need attention";
  const age = oldest === null ? "" : `, oldest ${oldest} days${oldest > 7 ? " (overdue)" : ""}`;
  const audit =
    high === null || critical === null ? "no report" : `${critical} critical, ${high} high`;
  const findings = leaked === null ? "no report" : `${leaked} matches`;
  const prs = queue === "success" ? `${open} open${age}` : "queue unavailable";
  return {
    what: "the security report",
    secretName: SECRET_NAME,
    notConfigured: "Set the security webhook to receive the weekly report.",
    payload: {
      text: `${title}. ${run.runUrl}`,
      blocks: [
        header(title),
        section(
          `Trivy ${ended(dependencies)} · ${audit}\nGitleaks ${ended(secrets)} · ${findings}\nDependabot count ${ended(queue)} · ${prs}`,
        ),
        contextBlock(run),
      ],
      unfurl_links: false,
      unfurl_media: false,
    },
  };
}

export async function main(io: Io): Promise<number> {
  return runStep(io, async () => buildWeeklyMessage(io.env));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.exitCode = await main(processIo());
}
