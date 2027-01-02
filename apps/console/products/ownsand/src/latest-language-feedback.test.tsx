// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { AgentVersionPolicyMode } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import englishMessages from "../i18n/messages/en.json";
import germanMessages from "../i18n/messages/de.json";
import koreanMessages from "../i18n/messages/ko.json";
import { shortIdText } from "./components/ui.tsx";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MockBillingState,
} from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

// Feedback that follows an awaited request uses the language that is active
// when the request completes, not the language of the click or submit.

const RECORD_KEY = "delino.language.selection";
const WAIT = { timeout: 10_000 };
const ACCOUNT_NAME = "Acme Robotics billing";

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

function ChangeLanguage() {
  const { setLanguage } = useI18n();
  return (
    <button type="button" onClick={() => setLanguage("ko")}>
      Switch to Korean
    </button>
  );
}

/** Renders the console at `path` in English with a Korean switch button. */
async function renderTranslatable(path: string, transport: Transport) {
  const initial = await loadInitialLanguage(["en"]);
  renderConsole(path, {
    transport,
    wrap: (console) => (
      <I18nProvider initial={initial}>
        <ChangeLanguage />
        {console}
      </I18nProvider>
    ),
  });
}

/** Switches to Korean and waits until the page renders Korean text. */
async function switchToKorean(visible: string) {
  await act(async () => {
    fireEvent.click(
      screen.getByRole("button", { name: "Switch to Korean", hidden: true }),
    );
  });
  await screen.findAllByText(visible, {}, WAIT);
}

/** Releases the held request and lets the refresh that follows it finish. */
async function release(call: { settle(error?: Error): void }) {
  await act(async () => {
    call.settle();
  });
  await settle(100);
}

interface HeldClipboard {
  writes: string[];
  resolve(): Promise<void>;
  reject(): Promise<void>;
  restore(): void;
}

/** Holds clipboard writes until the test resolves or rejects them. */
function holdClipboard(): HeldClipboard {
  const original = Object.getOwnPropertyDescriptor(navigator, "clipboard");
  const writes: string[] = [];
  let resolveWrite: (() => void) | undefined;
  let rejectWrite: ((error: Error) => void) | undefined;
  const clipboard: HeldClipboard = {
    writes,
    async resolve() {
      await act(async () => {
        resolveWrite!();
      });
    },
    async reject() {
      await act(async () => {
        rejectWrite!(new Error("clipboard denied"));
      });
    },
    restore() {
      if (original) {
        Object.defineProperty(navigator, "clipboard", original);
      } else {
        Reflect.deleteProperty(navigator, "clipboard");
      }
    },
  };
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: {
      writeText(text: string) {
        writes.push(text);
        // Workaround: the console tsconfig lib lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        return new Promise<void>((resolve, reject) => {
          resolveWrite = resolve;
          rejectWrite = reject;
        });
      },
    },
  });
  return clipboard;
}

