// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { formatDateTime, source as consoleSource } from "@apps/gateway/embed";
import { create } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import {
  CloudService,
  type Installation,
  InstallationSchema,
} from "@delino/gateway-protos/v1/cloud_pb";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { Translator } from "delino-i18n";
import ownSource from "../i18n/messages/en.json";
import type { Translate } from "./i18n.tsx";
import {
  checkPolicy,
  FormError,
  installationLabels,
  installationState,
  InstallationsPage,
} from "./installations.tsx";

afterEach(cleanup);

const ID = "019b0000-0000-7000-8000-000000000001";
const now = BigInt(Math.floor(Date.now() / 1000));
const serving = {
  version: 4n,
  lastSyncUnix: now,
  expiresUnix: now + 300n,
  serving: true,
};

function installation(fields = {}): Installation {
  return create(InstallationSchema, {
    installationId: ID,
    name: "edge-seoul",
    version: 4n,
    reportedUnix: now,
    status: serving,
    ...fields,
  });
}

function open(
  service: Partial<ServiceImpl<typeof CloudService>>,
  queryClient = createQueryClient(),
) {
  const transport = createRouterTransport(({ service: register }) => {
    register(CloudService, {
      listInstallations: () => ({ installations: [installation()] }),
      ...service,
    });
  });
  render(
    <TransportProvider transport={transport}>
      <QueryClientProvider client={queryClient}>
        <InstallationsPage
          apiOrigin="https://api.example"
          refreshDirectory={() => {}}
        />
      </QueryClientProvider>
    </TransportProvider>,
  );
  return { queryClient };
}

function click(name: string) {
  fireEvent.click(screen.getByRole("button", { name }));
}

// Without a provider, the texts are in English.
const t: Translate = (key, values) =>
  new Translator("en", source, source).t(key, values);
const source: Record<string, string> = { ...consoleSource, ...ownSource };

test("revoked installations that share a name stay distinct in rows, actions and dialogs", async () => {
  const firstId = "019b0000-0000-7000-8000-000000000011";
  const secondId = "019b0000-0000-7000-8000-000000000012";
  const retained = (installationId: string) =>
    installation({
      installationId,
      name: "Reuse",
      version: 0n,
      reportedUnix: 0n,
      status: undefined,
      revoked: true,
    });
  const listed = [retained(firstId), retained(secondId)];
  open({
    listInstallations: () => ({ installations: listed }),
    getInstallation: ({ installationId }) => ({
      installation: listed.find(
        (item) => item.installationId === installationId,
      ),
    }),
  });

  const firstLabel = "Reuse (019b0000…0011)";
  const secondLabel = "Reuse (019b0000…0012)";
  const firstRow = (await screen.findByText(firstLabel)).closest("tr")!;
  const secondRow = screen.getByText(secondLabel).closest("tr")!;
  expect(firstRow).not.toBe(secondRow);
  expect(firstRow.textContent).toContain(firstLabel);
  expect(firstRow.textContent).not.toContain(secondLabel);
  expect(secondRow.textContent).toContain(secondLabel);
  expect(secondRow.textContent).not.toContain(firstLabel);

  const firstAction = within(firstRow).getByRole("button", {
    name: `Details ${firstLabel}`,
  });
  const secondAction = within(secondRow).getByRole("button", {
    name: `Details ${secondLabel}`,
  });

  fireEvent.click(firstAction);
  let details = within(screen.getByRole("dialog"));
  expect(
    await details.findByRole("heading", { level: 2, name: firstLabel }),
  ).toBeTruthy();
  expect(
    details.getByText("Installation ID").nextElementSibling?.textContent,
  ).toBe(firstId);
  click("Close");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  fireEvent.click(secondAction);
  details = within(screen.getByRole("dialog"));
  expect(
    await details.findByRole("heading", { level: 2, name: secondLabel }),
  ).toBeTruthy();
  expect(
    details.getByText("Installation ID").nextElementSibling?.textContent,
  ).toBe(secondId);
});

test("installation labels fall back to full IDs and repeat after generated-label collisions", () => {
  const withId = (name: string, id: string) => `${name} (${id})`;
  const first = "019b0000-0000-7000-8000-000000000001";
  const second = "019b0000-0000-7000-9000-000000000001";
  const collidingIds = installationLabels(
    [
      { installationId: first, name: "Reuse" },
      { installationId: second, name: "Reuse" },
    ],
    withId,
  );
  expect(collidingIds.get(first)).toBe(`Reuse (${first})`);
  expect(collidingIds.get(second)).toBe(`Reuse (${second})`);

  const third = "019b0000-0000-7000-8000-000000000003";
  const fourth = "019b0000-0000-7000-8000-000000000004";
  const fifth = "019b0000-0000-7000-8000-000000000005";
  const sixth = "019b0000-0000-7000-8000-000000000006";
  const collidingLabels = installationLabels(
    [
      { installationId: third, name: "Reuse box" },
      { installationId: fourth, name: "Reuse  box" },
      { installationId: fifth, name: "Reuse box (019b0000…0003)" },
      { installationId: sixth, name: "edge-seoul" },
    ],
    withId,
  );
  expect(new Set(collidingLabels.values()).size).toBe(4);
  expect(collidingLabels.get(third)).toBe("Reuse box (019b0000…0003)");
  expect(collidingLabels.get(fourth)).toBe("Reuse  box (019b0000…0004)");
  expect(collidingLabels.get(fifth)).toBe(
    "Reuse box (019b0000…0003) (019b0000…0005)",
  );
  expect(collidingLabels.get(sixth)).toBe("edge-seoul");
});

test("the state never shows an old or revoked report as serving", () => {
  const label = (fields: object) =>
    installationState(installation(fields), t).label;
  expect(label({})).toBe("Serving");
  expect(label({ revoked: true })).toBe("Revoked");
  expect(label({ status: undefined, reportedUnix: 0n })).toBe("Not connected");
  expect(
    label({
      status: {
        ...serving,
        syncFailed: true,
        serving: false,
        lastSyncUnix: 0n,
        expiresUnix: 0n,
      },
    }),
  ).toBe("Not connected");
  expect(label({ status: { ...serving, expiresUnix: now - 1n } })).toBe(
    "Lease expired",
  );
  expect(label({ status: { ...serving, serving: false } })).toBe("Not serving");
  expect(label({ status: { ...serving, syncFailed: true } })).toBe(
    "Serving · sync failed",
  );
});

test("an open page marks a lease that expires as expired", async () => {
  const expiresUnix = BigInt(Math.floor(Date.now() / 1000) + 2);
  const current = installation({ status: { ...serving, expiresUnix } });
  open({
    listInstallations: () => ({ installations: [current] }),
    getInstallation: () => ({ installation: current }),
  });
  await screen.findByText("Serving");
  click("Details edge-seoul");
  const details = screen.getByRole("dialog");
  await within(details).findByText("Lease expired");
  // The list and the dialog each have an expiry timer, so one of them can
  // show the new state first.
  await waitFor(() =>
    expect(screen.getAllByText("Lease expired")).toHaveLength(2),
  );
  expect(screen.queryByText("Serving")).toBeNull();
});

