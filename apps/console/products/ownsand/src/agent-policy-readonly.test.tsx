// SPDX-License-Identifier: Apache-2.0
// When the agent version policy form becomes read-only (the caller's role
// loses the policy permission), it shows the saved policy, never an unsaved
// draft. Regaining edit access starts from the saved policy.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport, UnaryResponse } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import type { UpdateAgentVersionPolicyRequest } from "@delino/ownsand-protos/v1/device_pb";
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
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings`;
const WAIT = { timeout: 10_000 };
const PIN = "Pin a version";
const DEFAULT = "Follow the default version";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** A control plane whose `callerRole` can change behind the page's back. */
function start() {
  const mock = createMockTransport();
  const server = { role: Role.OWNER };
  const saves: UpdateAgentVersionPolicyRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "UpdateAgentVersionPolicy") {
        saves.push(rest[3] as UpdateAgentVersionPolicyRequest);
      }
      const response = await mock.unary(method, ...rest);
      if (method.name === "GetOrganization") {
        const { organization } = response.message as GetOrganizationResponse;
        if (organization?.organizationId !== MOCK_IDS.acme) return response;
        return {
          ...response,
          message: {
            ...response.message,
            organization: { ...organization, callerRole: server.role },
          },
        } as UnaryResponse<never, never>;
      }
      return response;
    },
  };
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  renderConsole(SETTINGS, { transport, queryClient });
  const refetchRole = async () => {
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: createConnectQueryKey({
          schema: OrganizationService.method.getOrganization,
          input: { organizationId: MOCK_IDS.acme },
          cardinality: "finite",
        }),
      });
    });
  };
  return { server, saves, refetchRole };
}

const selected = (label: string) =>
  screen.getByRole("radio", { name: label }).getAttribute("aria-checked");

const disabled = (label: string) => {
  const radio = screen.getByRole("radio", { name: label });
  return (
    radio.hasAttribute("disabled") ||
    radio.getAttribute("aria-disabled") === "true"
  );
};

describe("agent version policy form without the policy permission", () => {
  test(
    "shows the saved policy and regains edit access from it",
    async () => {
      const { server, saves, refetchRole } = start();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("radio", { name: PIN }));
      });
      const field = () =>
        screen.getByLabelText("Pinned version") as HTMLInputElement;
      await act(async () => {
        fireEvent.input(field(), { target: { value: "9.9.9" } });
        fireEvent.blur(field());
      });
      expect(field().value).toBe("9.9.9");

      server.role = Role.MEMBER;
      await refetchRole();
      await waitFor(() => {
        expect(
          screen.queryByRole("button", { name: "Save policy" }),
        ).toBeNull();
        expect(selected(DEFAULT)).toBe("true");
      }, WAIT);
      expect(screen.queryByLabelText("Pinned version")).toBeNull();
      expect(disabled(DEFAULT)).toBe(true);

      server.role = Role.OWNER;
      await refetchRole();
      await screen.findByRole("button", { name: "Save policy" }, WAIT);
      expect(selected(DEFAULT)).toBe("true");
      expect(selected(PIN)).toBe("false");
      expect(screen.queryByLabelText("Pinned version")).toBeNull();
      expect(saves).toHaveLength(0);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "drops a blank-version warning when the role loses the permission",
    async () => {
      const { server, saves, refetchRole } = start();
      await screen.findByRole("radio", { name: DEFAULT }, WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("radio", { name: PIN }));
      });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Save policy" }));
      });
      expect(
        screen.getByRole("textbox", {
          name: "Pinned version",
          description: (d) => d.includes("Enter the agent version to pin"),
        }),
      ).toBeTruthy();

      server.role = Role.MEMBER;
      await refetchRole();
      await waitFor(() => expect(selected(DEFAULT)).toBe("true"), WAIT);
      server.role = Role.OWNER;
      await refetchRole();
      await screen.findByRole("button", { name: "Save policy" }, WAIT);
      await act(async () => {
        fireEvent.click(screen.getByRole("radio", { name: PIN }));
      });
      expect(screen.queryByText(/Enter the agent version to pin/)).toBeNull();
      expect(saves).toHaveLength(0);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});