describe("billing link success toast language", () => {
  async function submitLink(language: "en" | "ko") {
    const { transport, calls, releaseAll } = holdingTransport(
      ["LinkBillingAccount"],
      () => true,
      createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      }),
    );
    onFixtureTeardown(releaseAll);
    let statusReads = 0;
    const counting: Transport = {
      ...transport,
      unary(method, ...rest) {
        if (method.name === "GetBillingStatus") statusReads += 1;
        return transport.unary(method, ...rest);
      },
    };
    await renderTranslatable(
      `/orgs/${MOCK_IDS.acme}/settings?tab=billing`,
      counting,
    );
    await act(async () => {
      fireEvent.click(
        await screen.findByRole(
          "button",
          { name: "Link a billing account" },
          WAIT,
        ),
      );
    });
    const dialog = await screen.findByRole(
      "dialog",
      { name: "Link a billing account" },
      WAIT,
    );
    const [first] = await within(dialog).findAllByRole("radio", {}, WAIT);
    await act(async () => {
      fireEvent.click(first!);
    });
    await settle();
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
    });
    await waitFor(() => expect(calls.LinkBillingAccount).toHaveLength(1), WAIT);
    if (language === "ko") {
      // Dismissal leaves the request running.
      await act(async () => {
        fireEvent.keyDown(dialog, { key: "Escape" });
      });
      await waitFor(
        () => expect(screen.queryByRole("dialog")).toBeNull(),
        WAIT,
      );
      await switchToKorean(koreanMessages["billingBanner.linkAccount"]);
    }
    return {
      call: calls.LinkBillingAccount![0]!,
      statusReads: () => statusReads,
    };
  }

  test(
    "uses Korean when the language changes after the dialog is dismissed",
    async () => {
      const { call, statusReads } = await submitLink("ko");
      const before = statusReads();
      await release(call);

      const message = koreanMessages["billing.linkDialog.linked"].replace(
        "{name}",
        ACCOUNT_NAME,
      );
      expect(await screen.findAllByText(message, {}, WAIT)).toHaveLength(1);
      expect(screen.queryByText(`Linked ${ACCOUNT_NAME}.`)).toBeNull();
      // The billing data is refreshed although the dialog was dismissed.
      await waitFor(() => expect(statusReads()).toBeGreaterThan(before), WAIT);
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps English when the language does not change",
    async () => {
      const { call } = await submitLink("en");
      await release(call);

      expect(
        await screen.findAllByText(`Linked ${ACCOUNT_NAME}.`, {}, WAIT),
      ).toHaveLength(1);
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("sandbox action toast language", () => {
  test(
    "Take snapshot uses Korean when the language changes during the request",
    async () => {
      const { transport, calls, releaseAll } = holdingTransport([
        "CreateSnapshot",
      ]);
      onFixtureTeardown(releaseAll);
      await renderTranslatable(
        `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
        transport,
      );
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Take snapshot" }, WAIT),
        );
      });
      await waitFor(() => expect(calls.CreateSnapshot).toHaveLength(1), WAIT);
      await switchToKorean(koreanMessages["sandbox.takeSnapshot"]);
      await release(calls.CreateSnapshot![0]!);

      expect(
        await screen.findAllByText(
          koreanMessages["sandbox.snapshotStarted"],
          {},
          WAIT,
        ),
      ).toHaveLength(1);
      expect(screen.queryByText("Snapshot creation started.")).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "Pause keeps the confirmed result and uses Korean when the language changes during the request",
    async () => {
      const { transport, calls, releaseAll } = holdingTransport([
        "PauseSandbox",
      ]);
      onFixtureTeardown(releaseAll);
      await renderTranslatable(
        `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
        transport,
      );
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Pause" }, WAIT),
        );
      });
      await waitFor(() => expect(calls.PauseSandbox).toHaveLength(1), WAIT);
      await switchToKorean(koreanMessages["sandbox.takeSnapshot"]);
      await release(calls.PauseSandbox![0]!);

      expect(
        await screen.findAllByText(koreanMessages["sandbox.paused"], {}, WAIT),
      ).toHaveLength(1);
      expect(screen.queryByText("Sandbox paused.")).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("members, export and policy toast language", () => {
  test(
    "Role change uses Korean when the language changes during the request",
    async () => {
      const { transport, calls, releaseAll } = holdingTransport([
        "UpdateMemberRole",
      ]);
      onFixtureTeardown(releaseAll);
      await renderTranslatable(`/orgs/${MOCK_IDS.acme}/members`, transport);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole(
            "combobox",
            { name: "Role of Jun Park" },
            WAIT,
          ),
        );
      });
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("option", { name: "Member" }, WAIT),
        );
      });
      await waitFor(() => expect(calls.UpdateMemberRole).toHaveLength(1), WAIT);
      await switchToKorean(koreanMessages["members.title"]);
      await release(calls.UpdateMemberRole![0]!);

      expect(
        await screen.findAllByText(
          koreanMessages["members.roleChanged"],
          {},
          WAIT,
        ),
      ).toHaveLength(1);
      expect(screen.queryByText("Role changed.")).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "Role change keeps English when the language does not change",
    async () => {
      const { transport, calls, releaseAll } = holdingTransport([
        "UpdateMemberRole",
      ]);
      onFixtureTeardown(releaseAll);
      await renderTranslatable(`/orgs/${MOCK_IDS.acme}/members`, transport);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole(
            "combobox",
            { name: "Role of Jun Park" },
            WAIT,
          ),
        );
      });
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("option", { name: "Member" }, WAIT),
        );
      });
      await waitFor(() => expect(calls.UpdateMemberRole).toHaveLength(1), WAIT);
      await release(calls.UpdateMemberRole![0]!);

      expect(
        await screen.findAllByText("Role changed.", {}, WAIT),
      ).toHaveLength(1);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "Export uses Korean when the language changes during the request",
    async () => {
      const { transport, calls, releaseAll } = holdingTransport([
        "ExportSnapshot",
      ]);
      onFixtureTeardown(releaseAll);
      await renderTranslatable(`/orgs/${MOCK_IDS.acme}/snapshots`, transport);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole(
            "button",
            { name: `Export snapshot ${shortIdText(MOCK_IDS.snapshot)}` },
            WAIT,
          ),
        );
      });
      await waitFor(() => expect(calls.ExportSnapshot).toHaveLength(1), WAIT);
      await switchToKorean(koreanMessages["snapshots.title"]);
      await release(calls.ExportSnapshot![0]!);

      expect(
        await screen.findAllByText(
          koreanMessages["snapshots.exportAlreadyComplete"].replace(
            "{id}",
            shortIdText(MOCK_IDS.snapshot),
          ),
          {},
          WAIT,
        ),
      ).toHaveLength(1);
      expect(
        screen.queryByText(
          `Export already complete for snapshot ${shortIdText(MOCK_IDS.snapshot)}.`,
        ),
      ).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "Export keeps English when the language does not change",
    async () => {
      const { transport, calls, releaseAll } = holdingTransport([
        "ExportSnapshot",
      ]);
      onFixtureTeardown(releaseAll);
      await renderTranslatable(`/orgs/${MOCK_IDS.acme}/snapshots`, transport);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole(
            "button",
            { name: `Export snapshot ${shortIdText(MOCK_IDS.snapshot)}` },
            WAIT,
          ),
        );
      });
      await waitFor(() => expect(calls.ExportSnapshot).toHaveLength(1), WAIT);
      await release(calls.ExportSnapshot![0]!);

      expect(
        await screen.findAllByText(
          `Export already complete for snapshot ${shortIdText(MOCK_IDS.snapshot)}.`,
          {},
          WAIT,
        ),
      ).toHaveLength(1);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  async function savePolicy() {
    const { transport, calls, releaseAll } = holdingTransport([
      "UpdateAgentVersionPolicy",
    ]);
    onFixtureTeardown(releaseAll);
    await renderTranslatable(`/orgs/${MOCK_IDS.acme}/settings`, transport);
    const policy = within(
      await screen.findByRole("region", { name: "Agent version policy" }, WAIT),
    );
    await act(async () => {
      fireEvent.click(
        await policy.findByRole("radio", { name: "Hold updates" }),
      );
    });
    await act(async () => {
      fireEvent.click(policy.getByRole("button", { name: "Save policy" }));
    });
    await waitFor(
      () => expect(calls.UpdateAgentVersionPolicy).toHaveLength(1),
      WAIT,
    );
    return calls.UpdateAgentVersionPolicy![0]!;
  }

  test(
    "Agent version policy save uses Korean when the language changes during the request",
    async () => {
      const call = await savePolicy();
      await switchToKorean(koreanMessages["agentPolicy.title"]);
      await release(call);

      expect(
        await screen.findAllByText(
          koreanMessages["agentPolicy.saved"],
          {},
          WAIT,
        ),
      ).toHaveLength(1);
      expect(screen.queryByText("Agent version policy saved.")).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "Agent version policy save keeps English when the language does not change",
    async () => {
      const call = await savePolicy();
      await release(call);

      expect(
        await screen.findAllByText("Agent version policy saved.", {}, WAIT),
      ).toHaveLength(1);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("revoke and unlink toast language", () => {
  /** One confirmation whose toast follows the request that it sends. */
  const FLOWS = [
    {
      name: "Invitation revoke",
      path: `/orgs/${MOCK_IDS.acme}/members`,
      opener: /^Revoke Member invitation /,
      confirm: "Revoke invitation",
      method: "RevokeInvitation",
      message: "invitations.revoked",
      translated: "members.title",
    },
    {
      name: "Enrollment token revoke",
      path: `/orgs/${MOCK_IDS.acme}/enrollment-tokens`,
      opener: /^Revoke enrollment token /,
      confirm: "Revoke token",
      method: "RevokeEnrollmentToken",
      message: "enrollmentTokens.revoked",
      translated: "enrollmentTokens.title",
      // The seeded token of the mock is used, so add a pending one.
      mock: { extraEnrollmentTokens: 1 },
    },
    {
      name: "Unlink with a changed billing account",
      path: `/orgs/${MOCK_IDS.acme}/settings?tab=billing`,
      opener: "Unlink billing account",
      confirm: "Unlink billing account",
      method: "UnlinkBillingAccount",
      message: "billing.unlinkDialog.accountChanged",
      translated: "billing.title",
      error: () =>
        new ConnectError("the linked account changed", Code.FailedPrecondition),
    },
  ] as const;

  async function confirmFlow(flow: (typeof FLOWS)[number]) {
    const { transport, calls, releaseAll } = holdingTransport(
      [flow.method],
      () => true,
      createMockTransport("mock" in flow ? flow.mock : undefined),
    );
    onFixtureTeardown(releaseAll);
    await renderTranslatable(flow.path, transport);
    const [opener] = await screen.findAllByRole(
      "button",
      { name: flow.opener },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(opener!);
    });
    const dialog = await screen.findByRole("alertdialog", {}, WAIT);
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: flow.confirm }),
      );
    });
    await waitFor(() => expect(calls[flow.method]).toHaveLength(1), WAIT);
    return calls[flow.method]![0]!;
  }

  /** Completes the held request, with the failure of the flow if it has one. */
  async function complete(
    flow: (typeof FLOWS)[number],
    call: { settle(error?: Error): void },
  ) {
    await act(async () => {
      call.settle("error" in flow ? flow.error() : undefined);
    });
    await settle(100);
  }

  describe.each(FLOWS)("$name", (flow) => {
    test(
      "uses Korean when the language changes during the request",
      async () => {
        const call = await confirmFlow(flow);
        await switchToKorean(koreanMessages[flow.translated]);
        await complete(flow, call);

        expect(
          await screen.findAllByText(koreanMessages[flow.message], {}, WAIT),
        ).toHaveLength(1);
        expect(screen.queryByText(englishMessages[flow.message])).toBeNull();
      },
      5 * WAIT.timeout + TEST_SETUP_MS,
    );

    test(
      "keeps English when the language does not change",
      async () => {
        const call = await confirmFlow(flow);
        await complete(flow, call);

        expect(
          await screen.findAllByText(englishMessages[flow.message], {}, WAIT),
        ).toHaveLength(1);
      },
      5 * WAIT.timeout + TEST_SETUP_MS,
    );
  });
});