// A browser timer can fire before `Date.now()` reaches the time that it was
// set for, and twice in the same millisecond.
test("an expiry timer that fires early runs again", async () => {
  const expiresUnix = BigInt(Math.floor(Date.now() / 1000) + 300);
  const expiry = Number(expiresUnix) * 1000;
  let clock = expiry - 20;
  const dateNow = rs.spyOn(Date, "now").mockImplementation(() => clock);
  try {
    open({
      listInstallations: () => ({
        installations: [installation({ status: { ...serving, expiresUnix } })],
      }),
    });
    await screen.findByText("Serving");
    // Let the timer of 20 ms fire while the clock still stands before expiry.
    await new Promise((resolve) => setTimeout(resolve, 100));
    clock = expiry;
    await screen.findByText("Lease expired");
  } finally {
    dateNow.mockRestore();
  }
});

test("registration shows the credentials once and reloads the list", async () => {
  let installations: Installation[] = [];
  const names: string[] = [];
  open({
    listInstallations: () => ({ installations }),
    registerInstallation: ({ name }) => {
      names.push(name);
      installations = [
        installation({ version: 0n, status: undefined, reportedUnix: 0n }),
      ];
      return {
        credentials: {
          installationId: ID,
          token: "dgh_fixture",
          signingKey: new Uint8Array([251, 255, 1]),
        },
      };
    },
  });
  await screen.findByText("No installations yet");
  click("Register installation");
  fireEvent.change(screen.getByLabelText("Name"), {
    target: { value: " edge-seoul " },
  });
  click("Register");
  await screen.findByText("dgh_fixture");
  expect(names).toEqual(["edge-seoul"]);
  // Standard base64, as HYBRID_SIGNING_KEY needs it.
  expect(screen.getByText("+/8B")).toBeTruthy();
  expect(screen.getByText(/"Endpoint": "https:\/\/api.example"/)).toBeTruthy();
  click("I stored both credentials");
  await waitFor(() => expect(screen.queryByText("dgh_fixture")).toBeNull());
  const row = (await screen.findByText("edge-seoul")).closest("tr")!;
  expect(within(row).getByText("Not connected")).toBeTruthy();
  expect(within(row).getByText("Not published")).toBeTruthy();
});

test("registration keeps each one-time result until the user dismisses it", async () => {
  const replies: (() => void)[] = [];
  const names: string[] = [];
  let lists = 0;
  open({
    listInstallations: () => {
      lists += 1;
      return { installations: [] };
    },
    registerInstallation: ({ name }) => {
      names.push(name);
      return new Promise((resolve) => {
        replies.push(() =>
          resolve({
            credentials: {
              installationId: ID,
              token: `dgh_${name}_placeholder`,
              signingKey: new Uint8Array([251, 255, 1]),
            },
          }),
        );
      });
    },
  });
  await screen.findByText("No installations yet");

  for (const name of ["edge-a", "edge-b"]) {
    click("Register installation");
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: name },
    });
    click("Register");
    await waitFor(() => expect(names.at(-1)).toBe(name));
    // Close the pending form; its one-time result must remain available.
    click("Close");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  }
  expect(names).toEqual(["edge-a", "edge-b"]);

  await act(async () => replies[0]!());
  await screen.findByText("dgh_edge-a_placeholder");
  expect(screen.queryByText("dgh_edge-b_placeholder")).toBeNull();

  await new Promise((resolve) => setTimeout(resolve, 350));
  await act(async () => replies[1]!());
  await waitFor(() => expect(lists).toBe(3));
  // The second reply must not replace the result the user has not dismissed.
  expect(screen.getByText("dgh_edge-a_placeholder")).toBeTruthy();
  expect(screen.queryByText("dgh_edge-b_placeholder")).toBeNull();

  click("I stored both credentials");
  await screen.findByText("dgh_edge-b_placeholder");
  expect(screen.queryByText("dgh_edge-a_placeholder")).toBeNull();

  click("I stored both credentials");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

test("registration explains a used name and the installation limit", async () => {
  const codes = [Code.AlreadyExists, Code.ResourceExhausted];
  open({
    listInstallations: () => ({ installations: [] }),
    registerInstallation: () => {
      throw new ConnectError("rejected", codes.shift()!);
    },
  });
  await screen.findByText("No installations yet");
  click("Register installation");
  const name = screen.getByLabelText<HTMLInputElement>("Name");
  fireEvent.change(name, { target: { value: "edge-seoul" } });
  click("Register");
  await screen.findByText(/already uses this name/);
  click("Register");
  await screen.findByText(/reached the installation limit/);
  // The rejected input stays available.
  expect(name.value).toBe("edge-seoul");
});

test("registration after closing the pending form explains the conflict and keeps the input", async () => {
  const sent: string[] = [];
  let reject!: (error: unknown) => void;
  open({
    listInstallations: () => ({ installations: [installation()] }),
    registerInstallation: ({ name }) => {
      sent.push(name);
      return new Promise<never>((_, fail) => {
        reject = fail;
      });
    },
  });
  await screen.findByText("Serving");
  click("Register installation");
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  const input = within(dialog).getByLabelText<HTMLInputElement>("Name");
  const submitted = `  ${"a".repeat(128)}  `;
  fireEvent.change(input, { target: { value: submitted } });
  click("Register");
  await waitFor(() => expect(sent).toHaveLength(1));
  expect(sent[0]).toBe("a".repeat(128));

  fireEvent.keyDown(dialog, { key: "Escape" });
  // happy-dom does not run the browser's Escape default action.
  dialog.close();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  await act(async () =>
    reject(new ConnectError("rejected", Code.AlreadyExists)),
  );
  expect((await screen.findByRole("alert")).textContent).toContain(
    "already uses this name",
  );

  click("Register installation");
  const reopened = screen.getByRole("dialog");
  expect(within(reopened).getByLabelText<HTMLInputElement>("Name").value).toBe(
    submitted,
  );
  expect((await within(reopened).findByRole("alert")).textContent).toContain(
    "already uses this name",
  );
});

