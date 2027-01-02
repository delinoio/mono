// SPDX-License-Identifier: Apache-2.0
// Bringing the create outcome into view when a submit comes from the top of
// the dialog and the notice or recovery explanation is below the visible part.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const SANDBOXES = `/orgs/${MOCK_IDS.acme}/sandboxes`;

function rejectingCreate(error: () => Error): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "CreateSandbox") throw error();
      return mock.unary(method, ...rest);
    },
  };
}

async function openForm(transport: Transport) {
  renderConsole(SANDBOXES, { transport });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  await settle(60);
  return within(
    await screen.findByRole("dialog", { name: "Create a sandbox" }),
  );
}

/** Collects the scroll requests that the dialog makes. */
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

describe("sandbox create outcome visibility", () => {
  test("brings an uncertain outcome and its recovery action into view when the form locks", async () => {
    const dialog = await openForm(
      rejectingCreate(
        () => new ConnectError("Response lost", Code.Unavailable),
      ),
    );
    const vcpus = dialog.getByLabelText("vCPUs");
    const scroll = spyScroll();
    try {
      await act(async () => {
        vcpus.focus();
        fireEvent.submit(vcpus.closest("form")!);
      });
      const alert = await dialog.findByRole("alert");
      expect(alert.textContent).toContain("The sandbox may have been created.");
      // The explanation takes the focus that the locked field lost.
      expect(document.activeElement).toBe(alert.parentElement);
      expect(
        scroll.scrolls.find((item) => item.target === alert.parentElement)
          ?.options,
      ).toEqual({ block: "start" });
      expect(
        dialog.getByRole<HTMLButtonElement>("button", {
          name: "Retry original request",
        }).disabled,
      ).toBe(false);
      expect((vcpus as HTMLInputElement).disabled).toBe(true);
    } finally {
      scroll.restore();
    }
  });

  test("brings a definitive rejection notice into view and keeps the form editable", async () => {
    const dialog = await openForm(
      rejectingCreate(
        () => new ConnectError("Change the team label.", Code.InvalidArgument),
      ),
    );
    const vcpus = dialog.getByLabelText("vCPUs");
    const scroll = spyScroll();
    try {
      await act(async () => {
        vcpus.focus();
        fireEvent.submit(vcpus.closest("form")!);
      });
      const message = await dialog.findByText("Change the team label.");
      const notice = message.closest<HTMLElement>(".form-error");
      expect(notice).not.toBeNull();
      expect(document.activeElement).toBe(notice);
      expect(
        scroll.scrolls.find((item) => item.target === notice)?.options,
      ).toEqual({ block: "center" });
      expect((vcpus as HTMLInputElement).disabled).toBe(false);
      expect(
        dialog.getByRole<HTMLButtonElement>("button", { name: "Create" })
          .disabled,
      ).toBe(false);
    } finally {
      scroll.restore();
    }
  });
});
