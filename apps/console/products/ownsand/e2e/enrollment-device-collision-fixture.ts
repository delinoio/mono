// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import { EnrollmentTokenState } from "@delino/ownsand-protos/v1/common_pb";
import { EnrollmentTokenSchema } from "@delino/ownsand-protos/v1/device_pb";

/** The session flag that selects the colliding enrollment device fixture. */
export const ENROLLMENT_DEVICE_COLLISION_FIXTURE =
  "ownsand-e2e-enrollment-device-collision";

/** Two device UUIDs that share their first 8 and last 4 characters. */
export const FIRST_COLLIDING_DEVICE_ID = "0194026a-0000-7000-8000-000000009999";
export const SECOND_COLLIDING_DEVICE_ID =
  "0194026a-1111-7000-8000-000000009999";

export const FIRST_COLLIDING_TOKEN_ID = "0194993a-5800-7000-8000-000000000011";
export const SECOND_COLLIDING_TOKEN_ID = "0194993a-5800-7000-8000-000000000012";
export const FIRST_PENDING_TOKEN_ID = "0194993a-5800-7000-8000-000000000013";
export const SECOND_PENDING_TOKEN_ID = "0194993a-5800-7000-8000-000000000014";
export const PENDING_TOKEN_PREFIX = "ose_12ab";

/**
 * A control plane that lists two used enrollment tokens whose device IDs share
 * the same abbreviation and two pending tokens with a shared token prefix.
 */
export function enrollmentDeviceCollisionTransport(base: Transport): Transport {
  return {
    ...base,
    async unary(method, ...args) {
      const response = await base.unary(method, ...args);
      if (method.name !== "ListEnrollmentTokens") return response;
      const { organizationId } = args[3] as { organizationId: string };
      const createdAtMs = Date.now();
      const createTime = timestampFromMs(createdAtMs);
      const expireTime = timestampFromMs(createdAtMs + 60 * 60 * 1000);
      const used = (
        enrollmentTokenId: string,
        deviceId: string,
        tokenPrefix: string,
      ) =>
        create(EnrollmentTokenSchema, {
          organizationId,
          enrollmentTokenId,
          state: EnrollmentTokenState.USED,
          createTime,
          expireTime,
          useTime: createTime,
          deviceId,
          tokenPrefix,
        });
      const pending = (enrollmentTokenId: string) =>
        create(EnrollmentTokenSchema, {
          organizationId,
          enrollmentTokenId,
          state: EnrollmentTokenState.PENDING,
          createTime,
          expireTime,
          tokenPrefix: PENDING_TOKEN_PREFIX,
        });
      const tokens = [
        used(FIRST_COLLIDING_TOKEN_ID, FIRST_COLLIDING_DEVICE_ID, "ose_11aa"),
        used(SECOND_COLLIDING_TOKEN_ID, SECOND_COLLIDING_DEVICE_ID, "ose_22bb"),
        pending(FIRST_PENDING_TOKEN_ID),
        pending(SECOND_PENDING_TOKEN_ID),
      ];
      return {
        ...response,
        message: {
          ...response.message,
          tokens,
          nextPageToken: "",
        },
      } as typeof response;
    },
  };
}
