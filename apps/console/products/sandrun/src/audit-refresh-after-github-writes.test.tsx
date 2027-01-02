// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  AuditAction,
  type ListAuditEventsResponse,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { QUERY_STALE_TIME_MS } from "./api.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  settle,
} from "./test-support.tsx";

let success: ReturnType<typeof rs.spyOn>;
let failure: ReturnType<typeof rs.spyOn>;

beforeEach(() => {
  beforeEachConsoleTest();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
  failure = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  success.mockRestore();
  failure.mockRestore();
  await afterEachConsoleTest();
});

async function open(page: string) {
  await act(async () => {
    window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/${page}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle();
}

/**
 * Serves the mock API with an empty Audit list until a GitHub management write
 * succeeds. Later Audit reads hold only the event of that write.
 */
function transportWithEmptyAudit(method: string, action: AuditAction) {
  const mock = createMockTransport({ fillAcmeRoster: false });
  let changed = false;
  const transport: Transport = {
    ...mock,
    async unary(requestMethod, ...args) {
      const response = await mock.unary(requestMethod, ...args);
      if (requestMethod.name === "ListAuditEvents") {
        const audit = response.message as ListAuditEventsResponse;
        audit.events = changed
          ? audit.events.filter((event) => event.action === action)
          : [];
        audit.nextPageToken = "";
      } else if (requestMethod.name === method) {
        changed = true;
      }
      return response;
    },
  };
  return transport;
}

const WRITES = [
  {
    method: "UpdateGitHubInstallation",
    action: AuditAction.GITHUB_INSTALLATION_UPDATED,
    label: "GitHub installation updated",
    submit: async () => {
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(
        within(installation).getByRole("button", {
          name: "Change runner group for acme-robotics",
        }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Change the runner group for acme-robotics",
      });
      await click(
        await within(dialog).findByRole("combobox", { name: "Runner group" }),
      );
      await click(
        await screen.findByRole("option", {
          name: "sandrun-private · selected",
        }),
      );
      await click(within(dialog).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(dialog.isConnected).toBe(false));
    },
  },
  {
    method: "UnlinkGitHubInstallation",
    action: AuditAction.GITHUB_INSTALLATION_UNLINKED,
    label: "GitHub installation unlinked",
    submit: async () => {
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(within(installation).getByRole("button", { name: "Unlink" }));
      const dialog = await screen.findByRole("alertdialog", {
        name: "Unlink acme-robotics?",
      });
      await click(within(dialog).getByRole("button", { name: "Unlink" }));
      await waitFor(() =>
        expect(screen.queryByText("acme-robotics · Active")).toBeNull(),
      );
    },
  },
] as const;

describe.each(WRITES)("Audit after $method", (write) => {
  test("shows the event on return to an empty Audit list", async () => {
    const transport = transportWithEmptyAudit(write.method, write.action);
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, {
      transport,
      staleTime: QUERY_STALE_TIME_MS,
    });
    await screen.findByText("No audit events");

    await open("integrations");
    await write.submit();
    await open("audit");

    const table = await screen.findByRole("table", { name: "Audit events" });
    expect(await within(table).findByText(write.label)).toBeTruthy();
    expect(
      within(table)
        .getAllByRole("row")
        .slice(1)
        .map((row) => within(row).getAllByRole("cell")[1]!.textContent),
    ).toEqual([write.label]);
  });
});
