// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import messages from "../i18n/messages/en.json";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

function tabbableElements() {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const elements = tabbableElements();
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

afterEach(() => {
  rs.restoreAllMocks();
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

describe("profile photo removal focus", () => {
  test("moves keyboard focus to Upload photo after removing the selected image", async () => {
    // happy-dom does not decode image data, so only the decode call needs a
    // result; the File contents below are a valid PNG signature.
    rs.spyOn(HTMLImageElement.prototype, "decode").mockResolvedValue();
    const api = createFakeApi();
    api.accountProfile.avatarUrl = "";
    await renderAppWithI18n("/account", { api });

    const upload = (await screen.findByRole("button", {
      name: messages["account.profile.uploadPhoto"],
    })) as HTMLButtonElement;
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    expect(fileInput).toBeTruthy();
    const png = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10]);

    await act(async () => {
      fireEvent.change(fileInput, {
        target: {
          files: [new File([png], "photo.png", { type: "image/png" })],
        },
      });
    });

    const remove = (await screen.findByRole("button", {
      name: messages["account.profile.removePhoto"],
    })) as HTMLButtonElement;
    await act(async () => {
      remove.focus();
    });
    expect(document.activeElement).toBe(remove);

    // A browser activates a focused button with Enter by dispatching click.
    await act(async () => {
      fireEvent.keyDown(remove, { key: "Enter" });
      fireEvent.click(remove);
    });

    expect(
      screen.queryByRole("button", {
        name: messages["account.profile.removePhoto"],
      }),
    ).toBeNull();
    expect(document.activeElement).toBe(upload);
    await pressTab();
    expect(document.activeElement).toBe(
      screen.getByLabelText(messages["account.profile.displayName"]),
    );
  });
});
