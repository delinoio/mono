// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  AgentIntegrationService,
  type UpdateAgentIntegrationRequest,
} from "@delino/sandrun-protos/v1/agent_integration_pb";

export const CREDENTIAL_REENTRY_FIXTURE = "sandrun-e2e-credential-reentry";

export function credentialReentryFixture(base: Transport) {
  const updates: string[][] = [];
  const fixture = {
    updates,
    rejectFirst: undefined as (() => void) | undefined,
  };
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (
        method.name ===
        AgentIntegrationService.method.updateAgentIntegration.name
      ) {
        const request = args[3] as UpdateAgentIntegrationRequest;
        updates.push(request.updateMask?.paths ?? []);
        if (updates.length === 1) {
          await new Promise<never>((_, reject) => {
            fixture.rejectFirst = () =>
              reject(
                new ConnectError(
                  "Integration update unavailable",
                  Code.Unavailable,
                ),
              );
          });
        }
      }
      return base.unary(method, ...args);
    },
  };
  return { transport, fixture };
}