test("a rejected registration keeps focus in the dialog and returns it to the name field", async () => {
  const sent: string[] = [];
  let reject!: (error: unknown) => void;
  open({
    listInstallations: () => ({
      installations: [
        installation({
          installationId: "019b0000-0000-7000-8000-000000000001",
          name: "edge-seoul-1",
          revoked: true,
        }),
        installation({
          installationId: "019b0000-0000-7000-8000-000000000002",
          name: "edge-seoul-2",
          revoked: true,
        }),
      ],
    }),
    registerInstallation: ({ name }) => {
      sent.push(name);
      return new Promise<never>((_, fail) => {
        reject = fail;
      });
    },
  });
  await screen.findByText("edge-seoul-1");
  click("Register installation");
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  const name = within(dialog).getByLabelText<HTMLInputElement>("Name");
  fireEvent.change(name, { target: { value: "edge-seoul" } });
  const submit = within(dialog).getByRole<HTMLButtonElement>("button", {
    name: "Register",
  });
  await act(async () => submit.focus());
  expect(document.activeElement).toBe(submit);

  await act(async () => {
    fireEvent.keyDown(submit, { key: "Enter" });
    fireEvent.click(submit);
  });
  await waitFor(() => expect(sent).toEqual(["edge-seoul"]));
  // A browser drops focus from a natively disabled button to the body.
  if (submit.disabled) document.body.focus();
  expect(submit.disabled).toBe(false);
  expect(submit.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(submit);
  expect(dialog.contains(document.activeElement)).toBe(true);

  // A second activation while pending sends no request.
  await act(async () => {
    fireEvent.keyDown(submit, { key: "Enter" });
    fireEvent.click(submit);
  });
  expect(sent).toEqual(["edge-seoul"]);

  await act(async () => {
    reject(new ConnectError("rejected", Code.AlreadyExists));
  });
  const alert = await within(dialog).findByRole("alert");
  expect(alert.textContent).toContain("already uses this name");
  await waitFor(() => expect(document.activeElement).toBe(name));
  expect(submit.getAttribute("aria-disabled")).not.toBe("true");

  // Tab continues with the next control in the dialog, not the page body.
  const stops = Array.from(
    dialog.querySelectorAll<HTMLElement>(
      "a[href], button, input, select, textarea, [tabindex]",
    ),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
  const next = stops[stops.indexOf(document.activeElement as HTMLElement) + 1];
  expect(next).toBe(within(dialog).getByRole("button", { name: "Cancel" }));
  await act(async () => next?.focus());
  expect(document.activeElement).toBe(next);
  expect(dialog.contains(document.activeElement)).toBe(true);
});

test("registration sends only a name of at most 128 UTF-8 bytes", async () => {
  const names: string[] = [];
  open({
    listInstallations: () => ({ installations: [] }),
    registerInstallation: ({ name }) => {
      names.push(name);
      throw new ConnectError("rejected", Code.AlreadyExists);
    },
  });
  await screen.findByText("No installations yet");
  click("Register installation");
  const name = screen.getByLabelText<HTMLInputElement>("Name");
  // The browser counts `maxlength` in UTF-16 code units, not in bytes.
  expect(name.hasAttribute("maxlength")).toBe(false);

  // 129 bytes each: Hangul syllables use 3 bytes and the emoji uses 4.
  for (const value of ["가".repeat(43), "😀".repeat(33), "a".repeat(129)]) {
    fireEvent.change(name, { target: { value } });
    expect(name.checkValidity()).toBe(false);
    expect(name.validationMessage).toContain("128 bytes");
    click("Register");
    expect(name.value).toBe(value);
  }
  expect(names).toEqual([]);

  const accepted = ["가".repeat(42), "😀".repeat(32), "a".repeat(128)];
  for (const [index, value] of [
    ...accepted,
    // The limit applies to the name without the surrounding whitespace.
    `  ${accepted[0]}  `,
  ].entries()) {
    fireEvent.change(name, { target: { value } });
    expect(name.checkValidity()).toBe(true);
    click("Register");
    await waitFor(() => expect(names).toHaveLength(index + 1));
    await screen.findByText(/already uses this name/);
  }
  expect(names).toEqual([...accepted, accepted[0]]);
});

test("registration trims a name surrounded by Unicode line separators", async () => {
  const names: string[] = [];
  open({
    listInstallations: () => ({ installations: [] }),
    registerInstallation: ({ name }) => {
      names.push(name);
      throw new ConnectError("rejected", Code.AlreadyExists);
    },
  });
  await screen.findByText("No installations yet");
  click("Register installation");
  const name = screen.getByLabelText<HTMLInputElement>("Name");

  for (const [index, separator] of ["\u2028", "\u2029"].entries()) {
    fireEvent.change(name, {
      target: { value: `${separator}qa-edge${separator}` },
    });
    expect(name.checkValidity()).toBe(true);
    click("Register");
    await waitFor(() => expect(names).toHaveLength(index + 1));
    await screen.findByText(/already uses this name/);
  }
  expect(names).toEqual(["qa-edge", "qa-edge"]);

  // A name of only whitespace, including line separators, stays invalid.
  fireEvent.change(name, { target: { value: " \u2028\u2029 " } });
  expect(name.checkValidity()).toBe(false);
  click("Register");
  expect(names).toEqual(["qa-edge", "qa-edge"]);
});

test("registration trims the same whitespace as the API", async () => {
  const names: string[] = [];
  open({
    listInstallations: () => ({ installations: [] }),
    registerInstallation: ({ name }) => {
      names.push(name);
      throw new ConnectError("rejected", Code.AlreadyExists);
    },
  });
  await screen.findByText("No installations yet");
  click("Register installation");
  const name = screen.getByLabelText<HTMLInputElement>("Name");

  // U+0085 is whitespace to the API, which trims with strings.TrimSpace, but
  // not to JavaScript's String.prototype.trim.
  const accepted = [
    [`\u0085${"a".repeat(128)}`, "a".repeat(128)],
    [`\u2009${"a".repeat(128)}`, "a".repeat(128)],
    ["\u0085a\u0085", "a"],
    ["\u2028qa-edge\u2028", "qa-edge"],
  ];
  for (const [index, [value, expected]] of accepted.entries()) {
    fireEvent.change(name, { target: { value } });
    expect(name.checkValidity()).toBe(true);
    click("Register");
    await waitFor(() => expect(names).toHaveLength(index + 1));
    await screen.findByText(/already uses this name/);
    expect(names.at(-1)).toBe(expected);
  }
  expect(names).toEqual(accepted.map(([, expected]) => expected));

  // A name that is blank after the API's trimming stays local.
  for (const value of ["\u0085", "\u2009\u0085\u2028"]) {
    fireEvent.change(name, { target: { value } });
    expect(name.checkValidity()).toBe(false);
    click("Register");
  }
  expect(names).toEqual(accepted.map(([, expected]) => expected));
});

test.each(["Escape", "Close"])(
  "%s cannot dismiss a pending publication and hide a version conflict",
  async (action) => {
    let reject!: (error: unknown) => void;
    const publishPolicy = rs.fn(
      () =>
        new Promise<never>((_, fail) => {
          reject = fail;
        }),
    );
    open({
      getInstallation: () => ({
        installation: installation(),
        configurationJson: "{}",
      }),
      publishPolicy,
    });
    fireEvent.click(
      await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
    );
    const dialog = screen.getByRole<HTMLDialogElement>("dialog");
    const close = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Close",
    });
    const editor =
      await screen.findByLabelText<HTMLTextAreaElement>(/replaces v4/);
    const draft = '{"w":{}}';
    fireEvent.change(editor, { target: { value: draft } });
    fireEvent.click(screen.getByLabelText(/Replace the policy/));
    click("Publish policy");
    await waitFor(() => expect(publishPolicy).toHaveBeenCalledTimes(1));

    if (action === "Escape") {
      // Escape requests dismissal through the native dialog cancel event.
      expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
        false,
      );
    } else {
      fireEvent.click(close);
      expect(close.disabled).toBe(true);
    }
    expect(dialog.open).toBe(true);
    reject(new ConnectError("stale", Code.FailedPrecondition));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "The installation changed",
    );
    expect(editor.value).toBe(draft);
    expect(editor.disabled).toBe(false);
    expect(close.disabled).toBe(false);
    expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
      true,
    );
    click("Close");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  },
);

