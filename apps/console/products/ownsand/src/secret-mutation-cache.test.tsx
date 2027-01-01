// SPDX-License-Identifier: Apache-2.0
// The one-time secrets of the creation forms (API key, enrollment token,
// invitation link) never stay in the shared QueryClient caches.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import type { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Replaces the one-time secret of each creation response with a known value. */
function withSyntheticSecrets(
  inner: Transport,
  secrets: Record<string, [field: string, value: string]>,
): Transport {
  return {
    ...inner,
    async unary(method, ...rest) {
      const response = await inner.unary(method, ...rest);
      const replacement = secrets[method.name];
      if (replacement !== undefined) {
        (response.message as unknown as Record<string, string>)[
          replacement[0]
        ] = replacement[1];
      }
      return response;
    },
  };
}

/** Whether a mutation or a query of the client holds `secret` anywhere. */
function cacheHolds(queryClient: QueryClient, secret: string): boolean {
  const text = (value: unknown) =>
    JSON.stringify(value, (_, part) =>
      typeof part === "bigint" ? part.toString() : part,
    );
  const held = [
    ...queryClient
      .getMutationCache()
      .getAll()
      .map(({ state }) => text([state.data, state.variables, state.context])),
    ...queryClient
      .getQueryCache()
      .getAll()
      .map(({ state }) => text(state.data)),
  ];
  return held.some((entry) => entry.includes(secret));
}

const succeededMutations = (queryClient: QueryClient) =>
  queryClient
    .getMutationCache()
    .getAll()
    .filter(({ state }) => state.status === "success");

interface Form {
  name: string;
  path: string;
  opener: string;
  dialog: string;
  submit: string;
  method: string;
  /** The one-time dialog that a success opens and the label of its value. */
  secretDialog: string;
  secretLabel: string;
  /** The field of the response that carries the secret. */
  field: string;
  /** The synthetic secret that the response carries. */
  secret: string;
  /** What the one-time dialog shows for the secret. */
  shown: string;
  /** The read that the success refreshes. */
  refreshed: string;
  fill?: (dialog: HTMLElement) => Promise<void>;
}

const FORMS: Form[] = [
  {
    name: "API key",
    path: `/orgs/${MOCK_IDS.acme}/api-keys`,
    opener: "Create API key",
    dialog: "Create an API key",
    submit: "Create key",
    method: "CreateApiKey",
    secretDialog: "Your new API key",
    secretLabel: "API key",
    field: "apiKeySecret",
    secret: "osk_synthetic-api-key-secret",
    shown: "osk_synthetic-api-key-secret",
    refreshed: "ListApiKeys",
    fill: async (dialog) => {
      await act(async () => {
        fireEvent.input(within(dialog).getByRole("textbox", { name: "Name" }), {
          target: { value: "deploy-bot" },
        });
      });
    },
  },
  {
    name: "enrollment token",
    path: `/orgs/${MOCK_IDS.acme}/enrollment-tokens`,
    opener: "Create token",
    dialog: "Create an enrollment token",
    submit: "Create token",
    method: "CreateEnrollmentToken",
    secretDialog: "Your new enrollment token",
    secretLabel: "Enrollment token",
    field: "enrollmentToken",
    secret: "ose_synthetic-enrollment-token",
    shown: "ose_synthetic-enrollment-token",
    refreshed: "ListEnrollmentTokens",
  },
  {
    name: "invitation",
    path: `/orgs/${MOCK_IDS.acme}/members`,
    opener: "Invite someone",
    dialog: "Invite someone",
    submit: "Create link",
    method: "CreateInvitation",
    secretDialog: "Your invitation link",
    secretLabel: "Invitation link",
    field: "invitationSecret",
    secret: "osi_synthetic-invitation-secret",
    shown: "#secret=osi_synthetic-invitation-secret",
    refreshed: "ListInvitations",
  },
];

describe.each(FORMS)("$name creation", (form) => {
  function start(hold: boolean) {
    const held = holdingTransport(
      [form.method],
      () => hold,
      withSyntheticSecrets(createMockTransport(), {
        [form.method]: [form.field, form.secret],
      }),
    );
    const { queryClient } = renderConsole(form.path, {
      transport: held.transport,
    });
    return { held, queryClient };
  }

  async function openAndSubmit() {
    const openers = await screen.findAllByRole("button", { name: form.opener });
    await act(async () => {
      fireEvent.click(openers[0]!);
    });
    await settle(60);
    const dialog = await screen.findByRole("dialog", { name: form.dialog });
    await form.fill?.(dialog);
    await settle();
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: form.submit }),
      );
    });
    await settle();
    return dialog;
  }

  test("shows the secret once and keeps it out of the mutation cache", async () => {
    const { held, queryClient } = start(false);
    await openAndSubmit();
    const shown = await screen.findByRole("dialog", {
      name: form.secretDialog,
    });
    expect(
      (within(shown).getByLabelText(form.secretLabel) as HTMLTextAreaElement)
        .value,
    ).toContain(form.shown);
    expect(held.seen[form.method]).toBe(1);

    // The request ran as a mutation that succeeded and kept no response.
    await waitFor(() =>
      expect(succeededMutations(queryClient)).toHaveLength(1),
    );
    const [mutation] = succeededMutations(queryClient);
    expect(mutation!.state.data).toBeUndefined();
    expect(cacheHolds(queryClient, form.secret)).toBe(false);

    await act(async () => {
      fireEvent.click(within(shown).getByRole("button", { name: "Done" }));
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByText(new RegExp(form.secret))).toBeNull();
    expect(cacheHolds(queryClient, form.secret)).toBe(false);
  });

  test("a response after the opening was dismissed shows no secret, refreshes the list and keeps the cache clean", async () => {
    const { held, queryClient } = start(true);
    const dialog = await openAndSubmit();
    await waitFor(() => expect(held.calls[form.method]).toHaveLength(1));
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();

    const reads = held.seen[form.refreshed] ?? 0;
    await act(async () => {
      held.calls[form.method]![0]!.settle();
    });
    await waitFor(() =>
      expect(held.seen[form.refreshed] ?? 0).toBeGreaterThan(reads),
    );
    await waitFor(() =>
      expect(succeededMutations(queryClient)).toHaveLength(1),
    );
    await settle(60);

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body.textContent).not.toContain(form.secret);
    expect(succeededMutations(queryClient)[0]!.state.data).toBeUndefined();
    expect(cacheHolds(queryClient, form.secret)).toBe(false);
  });

  test("a failed request keeps its error in the mutation cache and shows no secret", async () => {
    const held = holdingTransport([form.method], () => true);
    const { queryClient } = renderConsole(form.path, {
      transport: held.transport,
    });
    const dialog = await openAndSubmit();
    await waitFor(() => expect(held.calls[form.method]).toHaveLength(1));
    await act(async () => {
      held.calls[form.method]![0]!.settle(new Error("the request failed"));
    });
    await settle(100);
    expect(dialog.querySelector(".notice-error")).not.toBeNull();
    expect(
      screen.queryByRole("dialog", { name: form.secretDialog }),
    ).toBeNull();
    const [mutation] = queryClient.getMutationCache().getAll();
    expect(mutation!.state.status).toBe("error");
  });
});
