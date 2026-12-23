// SPDX-License-Identifier: Apache-2.0

import { Code, createClient } from "@connectrpc/connect";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { expect, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

test.each([
  "r1:bogus",
  // A UUID that is not version 7.
  "r1:0193b000-0000-4000-8000-0000000000f1",
  // Runner IDs are canonical lowercase text.
  `r1:${MOCK_IDS.busyRunner.toUpperCase()}`,
  `r1:${MOCK_IDS.busyRunner} `,
  `r1:${MOCK_IDS.busyRunner}\n`,
])("rejects the malformed active runner cursor %j", async (pageToken) => {
  const work = createClient(WorkService, createMockTransport());

  await expect(
    work.listRunners({ organizationId: MOCK_IDS.acme, pageToken }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid page_token",
  });
});