test("publication locks the draft until the reply and a failed draft can be edited and retried", async () => {
  const published: unknown[] = [];
  let sendReply!: () => void;
  let version = 4n;
  open({
    listInstallations: () => ({ installations: [installation({ version })] }),
    getInstallation: () => ({
      installation: installation({ version: 5n }),
      configurationJson: '{"w":{"Aliases":{}}}',
    }),
    publishPolicy: async ({
      installationId,
      expectedVersion,
      configurationJson,
    }) => {
      published.push({ installationId, expectedVersion, configurationJson });
      const firstAttempt = published.length === 1;
      await new Promise<void>((resolve) => {
        sendReply = resolve;
      });
      if (firstAttempt)
        throw new ConnectError("stale", Code.FailedPrecondition);
      version = 6n;
      return { version };
    },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
  );
  const editor =
    await screen.findByLabelText<HTMLTextAreaElement>(/replaces v5/);
  const confirmation =
    screen.getByLabelText<HTMLInputElement>(/Replace the policy/);
  const submit = screen.getByRole<HTMLButtonElement>("button", {
    name: "Publish policy",
  });
  expect(editor.value).toBe(JSON.stringify({ w: { Aliases: {} } }, null, 2));
  fireEvent.click(confirmation);

  fireEvent.change(editor, { target: { value: "{" } });
  fireEvent.click(confirmation);
  click("Publish policy");
  expect((await screen.findByRole("alert")).textContent).toContain(
    "valid JSON",
  );
  expect(published).toEqual([]);

  const draft = '{"w":{}}';
  fireEvent.change(editor, { target: { value: draft } });
  fireEvent.click(confirmation);
  click("Publish policy");
  await waitFor(() => expect(published).toHaveLength(1));
  expect(editor.disabled).toBe(true);
  expect(confirmation.disabled).toBe(true);
  expect(submit.disabled).toBe(false);
  expect(submit.getAttribute("aria-disabled")).toBe("true");
  fireEvent.submit(editor.form!);
  expect(published).toEqual([
    { installationId: ID, expectedVersion: 5n, configurationJson: draft },
  ]);

  // Repeated Escape can close the native dialog despite a canceled dismissal.
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  dialog.close();
  await waitFor(() => expect(dialog.open).toBe(true));
  sendReply();
  await screen.findByText(/The installation changed/);
  expect(editor.value).toBe(draft);
  expect(editor.disabled).toBe(false);
  expect(confirmation.disabled).toBe(false);
  expect(submit.disabled).toBe(false);
  expect(submit.getAttribute("aria-disabled")).not.toBe("true");
  const revised = '{"w":{"Aliases":{}},"retry":{}}';
  fireEvent.change(editor, { target: { value: revised } });
  fireEvent.click(confirmation);
  expect(published).toHaveLength(1);

  click("Publish policy");
  await waitFor(() => expect(published).toHaveLength(2));
  expect(editor.disabled).toBe(true);
  expect(confirmation.disabled).toBe(true);
  expect(published[1]).toEqual({
    installationId: ID,
    expectedVersion: 5n,
    configurationJson: revised,
  });
  sendReply();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await screen.findByText("v6");
  expect(published).toHaveLength(2);
});

test("editing a policy requires a fresh confirmation before publication", async () => {
  const published: { expectedVersion: bigint; configurationJson: string }[] =
    [];
  let version = 2n;
  const demo = '{"demo":{"Aliases":{}}}';
  const draft = JSON.stringify({ new: { Aliases: {} } }, null, 2);
  open({
    listInstallations: () => ({ installations: [installation({ version })] }),
    getInstallation: () => ({
      installation: installation({ version }),
      configurationJson: demo,
    }),
    publishPolicy: ({ expectedVersion, configurationJson }) => {
      published.push({ expectedVersion, configurationJson });
      version = 3n;
      return { version };
    },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
  );
  const editor =
    await screen.findByLabelText<HTMLTextAreaElement>(/replaces v2/);
  const confirmation =
    screen.getByLabelText<HTMLInputElement>(/Replace the policy/);

  click("Publish policy");
  expect(published).toEqual([]);

  fireEvent.click(confirmation);
  expect(confirmation.checked).toBe(true);
  fireEvent.change(editor, { target: { value: draft } });
  expect(confirmation.checked).toBe(false);

  click("Publish policy");
  expect(published).toEqual([]);

  fireEvent.click(confirmation);
  click("Publish policy");
  await waitFor(() => {
    expect(published).toEqual([
      { expectedVersion: 2n, configurationJson: draft },
    ]);
  });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(await screen.findByText("v3")).toBeTruthy();
});

test("the policy editor takes focus when it loads and keeps focus the user moved", async () => {
  open({
    listInstallations: () => ({ installations: [installation()] }),
    getInstallation: async () => {
      await new Promise((resolve) => setTimeout(resolve, 500));
      return { installation: installation(), configurationJson: '{"w":{}}' };
    },
  });
  await screen.findByText("Serving");
  click("Publish policy edge-seoul");
  await screen.findByText("Loading the current policy…");
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Close" }),
  );
  const editor =
    await screen.findByLabelText<HTMLTextAreaElement>(/replaces v4/);
  expect(document.activeElement).toBe(editor);
  click("Close");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  click("Publish policy edge-seoul");
  await screen.findByText("Loading the current policy…");
  const moved = screen.getByRole<HTMLButtonElement>("button", {
    name: "Refresh",
  });
  moved.focus();
  expect(document.activeElement).toBe(moved);
  await screen.findByLabelText(/replaces v4/);
  expect(document.activeElement).toBe(moved);
});

test.each([
  ["a version conflict", true],
  ["a successful publication", false],
] as const)(
  "reopening Publish policy reads the current revision after %s",
  async (_scenario, conflict) => {
    // In Console the query client retains results after the dialog closes.
    const queryClient = new QueryClient();
    let completeSecondRead!: () => void;
    const secondRead = new Promise<void>((resolve) => {
      completeSecondRead = resolve;
    });
    const reads: string[] = [];
    const published: { expectedVersion: bigint; configurationJson: string }[] =
      [];
    const firstPolicy = { initial: {} };
    const secondPolicy = conflict ? { concurrent: {} } : { submitted: {} };
    const draft = '{"submitted":{}}';
    let version = 1n;
    let configurationJson = JSON.stringify(firstPolicy);
    open(
      {
        listInstallations: () => ({
          installations: [installation({ version })],
        }),
        getInstallation: async ({ installationId }) => {
          reads.push(installationId);
          if (reads.length === 2) await secondRead;
          return { installation: installation({ version }), configurationJson };
        },
        publishPolicy: (request) => {
          published.push({
            expectedVersion: request.expectedVersion,
            configurationJson: request.configurationJson,
          });
          version += 1n;
          configurationJson = request.configurationJson;
          if (conflict && published.length === 1) {
            configurationJson = JSON.stringify(secondPolicy);
            throw new ConnectError("stale", Code.FailedPrecondition);
          }
          return { version };
        },
      },
      queryClient,
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
    );
    const initial =
      await screen.findByLabelText<HTMLTextAreaElement>(/replaces v1/);
    expect(initial.value).toBe(JSON.stringify(firstPolicy, null, 2));
    fireEvent.change(initial, { target: { value: draft } });
    fireEvent.click(screen.getByLabelText(/Replace the policy/));
    click("Publish policy");
    if (conflict) {
      await screen.findByText(/The installation changed/);
      expect(initial.value).toBe(draft);
      expect(initial.disabled).toBe(false);
      click("Close");
    }
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(
        screen.getByRole<HTMLButtonElement>("button", { name: "Refresh" })
          .disabled,
      ).toBe(false),
    );
    click("Refresh");
    await screen.findByText("v2");

    click("Publish policy edge-seoul");
    await screen.findByText("Loading the current policy…");
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("button", { name: "Publish policy" })).toBeNull();
    await waitFor(() => expect(reads).toEqual([ID, ID]));
    completeSecondRead();

    const reopened =
      await screen.findByLabelText<HTMLTextAreaElement>(/replaces v2/);
    const currentText = JSON.stringify(secondPolicy, null, 2);
    expect(reopened.value).toBe(currentText);
    fireEvent.click(screen.getByLabelText(/Replace the policy/));
    click("Publish policy");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(reads).toEqual([ID, ID]);
    expect(published).toEqual([
      { expectedVersion: 1n, configurationJson: draft },
      { expectedVersion: 2n, configurationJson: currentText },
    ]);
  },
);

