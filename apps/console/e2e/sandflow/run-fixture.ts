// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Kind,
  MemorySchema,
  Mode,
  RunSchema,
  Status,
  StepSchema,
  WorkflowSchema,
} from "@delino/sandflow-protos/v1/sandflow_pb";

// The Console browser suite keeps the SandFlow library empty unless a test
// selects a run chain. Other suites rely on that empty library.
export const CHAIN_KEY = "sandflow-e2e-chain";
export const RUN_PICKER_KEY = "sandflow-e2e-run-picker";
export const RUN_PAGED_KEY = "sandflow-e2e-run-paged";
export const RUN_PICKER_IDS = [
  "0193a000-0000-7000-8000-000000000080",
  "0193a000-0000-7000-8000-000000000081",
] as const;

export const EVENT_SPACING_KEY = "sandflow-e2e-event-spacing";
export const LONG_SELECTIONS_KEY = "sandflow-e2e-long-selections";
export const SELECTION_REVISION_KEY = "sandflow-e2e-selection-revision";
export const SELECTION_PROFILE_KEY = "sandflow-e2e-selection-profile";
export const SELECTION_SAVES_KEY = "sandflow-e2e-selection-saves";
export const SELECTION_STARTS_KEY = "sandflow-e2e-selection-starts";
export const SELECTION_WORKFLOW_ID = "0193a000-0000-7000-8000-000000004001";
export const SELECTION_PROFILE_IDS = [
  "0193a000-0000-7000-8000-000000004101",
  "0193a000-0000-7000-8000-000000004102",
] as const;
export const SELECTION_PROFILE_NAMES = [
  "linux-runner-profile-0000000000000000001",
  "linux-runner-profile-0000000000000000002",
] as const;
export const SELECTION_EVENTS = [
  "release-pipeline-production-payments-service-east-cluster-check.test",
  "release-pipeline-production-payments-service-east-cluster-check.prod",
] as const;
export const MEMORY_KEY = "sandflow-e2e-memory";
export const MEMORY_DOCUMENT =
  "Current notes from the loaded document.\nKeep the revision history concise.";
export const EVENT_SPACING_WORKFLOWS = [
  {
    workflowId: "0193a000-0000-7000-8000-000000003001",
    name: "Release east",
    eventName: "release east",
  },
  {
    workflowId: "0193a000-0000-7000-8000-000000003002",
    name: "Release east double",
    eventName: "release  east",
  },
  {
    workflowId: "0193a000-0000-7000-8000-000000003003",
    name: "Release west",
    eventName: "release west",
  },
] as const;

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

export function runPickerFixture(): {
  workflow: MessageInitShape<typeof WorkflowSchema>;
  runs: MessageInitShape<typeof RunSchema>[];
} {
  const createdAt = timestampFromMs(1_700_000_000_000);
  const workflow: MessageInitShape<typeof WorkflowSchema> = {
    workflowId,
    name: "Run picker",
    mode: Mode.GOAL,
    organizationId: ACME,
  };
  return {
    workflow,
    runs: RUN_PICKER_IDS.map((id) => ({
      runId: id,
      workflowId,
      status: Status.PAUSED,
      organizationId: ACME,
      createdAt,
    })),
  };
}

export function runPagedFixture(): {
  workflow: MessageInitShape<typeof WorkflowSchema>;
  pages: MessageInitShape<typeof RunSchema>[][];
} {
  const workflow: MessageInitShape<typeof WorkflowSchema> = {
    workflowId: "0193a000-0000-7000-8000-000000001002",
    name: "Paged runs",
    mode: Mode.GOAL,
    organizationId: ACME,
  };
  const run = (index: number): MessageInitShape<typeof RunSchema> => ({
    runId: `0193a000-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
    workflowId: workflow.workflowId,
    status: Status.SUCCEEDED,
    organizationId: ACME,
    createdAt: timestampFromMs(1_700_000_000_000 + index * 1000),
    steps: [
      {
        stepId: "build",
        name: "Build",
        kind: Kind.COMMAND,
        status: Status.SUCCEEDED,
      },
    ],
  });
  return {
    workflow,
    pages: [
      Array.from({ length: 20 }, (_, index) => run(index)),
      Array.from({ length: 3 }, (_, index) => run(20 + index)),
    ],
  };
}

export function eventSpacingFixture(): MessageInitShape<
  typeof WorkflowSchema
>[] {
  return EVENT_SPACING_WORKFLOWS.map((workflow) => ({
    ...workflow,
    mode: Mode.GOAL,
    organizationId: ACME,
  }));
}
export function longSelectionProfiles(): {
  runnerProfileId: string;
  name: string;
}[] {
  return SELECTION_PROFILE_IDS.map((runnerProfileId, index) => ({
    runnerProfileId,
    name: SELECTION_PROFILE_NAMES[index]!,
  }));
}

export function longSelectionWorkflow(
  revision: number,
  runnerProfileId = "",
): MessageInitShape<typeof WorkflowSchema> {
  return {
    workflowId: SELECTION_WORKFLOW_ID,
    name: "Long selections",
    revision,
    source: "Check the release",
    mode: Mode.GOAL,
    organizationId: ACME,
    runnerProfileId,
    eventName: revision <= 1 ? SELECTION_EVENTS[0] : SELECTION_EVENTS[1],
  };
}

export function memoryFixture(): MessageInitShape<typeof MemorySchema>[] {
  return [
    {
      revision: 1,
      markdown: MEMORY_DOCUMENT,
      createdAt: timestampFromMs(1_700_000_000_000),
    },
  ];
}
