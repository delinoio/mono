// SPDX-License-Identifier: Apache-2.0
// A rejected device limits save moves the keyboard focus to the invalid field
// and scrolls it into view. Otherwise the inline error pushes the focused Save
// limits button below a short viewport.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import type { DeviceLimitsInput } from "@delino/ownsand-protos/v1/common_pb";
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

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };
const BUILD_BOX = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;
const DISK_ERROR =
  "Disk limit must be a whole number from 0 to 9223372036854775807.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/** Collects the scroll requests that the page makes. */
function spyScroll() {
  const scrolls: { target: Element; options?: ScrollIntoViewOptions }[] = [];
  const original = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function (
    options?: ScrollIntoViewOptions,
  ) {
    scrolls.push({ target: this, options });
  };
  return {
    scrolls,
    restore() {
      Element.prototype.scrollIntoView = original;
    },
  };
}

function diskInput() {
  return screen.getByLabelText("Disk limit (GiB)") as HTMLInputElement;
}

describe("device limits save focus", () => {
  test(
    "a rejected save focuses the invalid disk field and scrolls it into view",
    async () => {
      const replaced: DeviceLimitsInput[] = [];
      const mock = createMockTransport();
      const transport: Transport = {
        ...mock,
        unary(method, ...rest) {
          if (method.name === "ReplaceDeviceLimits") {
            replaced.push((rest[3] as { limits: DeviceLimitsInput }).limits);
          }
          return mock.unary(method, ...rest);
        },
      };
      renderConsole(BUILD_BOX, { transport });
      await waitFor(() => expect(diskInput().value).toBe("500"), WAIT);
      const disk = diskInput();
      const save = screen.getByRole("button", { name: "Save limits" });
      const scroll = spyScroll();
      try {
        await act(async () => {
          fireEvent.input(disk, { target: { value: "-1" } });
          fireEvent.blur(disk);
        });
        await act(async () => {
          save.focus();
          fireEvent.click(save);
        });
        await waitFor(
          () => expect(disk.getAttribute("aria-invalid")).toBe("true"),
          WAIT,
        );
        await waitFor(() => expect(disk.value).toBe("-1"), WAIT);
        await waitFor(() => expect(document.activeElement).toBe(disk), WAIT);
        expect(scroll.scrolls).toContainEqual({
          target: disk,
          options: { block: "center" },
        });
        expect(screen.getAllByText(DISK_ERROR).length).toBeGreaterThan(0);
        expect(replaced).toHaveLength(0);

        // A repeated rejected save from Save moves the focus again.
        await act(async () => {
          save.focus();
          fireEvent.click(save);
        });
        await waitFor(() => expect(document.activeElement).toBe(disk), WAIT);
        expect(replaced).toHaveLength(0);
      } finally {
        scroll.restore();
      }
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
});
