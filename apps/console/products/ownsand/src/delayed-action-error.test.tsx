// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BillingReason,
  ErrorDetailSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import koreanMessages from "../i18n/messages/ko.json";
import { shortIdText } from "./components/ui.tsx";
import { ACCOUNTS_URL } from "./config.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

// The error toast of a direct action is created when the request fails, so it
// uses the language active at that moment, and a newer failure that is not
// about sign-in keeps an older authentication failure from showing the notice.

const RECORD_KEY = "delino.language.selection";
const SESSION_ENDED = "Your session ended. Sign in again.";
const UNAVAILABLE =
  "OwnSand is not available right now. Try again in a moment.";
const PERMISSION_DENIED = "You do not have permission to do this.";
const WAIT = { timeout: 10_000 };

// Page renders in happy-dom can exceed the 5-second default on a busy runner.
rs.setConfig({ testTimeout: 30_000 });

const exportFailed = (id: string, error: string) =>
  `Export failed for snapshot ${shortIdText(id)}. ${error}`;
const ended = () => new ConnectError("the session ended", Code.Unauthenticated);
const unavailable = () => new ConnectError("no agent", Code.Unavailable);
const blocked = () =>
  new ConnectError(
    "The billing account is blocked.",
    Code.ResourceExhausted,
    undefined,
    [
      {
        desc: ErrorDetailSchema,
        value: { billingReason: BillingReason.BLOCKED },
      },
    ],
  );

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  window.localStorage.removeItem(RECORD_KEY);
  document.documentElement.lang = "en";
});

const click = (element: HTMLElement) =>
  act(async () => {
    fireEvent.click(element);
  });

function ChangeLanguage() {
  const { setLanguage } = useI18n();
  return (
    <button type="button" onClick={() => setLanguage("ko")}>
      Switch to Korean
    </button>
  );
}

/** Renders the snapshots page in English with `extra` more ready snapshots. */
async function snapshotsPage(extra = 0) {
  const held = holdingTransport(["ExportSnapshot"]);
  const client = createClient(SnapshotService, held.transport);
  const ids: string[] = [MOCK_IDS.snapshot];
  for (let i = 0; i < extra; i++) {
    const { snapshot } = await client.createSnapshot({
      organizationId: MOCK_IDS.acme,
      sandboxId: MOCK_IDS.runningSandbox,
    });
    ids.push(snapshot!.snapshotId);
  }
  const initial = await loadInitialLanguage(["en"]);
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport: held.transport,
    wrap: (console) => (
      <I18nProvider initial={initial}>
        <ChangeLanguage />
        {console}
      </I18nProvider>
    ),
  });
  await screen.findByRole("list", { name: "Snapshots" }, WAIT);
  await settle(60);
  const calls = () => held.calls.ExportSnapshot ?? [];
  return {
    ids,
    /** Starts one export on each of the first `count` rows, in order. */
    async startExports(count: number) {
      const before = calls().length;
      for (const id of ids.slice(0, count)) {
        await click(
          screen.getByRole("button", {
            name: `Export snapshot ${shortIdText(id)}`,
          }),
        );
      }
      await waitFor(() => expect(calls()).toHaveLength(before + count), WAIT);
    },
    async release(index: number, error?: ConnectError) {
      await act(async () => {
        calls()[index]!.settle(error);
        await new Promise((resolve) => setTimeout(resolve, 30));
      });
    },
  };
}

async function switchToKorean(visible: string) {
  await click(
    screen.getByRole("button", { name: "Switch to Korean", hidden: true }),
  );
  await screen.findAllByText(visible, {}, WAIT);
}

const notice = () => screen.queryByText(SESSION_ENDED);

