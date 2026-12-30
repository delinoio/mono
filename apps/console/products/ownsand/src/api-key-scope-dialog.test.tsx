// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import {
  OrganizationService,
  type GetOrganizationResponse,
} from "@delino/ownsand-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

afterEach(() => {
  cleanup();
  toast.dismiss();
  document.body.replaceChildren();
});

describe("API key create dialog scope", () => {
  test.each([
    {
      scope: "Personal API keys",
      description:
        "This key belongs to you and is tied to your membership in this organization.",
    },
    {
      scope: "Organization",
      description: "This key belongs to the organization.",
    },
  ])(
    "describes ownership before submission in the $scope scope",
    async ({ scope, description }) => {
      const organizationId = MOCK_IDS.acme;
      const userId = "user-admin-jun";
      renderConsole("/orgs/studio/ownsand/api-keys", {
        mount: { organizationPath: "/orgs/studio", organizationId },
        transport: createMockTransport({ userId }),
        userId,
      });

      fireEvent.click(await screen.findByRole("radio", { name: scope }, WAIT));
      const create = screen.getByRole("button", { name: "Create API key" });
      await act(async () => {
        fireEvent.click(create);
      });

      const name = "Create an API key";
      await screen.findByRole("dialog", { name }, WAIT);
      expect(screen.getByRole("dialog", { name, description })).toBeTruthy();
    },
    2 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "stays closed when the caller role returns to admin",
    async () => {
      const organizationId = MOCK_IDS.acme;
      const userId = "user-admin-jun";
      const mock = createMockTransport({ userId });
      let callerRole = Role.ADMIN;
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          const response = await mock.unary(method, ...args);
          if (method.name !== "GetOrganization") return response;
          const { organization } = response.message as GetOrganizationResponse;
          if (organization?.organizationId !== organizationId) return response;
          return {
            ...response,
            message: {
              ...response.message,
              organization: { ...organization, callerRole },
            },
          };
        },
      };
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      });
      const refreshRole = async (role: Role) => {
        callerRole = role;
        await act(async () => {
          await queryClient.refetchQueries({
            queryKey: createConnectQueryKey({
              schema: OrganizationService.method.getOrganization,
              input: { organizationId },
              cardinality: "finite",
            }),
          });
        });
      };

      renderConsole("/orgs/studio/ownsand/api-keys", {
        mount: { organizationPath: "/orgs/studio", organizationId },
        transport,
        queryClient,
        userId,
      });
      const create = await screen.findByRole(
        "button",
        { name: "Create API key" },
        WAIT,
      );
      await act(async () => {
        fireEvent.click(create);
      });
      await screen.findByRole("dialog", {}, WAIT);

      // Losing the admin role retires the organization dialog.
      await refreshRole(Role.MEMBER);
      await screen.findByRole(
        "heading",
        { name: "Personal API keys", level: 1 },
        WAIT,
      );
      await waitFor(
        () => expect(screen.queryByRole("dialog")).toBeNull(),
        WAIT,
      );

      // Regaining it returns to the organization scope without the dialog.
      await refreshRole(Role.ADMIN);
      await screen.findByRole("heading", { name: "API keys", level: 1 }, WAIT);
      await act(async () => {});
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement?.closest("[role='dialog']") ?? null).toBe(
        null,
      );

      // A new request opens the dialog normally.
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
      });
      await screen.findByRole("dialog", {}, WAIT);
    },
    8 * WAIT.timeout + TEST_SETUP_MS,
  );
});
