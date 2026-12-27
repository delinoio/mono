// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { type Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle, TEST_SETUP_MS } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/** Reads the text of the `<dd>` that follows the `<dt>` named `term`. */
function detailText(term: string): string | null | undefined {
  return screen.getByText(term).nextElementSibling?.textContent;
}

test(
  "creates a sandbox without a maximum TTL and shows that it has no limit",
  async () => {
    const mock = createMockTransport();
    const requests: CreateSandboxRequest[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }),
      );
    });
    await settle(60);
    const dialog = await screen.findByRole("dialog", {
      name: "Create a sandbox",
    });
    const field = (name: string) =>
      within(dialog).getByLabelText(name) as HTMLInputElement;
    const submit = async () => {
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      });
      await settle(60);
    };

    const checkbox = within(dialog).getByRole("checkbox", {
      name: "No maximum TTL",
    });
    expect(checkbox.getAttribute("aria-checked")).toBe("false");
    await act(async () => {
      fireEvent.click(checkbox);
    });
    expect(checkbox.getAttribute("aria-checked")).toBe("true");
    expect(field("Maximum TTL (hours)").disabled).toBe(true);

    // The idle TTL has its own 7-day limit without a maximum TTL.
    const idle = field("Idle TTL (minutes)");
    await act(async () => {
      fireEvent.input(idle, { target: { value: "10081" } });
    });
    await submit();
    expect(dialog.textContent).toContain(
      "Without a maximum TTL, the idle TTL cannot exceed 7 days (10,080 minutes).",
    );
    expect(requests).toHaveLength(0);

    await act(async () => {
      fireEvent.input(idle, { target: { value: "10080" } });
    });
    await submit();
    await waitFor(() => expect(requests).toHaveLength(1), WAIT);
    expect(requests[0]!.maxTtl).toBeUndefined();
    expect(requests[0]!.idleTtl?.seconds).toBe(604_800n);

    await screen.findByText("Maximum deadline", undefined, WAIT);
    expect(detailText("Idle TTL")).toBe("7 d");
    expect(detailText("Maximum TTL")).toBe("No limit");
    expect(detailText("Maximum deadline")).toBe("No limit");
  },
  3 * WAIT.timeout + TEST_SETUP_MS,
);
