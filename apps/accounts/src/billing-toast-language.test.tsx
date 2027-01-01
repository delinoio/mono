// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

/**
 * A deferred action reads the language that is selected when its request
 * settles, also after the page that started it unmounted.
 */

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  document.documentElement.lang = "en";
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

async function goTo(path: string) {
  await act(async () => {
    window.history.pushState(null, "", path);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle(60);
}

async function selectFrench() {
  await click(screen.getByRole("combobox", { name: "Language" }));
  await click(await screen.findByRole("option", { name: "Français" }));
  await waitFor(() =>
    expect(screen.getByRole("combobox", { name: "Langue" })).toBeTruthy(),
  );
}

async function selectKorean() {
  await click(screen.getByRole("combobox", { name: "Language" }));
  await click(await screen.findByRole("option", { name: "한국어" }));
  await waitFor(() =>
    expect(screen.getByRole("combobox", { name: "언어" })).toBeTruthy(),
  );
}

/** Starts a role change of the viewer and leaves its request pending. */
async function startRoleChange(
  respond: (held: ReturnType<typeof deferNextCall>) => void,
) {
  const api = createFakeApi();
  api.userId = OWNER;
  const held = deferNextCall(api, "UpdateMemberRole");
  await renderAppWithI18n(ACCOUNT_PATH, { api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await click(await screen.findByRole("link", { name: "Members" }));
  const section = screen.getByRole("region", { name: "Members" });
  await click(
    await within(section).findByRole("combobox", {
      name: "Role of Vera Viewer",
    }),
  );
  await click(screen.getByRole("option", { name: "Admin" }));
  respond(held);
  return { api, held };
}

/** The toast titles in the document; toasts of earlier tests stay in it. */
function toastTitles(): Element[] {
  return Array.from(document.querySelectorAll('[data-slot="toast-title"]'));
}

/** Settles `release`, then returns the titles of the toasts it added. */
async function newToastTitles(release: () => void): Promise<string[]> {
  const before = new Set(toastTitles());
  await act(async () => release());
  await waitFor(() =>
    expect(toastTitles().some((el) => !before.has(el))).toBe(true),
  );
  return toastTitles()
    .filter((el) => !before.has(el))
    .map((el) => el.textContent ?? "");
}

describe("success text of a deferred role change", () => {
  test("uses the language selected after the user left the originating route", async () => {
    const { held } = await startRoleChange(() => {});
    await goTo("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await selectFrench();
    expect(await newToastTitles(held.release)).toEqual([
      "Le rôle a été modifié.",
    ]);
  });

  test("uses the language selected while the page stays open", async () => {
    const { held } = await startRoleChange(() => {});
    await selectFrench();
    expect(await newToastTitles(held.release)).toEqual([
      "Le rôle a été modifié.",
    ]);
  });

  test("keeps the source language when no switch happens", async () => {
    const { held } = await startRoleChange(() => {});
    await goTo("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    expect(await newToastTitles(held.release)).toEqual(["Role changed."]);
  });

  test("shows the server error text as received in the new language", async () => {
    const { held } = await startRoleChange(() => {});
    await goTo("/billing");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await selectFrench();
    expect(
      await newToastTitles(() =>
        held.fail(
          new ConnectError(
            "Not allowed to change the role.",
            Code.PermissionDenied,
          ),
        ),
      ),
    ).toEqual(["Not allowed to change the role."]);
  });
});

describe("success text of a deferred product billing update", () => {
  test("uses the language selected while the link request is pending", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.linked = [];
    const held = deferNextCall(api, "SetProductBilling");
    await renderAppWithI18n(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
    await click(await screen.findByRole("link", { name: "Organizations" }));
    const slug = screen.getByRole("textbox", { name: "Organization slug" });
    await act(async () => {
      fireEvent.input(slug, { target: { value: "studio" } });
    });
    await click(screen.getByRole("button", { name: "Link services" }));
    await waitFor(() =>
      expect(
        api.calls.some((call) => call.method === "SetProductBilling"),
      ).toBe(true),
    );

    await selectKorean();
    await waitFor(() => {
      expect(
        (
          screen.getByRole("textbox", {
            name: "조직 슬러그",
          }) as HTMLInputElement
        ).disabled,
      ).toBe(true);
      expect(
        (
          screen.getByRole("button", {
            name: "서비스 연결",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
      expect(
        (
          screen.getByRole("button", {
            name: "서비스 연결 해제",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(true);
    });

    expect(await newToastTitles(held.release)).toEqual([
      "제품 결제 설정을 업데이트했습니다.",
    ]);
    expect(screen.queryByText("Product billing updated.")).toBeNull();
    const list = await screen.findByRole("list", { name: "연결된 조직" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(4);
  });
});
