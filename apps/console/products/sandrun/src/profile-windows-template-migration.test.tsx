// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { GuestOs } from "@delino/sandrun-protos/v1/common_pb";
import {
  RunnerProfileService,
  type UpdateRunnerProfileRequest,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  settle,
  type,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

const WINDOWS_TEMPLATE = "0193a000-0000-7000-8000-0000000000c9";
const LINUX_TEMPLATE = "0193a000-0000-7000-8000-0000000000cb";
const INHERITED_TEMPLATE_ERROR =
  "The inherited Windows template does not match the selected guest OS. Select a base image or enter a template ID for the selected guest OS.";

async function selectProfileOption(
  form: HTMLElement,
  name: string,
  option: string,
) {
  await click(within(form).getByRole("combobox", { name }));
  await click(await screen.findByRole("option", { name: option }));
}

describe("legacy Windows template profile migration", () => {
  test("requires a compatible source when the guest OS changes and keeps the inherited Windows template", async () => {
    const mock = createMockTransport();
    const updates: UpdateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          const request = args[3] as UpdateRunnerProfileRequest;
          updates.push(request);
          // Mirror the active-link template check of the control plane: the
          // inherited Windows template cannot match a Linux guest OS.
          const source = request.profile?.source;
          if (
            source?.case === "ownsandTemplateId" &&
            source.value === WINDOWS_TEMPLATE
          ) {
            throw new ConnectError(
              "invalid source.ownsand_template_id: the template's guest OS does not match guest_os",
              Code.InvalidArgument,
            );
          }
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    const row = (await screen.findByText(/^windows-dev · /)).closest("li")!;
    await click(within(row).getByRole("button", { name: "Edit windows-dev" }));
    const dialog = screen.getByRole("dialog", { name: "Edit windows-dev" });
    const form = within(dialog);
    await selectProfileOption(dialog, "Guest OS", "Linux");
    await type(form.getByRole("textbox", { name: "Workspace path" }), "/linux");

    // The inherited Windows template stays selected and the first save is
    // blocked with a field error before any update request is sent.
    const template = form.getByRole<HTMLInputElement>("textbox", {
      name: "Template ID",
    });
    expect(template.value).toBe(WINDOWS_TEMPLATE);
    await click(form.getByRole("button", { name: "Save changes" }));
    await settle();
    expect(updates).toHaveLength(0);
    expect(form.getByText(INHERITED_TEMPLATE_ERROR)).toBeTruthy();
    expect(template.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(template);
    expect(screen.getByRole("dialog", { name: "Edit windows-dev" })).toBe(
      dialog,
    );

    // A replacement template ID for the selected guest OS clears the error
    // and saves the source with the guest OS and workspace changes.
    await type(template, LINUX_TEMPLATE);
    expect(form.queryByText(INHERITED_TEMPLATE_ERROR)).toBeNull();
    await click(form.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(updates).toHaveLength(1);
    expect(updates[0]?.profile?.guestOs).toBe(GuestOs.LINUX);
    expect(updates[0]?.profile?.workspacePath).toBe("/linux");
    expect(updates[0]?.profile?.source).toEqual({
      case: "ownsandTemplateId",
      value: LINUX_TEMPLATE,
    });
    expect(updates[0]?.updateMask?.paths).toEqual(
      expect.arrayContaining([
        "guest_os",
        "workspace_path",
        "ownsand_template_id",
      ]),
    );
    expect(
      await screen.findByText(/^windows-dev · Dev session · Linux/),
    ).toBeTruthy();
  });
});
