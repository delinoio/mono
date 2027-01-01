// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  type CreateRunnerProfileRequest,
  CreateRunnerProfileRequestSchema,
  type UpdateRunnerProfileRequest,
  UpdateRunnerProfileRequestSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
export const PROFILE_SAVE_FIXTURE = "sandrun.profileSaveFixture";

export function recordProfileSaves(base: Transport, failUpdates = false) {
  const creates: CreateRunnerProfileRequest[] = [];
  const updates: UpdateRunnerProfileRequest[] = [];
  const transport: Transport = {
    ...base,
    unary(method, ...args) {
      const request = create(method.input, args[3]);
      if (isMessage(request, CreateRunnerProfileRequestSchema)) {
        creates.push(request);
      }
      if (isMessage(request, UpdateRunnerProfileRequestSchema)) {
        updates.push(request);
        if (failUpdates) {
          return Promise.reject(
            new ConnectError(
              "Simulated runner profile update failure.",
              Code.Unavailable,
            ),
          );
        }
      }
      return base.unary(method, ...args);
    },
  };
  return { transport, creates, updates };
}
