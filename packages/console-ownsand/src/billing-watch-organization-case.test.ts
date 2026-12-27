// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { MutationObserver, QueryObserver } from "@tanstack/react-query";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import {
  BillingReason,
  ErrorDetailSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import { createQueryClient, watchBillingErrors } from "./api.ts";

const ORGANIZATION = "0192f7a0-1b2c-7d3e-8f40-0123456789ab";
const OTHER_ORGANIZATION = "0192f7a0-1b2c-7d3e-8f40-0123456789ac";

function statusKey(organizationId: string) {
  return createConnectQueryKey({
    schema: BillingService.method.getBillingStatus,
    input: { organizationId },
    cardinality: "finite",
  });
}

function billingRejection() {
  return new ConnectError(
    "the organization is blocked",
    Code.ResourceExhausted,
    undefined,
    [
      {
        desc: ErrorDetailSchema,
        value: create(ErrorDetailSchema, {
          billingReason: BillingReason.BLOCKED,
        }),
      },
    ],
  );
}

/**
 * Starts an uncached status read of `statusOrganizationId` that stays pending
 * until released, rejects a mutation of `mutationOrganizationId` with a
 * billing error, and returns how many status reads each organization started
 * once the rejection has been handled.
 */
async function rejectWhileReading(
  statusOrganizationId: string,
  mutationOrganizationId: string,
) {
  const queryClient = createQueryClient();
  const reads = new Map<string, number>();
  const releases: Array<() => void> = [];
  const observer = new QueryObserver(queryClient, {
    queryKey: statusKey(statusOrganizationId),
    queryFn: () => {
      const key = statusOrganizationId.toLowerCase();
      reads.set(key, (reads.get(key) ?? 0) + 1);
      return new Promise<string>((resolve) => {
        releases.push(() => resolve("allowed"));
      });
    },
    retry: false,
  });
  const unsubscribe = observer.subscribe(() => {});
  const stop = watchBillingErrors(queryClient);
  try {
    expect(reads.get(statusOrganizationId.toLowerCase())).toBe(1);
    await new MutationObserver(queryClient, {
      mutationFn: async (_variables: { organizationId: string }) => {
        throw billingRejection();
      },
      retry: false,
    })
      .mutate({ organizationId: mutationOrganizationId })
      .catch(() => undefined);
    // Let the cancellation settle and the invalidation start its read.
    await new Promise((resolve) => setTimeout(resolve, 50));
    return reads.get(statusOrganizationId.toLowerCase()) ?? 0;
  } finally {
    stop();
    unsubscribe();
    releases.forEach((release) => release());
    queryClient.clear();
  }
}

describe("billing rejection refresh across UUID spellings", () => {
  test("starts a fresh read for the same spelling", async () => {
    expect(await rejectWhileReading(ORGANIZATION, ORGANIZATION)).toBe(2);
  });

  test("starts a fresh read when the status key is upper case and the request is lower case", async () => {
    expect(
      await rejectWhileReading(ORGANIZATION.toUpperCase(), ORGANIZATION),
    ).toBe(2);
  });

  test("starts a fresh read when the status key is lower case and the request is upper case", async () => {
    expect(
      await rejectWhileReading(ORGANIZATION, ORGANIZATION.toUpperCase()),
    ).toBe(2);
  });

  test("keeps the pending read of a different organization", async () => {
    expect(await rejectWhileReading(OTHER_ORGANIZATION, ORGANIZATION)).toBe(1);
  });
});