describe("organization ID copy feedback language", () => {
  async function openSettings(clipboard: HeldClipboard) {
    const transport = createMockTransport();
    await createClient(DeviceService, transport).updateAgentVersionPolicy({
      organizationId: MOCK_IDS.acme,
      mode: AgentVersionPolicyMode.PIN,
      pinnedVersion: "1.4.2",
    });
    const initial = await loadInitialLanguage(["en"]);
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, {
      transport,
      wrap: (console) => (
        <I18nProvider initial={initial}>{console}</I18nProvider>
      ),
    });
    await screen.findByRole("heading", { name: "Settings" }, WAIT);
    await screen.findByRole("radio", { name: "Pin a version" }, WAIT);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    });
    await waitFor(
      () => expect(clipboard.writes).toEqual([MOCK_IDS.acme]),
      WAIT,
    );
  }

  async function switchToGerman() {
    await act(async () => {
      fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("option", { name: "Deutsch" }, WAIT),
      );
    });
    await screen.findByRole(
      "heading",
      { name: germanMessages["settings.title"] },
      WAIT,
    );
    expect(document.documentElement.lang).toBe("de");
  }

  test(
    "uses German when the language changes before the clipboard write settles",
    async () => {
      const clipboard = holdClipboard();
      try {
        await openSettings(clipboard);
        await switchToGerman();
        expect(screen.queryByText(germanMessages["secret.copied"])).toBeNull();
        await clipboard.resolve();

        expect(
          await screen.findAllByText(germanMessages["secret.copied"], {}, WAIT),
        ).toHaveLength(1);
        expect(screen.queryByText(englishMessages["secret.copied"])).toBeNull();
      } finally {
        clipboard.restore();
      }
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "uses German when the clipboard write fails after the language changes",
    async () => {
      const clipboard = holdClipboard();
      try {
        await openSettings(clipboard);
        await switchToGerman();
        await clipboard.reject();

        expect(
          await screen.findAllByText(
            germanMessages["secret.copyFailed"],
            {},
            WAIT,
          ),
        ).toHaveLength(1);
        expect(
          screen.queryByText(englishMessages["secret.copyFailed"]),
        ).toBeNull();
      } finally {
        clipboard.restore();
      }
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});
