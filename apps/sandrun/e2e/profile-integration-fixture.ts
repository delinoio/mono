// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import {
  type AgentIntegration,
  AgentIntegrationSchema,
  AgentIntegrationService,
  ListAgentIntegrationsRequestSchema,
  ListAgentIntegrationsResponseSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  type CreateRunnerProfileRequest,
  CreateRunnerProfileRequestSchema,
  type UpdateRunnerProfileRequest,
  UpdateRunnerProfileRequestSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { MAX_PAGE_SIZE } from "../src/api.ts";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { createRequestHolds } from "./request-holds.ts";

export const PROFILE_INTEGRATION_FIXTURE = "sandrun.profileIntegrationFixture";
export const PROFILE_SAVE_FIXTURE = "sandrun.profileSaveFixture";

export function recordProfileSaves(base: Transport) {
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
      }
      return base.unary(method, ...args);
    },
  };
  return { transport, creates, updates };
}

export function pagedProfileIntegrations(
  base: Transport,
  mode: "codex" | "claude" | "missing",
) {
  const integrations = createClient(AgentIntegrationService, base);
  const updates: UpdateRunnerProfileRequest[] = [];
  const pageTokens: string[] = [];
  const continuations = createRequestHolds();
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      const signal = args[0];
      const request = create(method.input, args[3]);
      if (isMessage(request, UpdateRunnerProfileRequestSchema)) {
        updates.push(request);
      }
      const response = await base.unary(method, ...args);
      if (
        isMessage(request, ListAgentIntegrationsRequestSchema) &&
        isMessage(response.message, ListAgentIntegrationsResponseSchema)
      ) {
        // A Strict Mode remount can cancel a request before the fixture sees it.
        signal?.throwIfAborted();
        const token = request.pageToken;
        pageTokens.push(token);
        if (token !== "") {
          const fail = await continuations.hold(token, signal);
          if (fail)
            throw new ConnectError("Continuation failed", Code.Internal);
        }
        if (mode === "codex") {
          // Swap the two rows without changing the persisted profiles.
          const { integration } = await integrations.getAgentIntegration(
            {
              organizationId: request.organizationId,
              agentIntegrationId:
                token === ""
                  ? MOCK_IDS.claudeIntegration
                  : MOCK_IDS.codexIntegration,
            },
            { signal },
          );
          response.message.integrations = [integration!];
        } else if (mode === "missing" && token !== "") {
          response.message.integrations = [];
        }
      }
      return response;
    },
  };
  return {
    transport,
    updates,
    pageTokens,
    continuations: {
      active: continuations.active,
      release: continuations.release,
    },
  };
}

export function cyclingAgentIntegrations(
  base: Transport,
  mode: "repeat" | "cycle",
) {
  const pageTokens: string[] = [];
  const updates: UpdateRunnerProfileRequest[] = [];
  let firstPage: AgentIntegration[] = [];
  let repaired = false;

  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      const request = create(method.input, args[3]);
      if (isMessage(request, UpdateRunnerProfileRequestSchema)) {
        updates.push(request);
      }
      const response = await base.unary(method, ...args);
      if (
        isMessage(request, ListAgentIntegrationsRequestSchema) &&
        request.pageSize === MAX_PAGE_SIZE &&
        isMessage(response.message, ListAgentIntegrationsResponseSchema)
      ) {
        args[0]?.throwIfAborted();
        const { pageToken } = request;
        const { message } = response;
        pageTokens.push(pageToken);
        if (pageTokens.length > 8) {
          throw new Error("Too many agent integration page requests");
        }
        if (!repaired && pageToken === (mode === "repeat" ? "1" : "2")) {
          message.integrations.push(
            create(AgentIntegrationSchema, {
              agentIntegrationId: "fixture-rejected",
              name: "Rejected integration",
            }),
          );
          message.nextPageToken = "1";
        } else if (pageToken === "") {
          firstPage = message.integrations;
        } else if (pageToken === "1") {
          if (!repaired) {
            message.integrations = [...firstPage, ...message.integrations];
          }
          message.nextPageToken = "2";
        }
      }
      return response;
    },
  };

  return {
    transport,
    pageTokens,
    updates,
    repair() {
      repaired = true;
    },
  };
}
