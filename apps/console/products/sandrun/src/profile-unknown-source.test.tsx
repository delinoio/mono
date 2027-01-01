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
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport } from "./mock/mock-api.ts";
import { renderProfiles } from "./profile-test-support.tsx";

let queryClient: QueryClient | undefined;
let success: MockInstance;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  success.mockRestore();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

describe("runner profile with an unknown source", () => {
  test("shows the source as unknown and requires a recognized source to save", async () => {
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
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          // A newer server can send a source variant that this console does not
          // define; the decoder leaves the oneof unset.
          const { profiles } =
            response.message as unknown as ListRunnerProfilesResponse;
          for (const profile of profiles) {
            if (profile.name === "linux-build") {
              profile.source = { case: undefined };
            }
          }
        }
        return response as never;
      },
    };
    queryClient = renderProfiles(transport);

    const card = (
      await screen.findByLabelText("runs-on label of linux-build")
    ).closest("li")!;
    const summary = card.querySelector(".profile-spec-summary")!;
    expect(summary.textContent).toContain("Unknown source");
    expect(summary.textContent).not.toContain("Base image");

    await click(within(card).getByRole("button", { name: "Edit linux-build" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const source = form.getByRole("combobox", { name: "Source" });
    expect(source.textContent).toContain("Select a source");
    expect(source.textContent).not.toContain("OwnSand base image");

    await click(form.getByRole("button", { name: "Save changes" }));
    expect(form.getByText("Select a source.")).toBeTruthy();
    expect(updates).toHaveLength(0);

    await click(source);
    await click(
      await screen.findByRole("option", {
        name: "OwnSand base image of the guest OS",
      }),
    );
    await click(form.getByRole("button", { name: "Save changes" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(updates).toHaveLength(1);
    expect(updates[0]?.profile?.source).toEqual({
      case: "baseImage",
      value: GuestOs.LINUX,
    });
    expect(updates[0]?.updateMask?.paths).toEqual(["base_image"]);
  });
});