test("a failed policy read on reopening does not expose the cached editor", async () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  let reads = 0;
  open(
    {
      getInstallation: () => {
        reads += 1;
        if (reads > 1) throw new ConnectError("gone", Code.NotFound);
        return { installation: installation(), configurationJson: '{"w":{}}' };
      },
    },
    queryClient,
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
  );
  await screen.findByLabelText(/replaces v4/);
  click("Close");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  click("Publish policy edge-seoul");
  await screen.findByRole("alert");
  expect(reads).toBe(2);
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: "Publish policy" })).toBeNull();
});

test("a refresh that confirms revocation keeps the open policy draft for copying only", async () => {
  let finishRefresh!: () => void;
  const refresh = new Promise<void>((resolve) => {
    finishRefresh = resolve;
  });
  let lists = 0;
  const publishPolicy = rs.fn(() => ({ version: 5n }));
  open({
    listInstallations: async () => {
      if (++lists === 1) return { installations: [installation()] };
      await refresh;
      return {
        installations: lists === 2 ? [installation({ revoked: true })] : [],
      };
    },
    getInstallation: () => ({
      installation: installation(),
      configurationJson: '{"initial":{}}',
    }),
    publishPolicy,
  });
  await screen.findByText("Serving");
  click("Refresh");
  await waitFor(() => expect(lists).toBe(2));
  click("Publish policy edge-seoul");
  const dialog = within(screen.getByRole("dialog"));
  const editor = await dialog.findByRole<HTMLTextAreaElement>("textbox");
  const draft = '{"unsaved":{}}';
  fireEvent.change(editor, { target: { value: draft } });
  const confirm = dialog.getByRole<HTMLInputElement>("checkbox");
  fireEvent.click(confirm);
  expect(confirm.checked).toBe(true);

  finishRefresh();
  await within(screen.getByText("edge-seoul").closest("tr")!).findByText(
    "Revoked",
  );
  expect(dialog.getByRole("alert").textContent).toMatch(/revoked/i);
  expect(dialog.getByRole("textbox")).toBe(editor);
  expect(editor.value).toBe(draft);
  expect(editor.readOnly).toBe(true);
  expect(editor.disabled).toBe(false);
  expect(confirm.disabled).toBe(true);
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Publish policy",
  });
  expect(submit.disabled).toBe(true);
  await act(async () => {
    fireEvent.submit(submit.form!);
  });
  expect(publishPolicy).not.toHaveBeenCalled();

  click("Refresh");
  await waitFor(() => expect(screen.queryByText("edge-seoul")).toBeNull());
  expect(editor.value).toBe(draft);
  expect(editor.readOnly).toBe(true);
  expect(submit.disabled).toBe(true);
});

