// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  Kind,
  Mode,
  RunSchema,
  Status,
  StepSchema,
  WorkflowSchema,
} from "@delino/sandflow-protos/v1/sandflow_pb";

// The Console browser suite keeps the SandFlow library empty unless a test
// selects a run chain. Other suites rely on that empty library.
export const CHAIN_KEY = "sandflow-e2e-chain";

export type RunChain = "two" | "deep";

const ACME = "0193a000-0000-7000-8000-000000000001";
const workflowId = "0193a000-0000-7000-8000-000000001001";
const runId = "0193a000-0000-7000-8000-000000002001";
// Each chain nests the next operation under the previous ordinal. The deep
// chain has one manager, 11 completed timers and a final waiting event.
const timerCounts: Record<RunChain, number> = { two: 0, deep: 11 };

function stepsFor(chain: RunChain): MessageInitShape<typeof StepSchema>[] {
  const timers = Array.from({ length: timerCounts[chain] }, (_, i) => ({
    stepId: String(i + 2),
    name: `Timer ${i + 1}`,
    parentId: String(i + 1),
    kind: Kind.SLEEP,
    status: Status.SUCCEEDED,
  }));
  const eventOrdinal = timers.length + 2;
  return [
    {
      stepId: "1",
      name: "Manager",
      parentId: "",
      kind: Kind.MANAGER,
      status: Status.SUCCEEDED,
    },
    ...timers,
    {
      stepId: String(eventOrdinal),
      name: "Final event",
      parentId: String(eventOrdinal - 1),
      kind: Kind.EVENT,
      status: Status.WAITING,
    },
  ];
}

export function runFixture(chain: string | null): RunChain | null {
  return chain === "two" || chain === "deep" ? chain : null;
}

export function fixtureFor(chain: RunChain): {
  workflow: MessageInitShape<typeof WorkflowSchema>;
  run: MessageInitShape<typeof RunSchema>;
} {
  const workflow: MessageInitShape<typeof WorkflowSchema> = {
    workflowId,
    name: "Deep run",
    mode: Mode.GOAL,
    eventName: "proceed",
    organizationId: ACME,
  };
  const run: MessageInitShape<typeof RunSchema> = {
    runId,
    workflowId,
    status: Status.WAITING,
    organizationId: ACME,
    steps: stepsFor(chain),
  };
  return { workflow, run };
}
