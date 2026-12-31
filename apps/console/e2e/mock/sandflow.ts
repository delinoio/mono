// SPDX-License-Identifier: Apache-2.0
import { Kind, Mode, Status } from "@delino/sandflow-protos/v1/sandflow_pb";
import { MOCK_IDS } from "../../products/ownsand/src/mock/mock-api.ts";

// Browser-only fixture key that replaces the empty SandFlow mock library with
// one workflow and a 20-step nested run waiting for event data.
export const NESTED_EVENT_FIXTURE_KEY = "sandflow.e2e-nested-event-run";
export const NESTED_EVENT_WORKFLOW_ID = "0194d000-0000-7000-8000-000000000001";
export const NESTED_EVENT_RUN_ID = "0194d100-0000-7000-8000-000000000001";
export const NESTED_EVENT_STEP_COUNT = 20;

export function nestedEventFixture() {
  const workflow = {
    workflowId: NESTED_EVENT_WORKFLOW_ID,
    name: "Nested event",
    mode: Mode.GOAL,
    revision: 1,
  };
  const steps = Array.from({ length: NESTED_EVENT_STEP_COUNT }, (_, index) => {
    const number = index + 1;
    const waiting = number === NESTED_EVENT_STEP_COUNT;
    return {
      stepId: `step-${number}`,
      name: waiting ? "Wait for event" : `Step ${number}`,
      parentId: number === 1 ? "" : `step-${number - 1}`,
      kind: waiting ? Kind.EVENT : Kind.COMMAND,
      status: waiting ? Status.WAITING : Status.SUCCEEDED,
    };
  });
  const run = {
    runId: NESTED_EVENT_RUN_ID,
    workflowId: NESTED_EVENT_WORKFLOW_ID,
    status: Status.RUNNING,
    organizationId: MOCK_IDS.acme,
    steps,
  };
  return { workflow, run };
}