test("a revoked installation reported by the policy read does not offer publication", async () => {
  const published: unknown[] = [];
  open({
    listInstallations: () => ({
      installations: [installation({ version: 2n })],
    }),
    getInstallation: () => ({
      installation: installation({ version: 2n, revoked: true }),
      configurationJson: '{"w":{}}',
    }),
    publishPolicy: (request) => {
      published.push(request);
      throw new ConnectError("revoked", Code.FailedPrecondition);
    },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
  );
  const dialog = within(await screen.findByRole("dialog"));
  const alert = await dialog.findByRole("alert");
  expect(alert.textContent).toContain("revoked");
  expect(dialog.queryByRole("textbox")).toBeNull();
  expect(dialog.queryByLabelText(/Replace the policy/)).toBeNull();
  expect(dialog.queryByRole("button", { name: "Publish policy" })).toBeNull();
  expect(published).toEqual([]);
});

test.each([
  ["formats a policy when the formatted text is exactly 2 MiB", 0, true],
  ["keeps the compact policy when formatting adds a byte too many", 1, false],
  ["keeps the compact policy when it is already exactly 2 MiB", 5, false],
] as const)("%s", async (_name, bytesOverFormattedLimit, useFormatted) => {
  const limit = 2 << 20;
  const valueBytes =
    limit -
    Buffer.byteLength(JSON.stringify({ w: "" }, null, 2)) +
    bytesOverFormattedLimit;
  const policy = {
    w: "é".repeat(Math.floor(valueBytes / 2)) + "a".repeat(valueBytes % 2),
  };
  const configurationJson = JSON.stringify(policy);
  const formatted = JSON.stringify(policy, null, 2);
  expect(Buffer.byteLength(formatted)).toBe(limit + bytesOverFormattedLimit);
  const expected = useFormatted ? formatted : configurationJson;
  const published: { configurationJson: string; expectedVersion: bigint }[] =
    [];
  open({
    getInstallation: () => ({
      installation: installation({ version: 5n }),
      configurationJson,
    }),
    publishPolicy: ({ configurationJson, expectedVersion }) => {
      published.push({ configurationJson, expectedVersion });
      return { version: 6n };
    },
  });

  fireEvent.click(
    await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
  );
  const editor =
    await screen.findByLabelText<HTMLTextAreaElement>(/replaces v5/);
  expect(editor.value === expected).toBe(true);
  fireEvent.click(screen.getByLabelText(/Replace the policy/));
  click("Publish policy");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  expect(published).toHaveLength(1);
  expect(published[0]?.configurationJson === expected).toBe(true);
  expect(published[0]?.expectedVersion).toBe(5n);
});

test("the policy editor preserves numbers that cannot round-trip through JSON.parse", async () => {
  const configurationJson = '{"w":{"BudgetUSDMicros":9007199254740993}}';
  open({
    getInstallation: () => ({
      installation: installation({ version: 5n }),
      configurationJson,
    }),
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Publish policy edge-seoul" }),
  );
  const editor =
    await screen.findByLabelText<HTMLTextAreaElement>(/replaces v5/);
  expect(editor.value).toBe(configurationJson);
});

test("rotation and revocation act on the selected installation", async () => {
  const calls: string[] = [];
  let revoked = false;
  open({
    listInstallations: () => ({ installations: [installation({ revoked })] }),
    rotateInstallation: ({ installationId }) => {
      calls.push("rotate " + installationId);
      return {
        credentials: { installationId, token: "dgh_next" },
      };
    },
    revokeInstallation: ({ installationId }) => {
      calls.push("revoke " + installationId);
      revoked = true;
      return {};
    },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Rotate edge-seoul" }),
  );
  fireEvent.click(screen.getByLabelText("Replace both credentials"));
  click("Rotate credentials");
  await screen.findByText("dgh_next");
  click("I stored both credentials");

  click("Revoke edge-seoul");
  fireEvent.click(screen.getByLabelText(/Permanently revoke/));
  click("Revoke installation");
  await screen.findByText("Revoked");
  expect(calls).toEqual(["rotate " + ID, "revoke " + ID]);
  expect(
    screen.queryByRole("button", { name: "Rotate edge-seoul" }),
  ).toBeNull();
  expect(
    screen.getByRole("button", { name: "Details edge-seoul" }),
  ).toBeTruthy();
});

test("a pending revocation stays pending across a dialog close and reopen", async () => {
  const revocations: (() => void)[] = [];
  let lists = 0;
  open({
    listInstallations: () => {
      lists += 1;
      if (lists > 1) throw new ConnectError("list failed", Code.Internal);
      return { installations: [installation()] };
    },
    revokeInstallation: () =>
      new Promise((resolve) => {
        revocations.push(() => resolve({}));
      }),
  });
  await screen.findByText("Serving");

  click("Revoke edge-seoul");
  // Submitting without confirmation sends nothing.
  click("Revoke installation");
  expect(revocations).toHaveLength(0);
  fireEvent.click(screen.getByLabelText(/Permanently revoke/));
  click("Revoke installation");
  await waitFor(() => expect(revocations).toHaveLength(1));

  // happy-dom does not close a modal dialog on Escape. Calling close fires
  // the same close event that the browser sends after Escape.
  await act(async () => {
    screen.getByRole<HTMLDialogElement>("dialog").close();
  });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  click("Revoke edge-seoul");
  const confirmation =
    screen.getByLabelText<HTMLInputElement>(/Permanently revoke/);
  const submit = screen.getByRole<HTMLButtonElement>("button", {
    name: "Revoke installation",
  });
  expect(confirmation.disabled).toBe(true);
  expect(submit.disabled).toBe(false);
  expect(submit.getAttribute("aria-disabled")).toBe("true");
  fireEvent.click(confirmation);
  click("Revoke installation");
  expect(revocations).toHaveLength(1);

  await act(async () => {
    for (const resolve of revocations) resolve();
  });
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Could not verify",
  );
  await waitFor(() =>
    expect(submit.getAttribute("aria-disabled")).not.toBe("true"),
  );
  expect(revocations).toHaveLength(1);
  expect(screen.getByText("Revoked")).toBeTruthy();
  expect(screen.queryByText("Serving")).toBeNull();
});

test("a confirmed revocation stays revoked when the list refresh fails", async () => {
  let failList = false;
  let listRevoked = false;
  let revokes = 0;
  open({
    listInstallations: () => {
      if (failList) throw new ConnectError("fixture", Code.Internal);
      return { installations: [installation({ revoked: listRevoked })] };
    },
    revokeInstallation: () => {
      revokes += 1;
      failList = true;
      return {};
    },
  });
  const before = (await screen.findByText("edge-seoul")).closest("tr")!;
  expect(within(before).getByText("Serving")).toBeTruthy();
  expect(within(before).getAllByRole("button")).toHaveLength(4);

  click("Revoke edge-seoul");
  fireEvent.click(screen.getByLabelText(/Permanently revoke/));
  click("Revoke installation");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Could not verify",
  );
  expect(screen.getByRole("status").textContent).toContain("Stale");
  const row = screen.getByText("edge-seoul").closest("tr")!;
  expect(within(row).getByText("Revoked")).toBeTruthy();
  expect(within(row).queryByText("Serving")).toBeNull();
  expect(
    within(row)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label")),
  ).toEqual(["Details edge-seoul"]);
  expect(revokes).toBe(1);

  failList = false;
  listRevoked = true;
  click("Refresh");
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  await waitFor(() =>
    expect(screen.getByRole("status").textContent).not.toContain("Stale"),
  );
  const refreshedRow = screen.getByText("edge-seoul").closest("tr")!;
  expect(within(refreshedRow).getByText("Revoked")).toBeTruthy();
  expect(
    within(refreshedRow)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label")),
  ).toEqual(["Details edge-seoul"]);
});

test("details identify each UTC usage hour across daylight saving and calendar years", async () => {
  open({
    getInstallation: () => ({
      installation: installation(),
      usage: [
        "2026-11-01T06:00:00Z",
        "2026-11-01T05:00:00Z",
        "2026-02-01T03:00:00Z",
        "2025-02-01T03:00:00Z",
      ].map((hour) => ({ hourUnix: BigInt(Date.parse(hour) / 1000) })),
    }),
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  const usage = await screen.findByRole("region", {
    name: "Hourly usage table",
  });
  const rows = within(usage).getAllByRole("row").slice(1);
  expect(
    rows.map((row) => within(row).getAllByRole("cell")[0].textContent),
  ).toEqual([
    "Nov 1, 2026, 06:00 UTC",
    "Nov 1, 2026, 05:00 UTC",
    "Feb 1, 2026, 03:00 UTC",
    "Feb 1, 2025, 03:00 UTC",
  ]);
});

test("details preserve exact 64-bit token counts for each usage hour", async () => {
  const exactInputs = [9007199254740993n, 9007199254740992n, 5n];
  const exactOutputs = [9007199254740992n, 9007199254740993n, 5n];
  open({
    getInstallation: () => ({
      installation: installation(),
      usage: exactInputs.map((inputTokens, index) => ({
        hourUnix: BigInt(3 - index) * 3600n,
        inputTokens,
        outputTokens: exactOutputs[index],
      })),
    }),
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  const usage = await screen.findByRole("region", {
    name: "Hourly usage table",
  });
  const rows = within(usage).getAllByRole("row").slice(1);
  const column = (index: number) =>
    rows.map((row) => within(row).getAllByRole("cell")[index].textContent);
  expect(column(2)).toEqual([
    "9,007,199,254,740,993",
    "9,007,199,254,740,992",
    "5",
  ]);
  expect(column(3)).toEqual([
    "9,007,199,254,740,992",
    "9,007,199,254,740,993",
    "5",
  ]);
});

test("details load older usage from the oldest returned hour", async () => {
  const bounds: bigint[] = [];
  open({
    getInstallation: ({ beforeUnix }) => {
      bounds.push(beforeUnix);
      const first = beforeUnix === 0n;
      return {
        installation: installation(),
        usage: Array.from({ length: first ? 168 : 1 }, (_, index) => ({
          hourUnix: (first ? 1000n : 832n) * 3600n - BigInt(index) * 3600n,
          requests: first ? 1n : 77n,
        })),
      };
    },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "Load older usage" }),
  );
  await screen.findByText("77");
  expect(bounds).toEqual([0n, 833n * 3600n]);
  expect(screen.queryByRole("button", { name: "Load older usage" })).toBeNull();
});

test("details show an older usage failure beside the pagination control and retry the oldest hour", async () => {
  const bounds: bigint[] = [];
  let calls = 0;
  open({
    getInstallation: ({ beforeUnix }) => {
      bounds.push(beforeUnix);
      calls += 1;
      if (beforeUnix === 0n)
        return {
          installation: installation(),
          usage: Array.from({ length: 168 }, (_, index) => ({
            hourUnix: 1000n * 3600n - BigInt(index) * 3600n,
            requests: 1n,
          })),
        };
      if (calls === 2) throw new ConnectError("fixture", Code.Internal);
      return {
        installation: installation(),
        usage: Array.from({ length: 3 }, (_, index) => ({
          hourUnix: 832n * 3600n - BigInt(index) * 3600n,
          requests: 77n + BigInt(index),
        })),
      };
    },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  const details = within(await screen.findByRole("dialog"));
  const table = await details.findByRole("region", {
    name: "Hourly usage table",
  });
  const rows = () => within(table).getAllByRole("row").slice(1);
  expect(rows()).toHaveLength(168);

  fireEvent.click(details.getByRole("button", { name: "Load older usage" }));
  const alert = await details.findByRole("alert");
  expect(alert.textContent).toContain("Could not verify");
  expect(rows()).toHaveLength(168);
  const controls = details.getByRole("button", {
    name: "Load older usage",
  }).parentElement!;
  expect(controls.contains(alert)).toBe(true);
  expect(
    table.compareDocumentPosition(alert) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();

  fireEvent.click(details.getByRole("button", { name: "Load older usage" }));
  await waitFor(() => expect(rows()).toHaveLength(171));
  expect(bounds).toEqual([0n, 833n * 3600n, 833n * 3600n]);
  expect(details.queryByRole("alert")).toBeNull();
  expect(
    details.queryByRole("button", { name: "Load older usage" }),
  ).toBeNull();
});

test("details use a newer installation snapshot returned while loading older usage", async () => {
  const initial = installation({
    version: 2n,
    status: { ...serving, version: 2n, held: 0n },
  });
  const newer = installation({
    version: 3n,
    revoked: true,
    status: { ...serving, version: 3n, held: 5n },
  });
  let olderLoads = 0;
  open({
    listInstallations: () => ({ installations: [initial] }),
    getInstallation: ({ beforeUnix }) => {
      if (beforeUnix === 0n) {
        return {
          installation: initial,
          configurationJson: '{"first":{"workspace":"first"}}',
          usage: Array.from({ length: 168 }, (_, index) => ({
            hourUnix: (1000n - BigInt(index)) * 3600n,
            requests: 1n,
          })),
        };
      }
      olderLoads += 1;
      if (olderLoads === 1) throw new ConnectError("fixture", Code.Internal);
      return {
        installation: newer,
        configurationJson: '{"second":{"workspace":"second"}}',
        usage: Array.from({ length: 3 }, (_, index) => ({
          hourUnix: (832n - BigInt(index)) * 3600n,
          requests: 2n,
        })),
      };
    },
  });

  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  const details = within(await screen.findByRole("dialog"));
  await details.findByText("Published policy (v2)");
  const fact = (label: string) => details.getByText(label).nextElementSibling;
  const usage = details.getByRole("region", { name: "Hourly usage table" });
  const policyText = () =>
    details
      .getByText(/^Published policy/)
      .closest("details")
      ?.querySelector("pre")?.textContent;
  expect(fact("Status")?.textContent).toBe("Serving");
  expect(fact("Held events")?.textContent).toBe("0");
  expect(within(usage).getAllByRole("row")).toHaveLength(1 + 168);
  expect(policyText()).toContain('"first"');

  click("Load older usage");
  expect((await details.findByRole("alert")).textContent).toContain(
    "Could not verify",
  );
  expect(within(usage).getAllByRole("row")).toHaveLength(1 + 168);

  click("Load older usage");
  await waitFor(() => expect(details.queryByRole("alert")).toBeNull());
  await waitFor(() => expect(fact("Status")?.textContent).toBe("Revoked"));
  expect(fact("Held events")?.textContent).toBe("5");
  expect(fact("Active policy")?.textContent).toBe("v3");
  expect(within(usage).getAllByRole("row")).toHaveLength(1 + 171);
  expect(details.getByText("Published policy (v3)")).toBeTruthy();
  expect(policyText()).toContain('"second"');
  expect(policyText()).not.toContain('"first"');
});

test.each([
  ["a newer", now + 1n, "v5"],
  ["an older", now - 1n, "v4"],
] as const)(
  "older usage updates the published policy when it carries %s status report",
  async (_scenario, reportedUnix, activeVersion) => {
    open({
      getInstallation: ({ beforeUnix }) =>
        beforeUnix === 0n
          ? {
              installation: installation(),
              configurationJson: '{"first":{}}',
              usage: Array.from({ length: 168 }, (_, index) => ({
                hourUnix: (1000n - BigInt(index)) * 3600n,
              })),
            }
          : {
              installation: installation({
                version: 5n,
                reportedUnix,
                status: { ...serving, version: 5n },
              }),
              configurationJson: '{"second":{}}',
              usage: [{ hourUnix: 832n * 3600n, requests: 77n }],
            },
    });
    fireEvent.click(
      await screen.findByRole("button", { name: "Details edge-seoul" }),
    );
    const details = within(screen.getByRole("dialog"));
    await details.findByText("Published policy (v4)");
    click("Load older usage");
    await details.findByText("77");
    const usage = details.getByRole("region", { name: "Hourly usage table" });
    expect(within(usage).getAllByRole("row")).toHaveLength(1 + 169);
    expect(
      details.getByText("Active policy").nextElementSibling?.textContent,
    ).toBe(activeVersion);
    const summary = details.getByText("Published policy (v5)");
    fireEvent.click(summary);
    expect(summary.closest("details")?.querySelector("pre")?.textContent).toBe(
      JSON.stringify({ second: {} }, null, 2),
    );
  },
);

test("details distinguish an unreported held-event count from zero", async () => {
  let listed = installation({ status: undefined, reportedUnix: 0n });
  open({
    listInstallations: () => ({ installations: [listed] }),
    getInstallation: () => ({ installation: listed }),
  });
  await screen.findByText("Not connected");
  click("Details edge-seoul");
  let details = within(await screen.findByRole("dialog"));
  const heldEvents = () =>
    details.getByText("Held events").nextElementSibling?.textContent;
  await waitFor(() => expect(heldEvents()).toBe("None reported"));

  click("Close");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  listed = installation({ status: { ...serving, held: 0n } });
  click("Refresh");
  await screen.findByText("Serving");
  click("Details edge-seoul");
  details = within(await screen.findByRole("dialog"));
  await waitFor(() => expect(heldEvents()).toBe("0"));
});

test("details use the newer list report during a delayed, failed, or older detail refresh", async () => {
  const minute = now - (now % 60n);
  const initial = installation({ reportedUnix: minute - 5n });
  const newer = installation({
    reportedUnix: minute,
    version: 8n,
    status: {
      ...serving,
      serving: false,
      version: 7n,
      lastSyncUnix: minute - 90n,
      expiresUnix: now + 250n,
      held: 11n,
    },
  });
  const initialDetail = {
    installation: initial,
    configurationJson: '{"initial":{}}',
    usage: [{ hourUnix: 3600n, requests: 23n }],
  };
  let failRead!: (error: ConnectError) => void;
  const blocked = new Promise<typeof initialDetail>((_, reject) => {
    failRead = reject;
  });
  let listed = initial;
  let detailReads = 0;
  const { queryClient } = open({
    listInstallations: () => ({ installations: [listed] }),
    getInstallation: () => {
      detailReads += 1;
      if (detailReads === 1) return initialDetail;
      if (detailReads === 2) return blocked;
      return {
        ...initialDetail,
        installation: installation({ reportedUnix: minute - 5n, version: 5n }),
        configurationJson: '{"updated":{}}',
      };
    },
  });
  // The embedded Console keeps cached details available when a dialog reopens.
  queryClient.setDefaultOptions({
    queries: { ...queryClient.getDefaultOptions().queries, gcTime: Infinity },
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  let details = within(screen.getByRole("dialog"));
  await details.findByText("Published policy (v4)");
  expect(details.getByText("Serving")).toBeTruthy();
  click("Close");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  listed = newer;
  click("Refresh");
  await screen.findByText("Not serving");
  click("Details edge-seoul");
  details = within(screen.getByRole("dialog"));
  const fact = (label: string) => details.getByText(label).nextElementSibling;
  const time = (seconds: bigint) =>
    formatDateTime(new Date(Number(seconds) * 1000).toISOString());
  const expectNewerReport = () => {
    expect(fact("Status")?.textContent).toBe("Not serving");
    expect(fact("Last report")?.textContent).toBe(time(minute));
    expect(fact("Active policy")?.textContent).toBe("v7");
    expect(fact("Lease expires")?.textContent).toBe(time(now + 250n));
    expect(fact("Last sync")?.textContent).toBe(time(minute - 90n));
    expect(fact("Held events")?.textContent).toBe("11");
  };
  expect((await details.findByRole("status")).textContent).toBe(
    "Loading details…",
  );
  expectNewerReport();
  expect(details.getByText("Published policy (v4)")).toBeTruthy();
  expect(details.getByText("23")).toBeTruthy();

  failRead(new ConnectError("fixture", Code.Internal));
  expect((await details.findByRole("alert")).textContent).toContain(
    "Could not verify",
  );
  expect(details.queryByRole("status")).toBeNull();
  expectNewerReport();

  click("Close");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  click("Details edge-seoul");
  details = within(screen.getByRole("dialog"));
  await details.findByText("Published policy (v5)");
  expect(details.queryByRole("alert")).toBeNull();
  expectNewerReport();
});

test("details retain a newer report across stale reads and honor revocation from the list", async () => {
  const current = installation({
    reportedUnix: now + 5n,
    status: { ...serving, serving: false },
  });
  let listed = installation();
  let detail = current;
  const { queryClient } = open({
    listInstallations: () => ({ installations: [listed] }),
    getInstallation: () => ({ installation: detail }),
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Details edge-seoul" }),
  );
  const details = within(screen.getByRole("dialog"));
  await details.findByText("Not serving");

  detail = installation();
  await queryClient.refetchQueries({ type: "active" });
  await waitFor(() => expect(details.queryByRole("status")).toBeNull());
  expect(details.getByText("Not serving")).toBeTruthy();

  listed = installation({ revoked: true });
  click("Refresh");
  await details.findByText("Revoked");
});

test("details keep out-of-range dates local to their report facts", async () => {
  const validExpiry = now + 300n;
  const validSync = now - 90n;
  let detail = installation({
    status: {
      ...serving,
      expiresUnix: validExpiry,
      lastSyncUnix: 17_000_000_000_000n,
    },
  });
  const { queryClient } = open({
    getInstallation: () => ({ installation: detail }),
  });

  await screen.findByRole("button", { name: "Details edge-seoul" });
  click("Details edge-seoul");
  let details = within(screen.getByRole("dialog"));
  await details.findByText("Lease expires");
  const fact = (label: string) => details.getByText(label).nextElementSibling;
  const time = (seconds: bigint) =>
    formatDateTime(new Date(Number(seconds) * 1000).toISOString());
  expect(fact("Status")?.textContent).toBe("Serving");
  expect(fact("Lease expires")?.textContent).toBe(time(validExpiry));
  await waitFor(() =>
    expect(fact("Last sync")?.textContent).toBe("Unsupported date"),
  );
  expect(details.getByText("edge-seoul")).toBeTruthy();
  expect(screen.getByRole("heading", { name: "Installations" })).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Details edge-seoul" }),
  ).toBeTruthy();

  detail = installation({
    status: {
      ...serving,
      expiresUnix: 9_000_000_000_000n,
      lastSyncUnix: validSync,
    },
  });
  await queryClient.refetchQueries({ type: "active" });
  await waitFor(() =>
    expect(fact("Lease expires")?.textContent).toBe("Unsupported date"),
  );
  // An invalid expiry must not hide a valid last-sync value either.
  expect(fact("Last sync")?.textContent).toBe(time(validSync));

  detail = installation({
    status: { ...serving, expiresUnix: 0n, lastSyncUnix: 0n },
  });
  await queryClient.refetchQueries({ type: "active" });
  await waitFor(() =>
    expect(fact("Lease expires")?.textContent).toBe("None reported"),
  );
  expect(fact("Last sync")?.textContent).toBe("None reported");
});

test("a failed refresh keeps a previously empty list and marks it stale", async () => {
  let calls = 0;
  open({
    listInstallations: () => {
      calls += 1;
      if (calls > 1) throw new ConnectError("fixture", Code.Internal);
      return { installations: [] };
    },
  });
  await screen.findByText("No installations yet");
  click("Refresh");
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Could not verify",
  );
  expect(calls).toBe(2);
  expect(screen.getByText("No installations yet")).toBeTruthy();
  expect(screen.getByRole("status").textContent).toContain("Stale");
});

test("a refresh reloads the list and a failure keeps the known rows", async () => {
  let listed = installation();
  let calls = 0;
  open({
    listInstallations: () => {
      calls += 1;
      if (calls > 2) throw new ConnectError("fixture", Code.Internal);
      return { installations: [listed] };
    },
  });
  await screen.findByText("edge-seoul");
  listed = installation({ status: { ...serving, serving: false } });
  click("Refresh");
  await screen.findByText("Not serving");
  click("Refresh");
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Could not verify",
  );
  expect(calls).toBe(3);
  expect(screen.getByText("edge-seoul")).toBeTruthy();
  expect(screen.getByText("Not serving")).toBeTruthy();
});

test("a policy must be one JSON object within the size limit", () => {
  expect(checkPolicy('{"w":{}}')).toBe('{"w":{}}');
  for (const text of ["", "[]", "null", '"text"', "1"])
    expect(() => checkPolicy(text)).toThrow();
  const value = "é".repeat((1 << 20) - 4);
  const maximum = JSON.stringify({ w: value });
  expect(Buffer.byteLength(maximum)).toBe(2 << 20);
  expect(checkPolicy(maximum) === maximum).toBe(true);
  expect(() => checkPolicy(JSON.stringify({ w: value + "a" }))).toThrow(
    new FormError("cloud.policyTooLarge"),
  );
});

test("installations table exposes mobile card labels and responsive layout rules", async () => {
  open({});
  const row = (await screen.findByText("edge-seoul")).closest("tr")!;
  expect(row.classList.contains("installation-row")).toBe(true);
  expect(row.closest("table")?.classList.contains("installations-table")).toBe(
    true,
  );
  const labeledCells = Array.from(row.querySelectorAll("td[data-label]")).map(
    (cell) => cell.getAttribute("data-label"),
  );
  expect(labeledCells).toEqual(["Name", "Status", "Policy", "Last report"]);
  const actions = row.querySelector(".installation-actions");
  expect(actions).toBeTruthy();
  expect(within(actions as HTMLElement).getAllByRole("button")).toHaveLength(4);

  const css = readFileSync(
    new URL("./installations.css", import.meta.url),
    "utf8",
  );
  expect(css).toContain("@media (max-width: 760px)");
  expect(css).toContain("grid-template-columns: repeat(2, minmax(0, 1fr))");
  expect(css).toContain("@media (max-width: 600px)");
  expect(css).toContain(".installation-secret");
});
