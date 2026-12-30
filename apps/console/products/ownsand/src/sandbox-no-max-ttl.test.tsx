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

test(
  "restores the complete draft after cancel and reopen",
  async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`);
    const open = async () => {
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Create sandbox" }),
        );
      });
      await settle(60);
      return screen.findByRole("dialog", { name: "Create a sandbox" });
    };
    const dialog = await open();
    const field = (name: string) =>
      within(dialog).getByLabelText(name) as HTMLInputElement;

    await act(async () => {
      fireEvent.input(field("vCPUs"), { target: { value: "7" } });
      fireEvent.input(field("Memory (MiB)"), { target: { value: "10000" } });
      fireEvent.click(
        within(dialog).getByRole("checkbox", { name: "No maximum TTL" }),
      );
      fireEvent.input(within(dialog).getByLabelText("Labels"), {
        target: { value: "task=ai-8317" },
      });
    });

    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull(), WAIT);

    const reopened = await open();
    expect(
      (within(reopened).getByLabelText("vCPUs") as HTMLInputElement).value,
    ).toBe("7");
    expect(
      (within(reopened).getByLabelText("Memory (MiB)") as HTMLInputElement)
        .value,
    ).toBe("10,000");
    expect(
      within(reopened)
        .getByRole("checkbox", { name: "No maximum TTL" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      (within(reopened).getByLabelText("Labels") as HTMLTextAreaElement).value,
    ).toBe("task=ai-8317");
  },
  3 * WAIT.timeout + TEST_SETUP_MS,
);
