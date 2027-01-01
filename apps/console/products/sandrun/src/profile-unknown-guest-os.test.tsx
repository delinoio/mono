// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { GuestOs } from "@delino/sandrun-protos/v1/common_pb";
import {
  type ListRunnerProfilesResponse,
  RunnerProfileService,
  type UpdateRunnerProfileRequest,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  type MockInstance,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { screen, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport } from "./mock/mock-api.ts";
import { renderProfiles } from "./profile-test-support.tsx";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
} from "./test-support.tsx";

let queryClient: QueryClient | undefined;
let success: MockInstance;

beforeEach(() => {
  beforeEachConsoleTest();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
  success.mockRestore();
  await afterEachConsoleTest();
});

describe("runner profile with an unsupported guest OS", () => {
  test("focuses the guest OS field instead of blaming the workspace path, then saves after selecting Linux", async () => {
    const mock = createMockTransport();
    const updates: UpdateRunnerProfileRequest[] = [];
    let rewroteList = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          updates.push(args[3] as UpdateRunnerProfileRequest);
        }
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name &&
          !rewroteList
        ) {
          rewroteList = true;
          // A newer server can send a guest OS value that this console does not
          // define; the decoder leaves the enum value as its number.
          const { profiles } =
            response.message as unknown as ListRunnerProfilesResponse;
          for (const profile of profiles) {
            if (profile.name === "linux-check") {
              profile.guestOs = 999 as GuestOs;
              profile.workspacePath = "/workspace";
            }
          }
        }
        return response as never;
      },
    };
    queryClient = renderProfiles(transport);

    await click(
      await screen.findByRole("button", { name: "Edit linux-check" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-check",
    });
    const form = within(dialog);
    const guestOs = form.getByRole<HTMLButtonElement>("combobox", {
      name: "Guest OS",
    });
    const workspacePath = form.getByRole<HTMLInputElement>("textbox", {
      name: "Workspace path",
    });
    expect(guestOs.textContent).toContain("Select a guest OS");
    expect(workspacePath.value).toBe("/workspace");

    await click(form.getByRole("button", { name: "Save changes" }));
    expect(
      form.getByText("This guest OS is not supported. Select Linux or macOS."),
    ).toBeTruthy();
    expect(guestOs.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(guestOs);
    expect(workspacePath.getAttribute("aria-invalid")).toBeNull();
    expect(
      form.queryByText("Enter an absolute path, for example /home/dev/work."),
    ).toBeNull();
    expect(updates).toHaveLength(0);

    await click(guestOs);
    await click(await screen.findByRole("option", { name: "Linux" }));
    await click(form.getByRole("button", { name: "Save changes" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(updates).toHaveLength(1);
    expect(updates[0]?.profile?.guestOs).toBe(GuestOs.LINUX);
    expect(updates[0]?.profile?.workspacePath).toBe("/workspace");
    expect(updates[0]?.updateMask?.paths).toEqual(["guest_os", "base_image"]);
  });

  test("keeps the legacy Windows profile guest OS message and focus", async () => {
    const mock = createMockTransport();
    const updates: UpdateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          updates.push(args[3] as UpdateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    queryClient = renderProfiles(transport);

    await click(
      await screen.findByRole("button", { name: "Edit windows-dev" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit windows-dev",
    });
    const form = within(dialog);
    const guestOs = form.getByRole<HTMLButtonElement>("combobox", {
      name: "Guest OS",
    });
    const workspacePath = form.getByRole<HTMLInputElement>("textbox", {
      name: "Workspace path",
    });

    await click(form.getByRole("button", { name: "Save changes" }));
    expect(
      form.getByText(
        "Windows runner profiles are not supported yet. Select Linux or macOS.",
      ),
    ).toBeTruthy();
    expect(guestOs.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(guestOs);
    expect(workspacePath.getAttribute("aria-invalid")).toBeNull();
    expect(updates).toHaveLength(0);
  });
});
