// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  ApiKeySchema,
  ApiKeyService,
} from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState, Role } from "@delino/sandrun-protos/v1/common_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  type,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("newly confirmed personal API key", () => {
  test("stays visible when the first list refresh fails and after retry", async () => {
    const mock = createMockTransport();
    const organizationApi = createClient(OrganizationService, mock);
    const apiKeysApi = createClient(ApiKeyService, mock);
    const confirmed = create(ApiKeySchema, {
      apiKeyId: "0193b000-0000-7000-8000-0000000000a1",
      organizationId: MOCK_IDS.acme,
      name: "deploy-bot",
      displayPrefix: "sandrun_new1",
      state: ApiKeyState.ACTIVE,
      createdAt: timestampFromMs(Date.now()),
    });
    let listReads = 0;
    let createReads = 0;
    const fixture = createRouterTransport((router) => {
      router.service(OrganizationService, {
        async getOrganization(request) {
          const { organization } =
            await organizationApi.getOrganization(request);
          if (!organization) throw new Error("Missing fixture organization");
          return {
            organization: { ...organization, callerRole: Role.MEMBER },
          };
        },
      });
      router.service(ApiKeyService, {
        listApiKeys() {
          listReads += 1;
          if (listReads === 1) return { apiKeys: [], nextPageToken: "" };
          if (listReads === 2) {
            throw new ConnectError("List refresh failed", Code.Internal);
          }
          return { apiKeys: [confirmed], nextPageToken: "" };
        },
        async createApiKey(request) {
          createReads += 1;
          const response = await apiKeysApi.createApiKey(request);
          return { apiKey: confirmed, secret: response.secret };
        },
      });
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return [
          OrganizationService.method.getOrganization.name,
          ApiKeyService.method.listApiKeys.name,
          ApiKeyService.method.createApiKey.name,
        ].includes(method.name)
          ? fixture.unary(method, ...args)
          : mock.unary(method, ...args);
      },
    };

    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    expect(await screen.findByText("No personal API keys")).toBeTruthy();

    await click(screen.getByRole("button", { name: "Create API key" }));
    const form = within(
      await screen.findByRole("dialog", {
        name: "Create a personal API key",
      }),
    );
    await type(form.getByRole("textbox", { name: "Name" }), "deploy-bot");
    await click(form.getByRole("button", { name: "Create key" }));

    const secretDialog = within(
      await screen.findByRole("dialog", {
        name: "Your new personal API key",
      }),
    );
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    await click(secretDialog.getByRole("button", { name: "Done" }));

    const list = within(
      await screen.findByRole("list", { name: "Personal API keys" }),
    );
    expect(list.getByText("deploy-bot · Active")).toBeTruthy();
    expect(list.getByText("sandrun_new1…")).toBeTruthy();
    expect(screen.queryByText("No personal API keys")).toBeNull();
    expect(listReads).toBe(2);
    expect(createReads).toBe(1);

    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(screen.getAllByText("deploy-bot · Active")).toHaveLength(1);
    expect(screen.queryByText("No personal API keys")).toBeNull();
    expect(listReads).toBe(3);
    expect(createReads).toBe(1);
  });
});