describe("language of a delayed direct action error", () => {
  test("uses Korean when the language changes during the export", async () => {
    const page = await snapshotsPage();
    await page.startExports(1);
    await switchToKorean(koreanMessages["snapshots.title"]);
    await page.release(0, unavailable());

    const message = koreanMessages["snapshots.exportFailed"]
      .replace("{id}", shortIdText(page.ids[0]!))
      .replace("{error}", koreanMessages["errors.unavailable"]);
    expect(await screen.findAllByText(message, {}, WAIT)).toHaveLength(1);
    expect(screen.queryByText(UNAVAILABLE)).toBeNull();
  });

  test("uses Korean when the user left the page before the export failed", async () => {
    const page = await snapshotsPage();
    await page.startExports(1);
    await click(screen.getByRole("link", { name: "Members" }));
    await screen.findByRole("heading", { name: "Members" }, WAIT);
    await switchToKorean(koreanMessages["members.title"]);
    await page.release(0, unavailable());

    const message = koreanMessages["snapshots.exportFailed"]
      .replace("{id}", shortIdText(page.ids[0]!))
      .replace("{error}", koreanMessages["errors.unavailable"]);
    expect(await screen.findAllByText(message, {}, WAIT)).toHaveLength(1);
    expect(screen.queryByText(UNAVAILABLE)).toBeNull();
  });

  test("uses Korean for a billing error and links the Korean billing label", async () => {
    const page = await snapshotsPage();
    await page.startExports(1);
    await switchToKorean(koreanMessages["snapshots.title"]);
    await page.release(0, blocked());

    const link = await screen.findByRole(
      "link",
      { name: koreanMessages["common.openBilling"] },
      WAIT,
    );
    expect(link.getAttribute("href")).toBe(ACCOUNTS_URL);
    expect(
      screen.getByText(
        koreanMessages["snapshots.exportFailed"]
          .replace("{id}", shortIdText(page.ids[0]!))
          .replace(
            "{error}",
            koreanMessages["errors.billingBlocked"].replace(
              "{url}",
              ACCOUNTS_URL,
            ),
          ),
      ),
    ).toBeTruthy();
    expect(screen.queryByText("The billing account is blocked.")).toBeNull();
    expect(screen.queryByRole("link", { name: "Open billing" })).toBeNull();
  });

  test("stays English when the language does not change", async () => {
    const page = await snapshotsPage();
    await page.startExports(1);
    await page.release(0, blocked());

    const link = await screen.findByRole(
      "link",
      { name: "Open billing" },
      WAIT,
    );
    expect(link.getAttribute("href")).toBe(ACCOUNTS_URL);
  });
});

describe("sign-in notice after a newer failure that is not about sign-in", () => {
  test("an older authentication failure leaves the notice hidden", async () => {
    const page = await snapshotsPage(1);
    await page.startExports(2);
    await page.release(1, unavailable());
    await page.release(0, ended());
    await settle(60);

    expect(notice()).toBeNull();
    const toasts = within(
      screen.getByRole("region", { name: "Notifications" }),
    );
    expect(
      toasts.getAllByText(exportFailed(page.ids[1]!, UNAVAILABLE)),
    ).toHaveLength(1);

    // A current authentication failure still shows the notice.
    await page.startExports(1);
    await page.release(2, ended());
    expect(await screen.findByText(SESSION_ENDED, {}, WAIT)).toBeTruthy();
  });

  test("any other failure code keeps the older failure hidden", async () => {
    const page = await snapshotsPage(1);
    await page.startExports(2);
    await page.release(1, new ConnectError("denied", Code.PermissionDenied));
    await page.release(0, ended());
    expect(notice()).toBeNull();
    expect(
      await screen.findAllByText(
        exportFailed(page.ids[1]!, PERMISSION_DENIED),
        {},
        WAIT,
      ),
    ).toHaveLength(1);
  });

  test("a later attempt can set and then clear the notice", async () => {
    const page = await snapshotsPage(1);
    await page.startExports(1);
    await page.release(0, unavailable());
    await page.startExports(2);
    await page.release(1, ended());
    expect(await screen.findByText(SESSION_ENDED, {}, WAIT)).toBeTruthy();
    await page.release(2);
    await waitFor(() => expect(notice()).toBeNull(), WAIT);
  });

  test("an older success still clears a shown notice", async () => {
    const page = await snapshotsPage(2);
    await page.startExports(3);
    await page.release(0, ended());
    expect(await screen.findByText(SESSION_ENDED, {}, WAIT)).toBeTruthy();
    await page.release(2, unavailable());
    expect(notice()).not.toBeNull();
    await page.release(1);
    await waitFor(() => expect(notice()).toBeNull(), WAIT);
  });

  test("an ignored authentication failure still outranks an older success", async () => {
    const page = await snapshotsPage(3);
    await page.startExports(4);
    await page.release(0, ended());
    expect(await screen.findByText(SESSION_ENDED, {}, WAIT)).toBeTruthy();
    await page.release(3, unavailable());
    await page.release(2, ended());
    await page.release(1);
    await settle(60);
    expect(notice()).not.toBeNull();
  });
});
