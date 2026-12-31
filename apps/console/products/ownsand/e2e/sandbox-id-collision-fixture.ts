// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  type ListSandboxesResponse,
  SandboxSchema,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

/** The session flag that selects the colliding sandbox ID fixture. */
export const SANDBOX_ID_COLLISION_FIXTURE = "ownsand-e2e-sandbox-id-collision";

/** Two running sandboxes whose shortened ID text is identical. */
export const FIRST_COLLIDING_SANDBOX_ID =
  "01999aaa-bbbb-7ccc-8ddd-000000010000";
export const SECOND_COLLIDING_SANDBOX_ID =
  "01999aaa-bbbb-7ccc-8ddd-000000020000";

/**
 * A control plane that lists two running sandboxes whose IDs share the first
 * 8 and last 4 characters, so the sandbox list must show distinct links.
 */
export function sandboxIdCollisionTransport(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListSandboxes") return response;
      const { sandboxes } = response.message as ListSandboxesResponse;
      const running = sandboxes.find(
        (sandbox) => sandbox.sandboxId === MOCK_IDS.runningSandbox,
      );
      if (running === undefined) return response;
      const first = clone(SandboxSchema, running);
      first.sandboxId = FIRST_COLLIDING_SANDBOX_ID;
      const second = clone(SandboxSchema, running);
      second.sandboxId = SECOND_COLLIDING_SANDBOX_ID;
      return {
        ...response,
        message: {
          ...response.message,
          sandboxes: [first, second],
        },
      } as typeof response;
    },
  };
}
