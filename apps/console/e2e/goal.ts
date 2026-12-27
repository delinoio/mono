// SPDX-License-Identifier: Apache-2.0
import { codex } from "@e2e-dev/acp";
import type { E2EConfig } from "e2e";
import { explore } from "e2e/runner";

export async function runGoal({
  root,
  area,
  model,
  reasoningEffort,
  session,
  goal,
  config,
  system,
  timeoutMs = 300000,
}: {
  root: string;
  area: string;
  model: string;
  reasoningEffort: string;
  session?: string;
  goal: string;
  config: E2EConfig;
  system: string;
  timeoutMs?: number;
}) {
  const result = await explore({
    cwd: root,
    session,
    goal,
    maxSteps: 5,
    timeoutMs,
    onEvent(event) {
      if (event.type !== "explore") return;
      if (event.progress.phase === "step-started")
        console.log(area, event.progress.step.index, event.progress.step.title);
      if (event.progress.phase === "finding") process.send?.(event.progress);
    },
    config: {
      ...config,
      agents: {
        default: {
          executor: codex({
            model,
            reasoningEffort,
            system: "Write findings and summaries in English. " + system,
            env: {
              CODEX_API_KEY: "",
              OPENAI_API_KEY: "",
              DEFAULT_AUTH_REQUEST: "",
            },
          }),
        },
      },
    },
  });
  console.log(
    area,
    result.status,
    result.explore.ended,
    result.explore.steps.length,
    "steps",
    result.explore.findings.length,
    "findings",
  );
  process.exitCode = result.exitCode;
}
