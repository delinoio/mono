// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  describe,
  expect,
  rs,
  test,
  beforeEach,
  afterEach,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import type { DescMethodUnary } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createQueryOptions,
} from "@connectrpc/connect-query";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkRemovalInProgressSchema,
  OwnSandLinkService,
  type RemoveOwnSandLinkRequest,
  type SetOwnSandLinkRequest,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { isCancelledError } from "@tanstack/react-query";
import { invalidateServices, PAGE_SIZE } from "./api.ts";
import type { InitialLanguage } from "delino-i18n/react";
import { loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  type I18nState,
  renderConsole,
  settle,
  click,
  type,
  failingTransport,
  storedText,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("OwnSand link", () => {
  test("an INVALID link shows a banner on every organization route", async () => {
    for (const section of ["", "/requests", "/members"]) {
      renderConsole(`/orgs/${MOCK_IDS.northwind}${section}`);
      const banner = await screen.findByRole("alert", { name: "OwnSand link" });
      expect(banner.textContent).toContain("Runners are not starting");
      expect(
        within(banner)
          .getByRole("link", { name: "Go to integrations" })
          .getAttribute("href"),
      ).toBe(`/orgs/${MOCK_IDS.northwind}/integrations`);
      cleanup();
    }
  });

  test("links OwnSand with a password field that is cleared, then shows only when the key was set", async () => {
    renderConsole(`/orgs/${MOCK_IDS.globex}/integrations`);
    await click(await screen.findByRole("button", { name: "Link OwnSand" }));
    await settle(60);
    const dialog = screen.getByRole("dialog", { name: "Link OwnSand" });
    expect(document.activeElement).toBe(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
    );
    const key = dialog.querySelector<HTMLInputElement>(
      'input[type="password"]',
    );
    expect(key).not.toBeNull();
    await type(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
      "0193a000-0000-7000-8000-00000000aaaa",
    );
    await type(key!, "osk_secret_value_123");
    await click(within(dialog).getByRole("button", { name: "Link" }));
    await settle(80);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(await screen.findByText(/^Set at /)).toBeTruthy();
    expect(document.body.textContent).not.toContain("osk_secret_value_123");
    expect(storedText()).not.toContain("osk_secret_value_123");
    // The replace dialog opens empty and focuses its only input.
    await click(screen.getByRole("button", { name: "Replace API key" }));
    await settle(60);
    const replace = screen.getByRole("dialog", { name: "Replace the API key" });
    const input = replace.querySelector<HTMLInputElement>(
      'input[type="password"]',
    )!;
    expect(input.value).toBe("");
    expect(document.activeElement).toBe(input);
    await act(async () => {
      fireEvent.keyDown(replace, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test.each([
    ["Replace API key", "Replace the API key", "Replace key", "SetOwnSandLink"],
    [
      "Remove link",
      "Remove the OwnSand link?",
      "Remove link",
      "RemoveOwnSandLink",
    ],
  ] as const)(
    "%s resets only this organization's capacity and discards a late response",
    async (opener, title, submit, method) => {
      const transport = createMockTransport();
      const organizationId = MOCK_IDS.acme;
      const queryClient = renderConsole(
        `/orgs/${organizationId}/integrations`,
        {
          transport,
          staleTime: 10_000,
        },
      );
      const capacity = createQueryOptions(
        WorkService.method.getCapacity,
        { organizationId },
        { transport },
      );
      const former = await queryClient.fetchQuery(capacity);
      expect(former.devices.length).toBeGreaterThan(0);
      const unaffected = [
        createQueryOptions(
          WorkService.method.getCapacity,
          { organizationId: MOCK_IDS.northwind },
          { transport },
        ),
        createQueryOptions(
          WorkService.method.getCapacity,
          { organizationId },
          { transport: createMockTransport() },
        ),
      ];
      for (const { queryKey } of unaffected) {
        queryClient.setQueryData(queryKey, former);
      }
      const runners = createQueryOptions(
        WorkService.method.listRunners,
        { organizationId },
        { transport },
      );
      const runnerList = await queryClient.fetchQuery(runners);
      let releaseFormerCapacity!: () => void;
      const formerCapacity = new Promise<typeof former>((resolve) => {
        releaseFormerCapacity = () => resolve(former);
      });
      const pending = queryClient
        .fetchQuery({
          ...capacity,
          staleTime: 0,
          queryFn: () => formerCapacity,
        })
        .catch((error: unknown) => error);
      expect(queryClient.getQueryState(capacity.queryKey)?.fetchStatus).toBe(
        "fetching",
      );

      await click(await screen.findByRole("button", { name: opener }));
      const role = method === "SetOwnSandLink" ? "dialog" : "alertdialog";
      const dialog = within(await screen.findByRole(role, { name: title }));
      if (method === "SetOwnSandLink") {
        await type(dialog.getByLabelText("OwnSand API key"), "osk_fixture");
      }
      await click(dialog.getByRole("button", { name: submit }));
      await waitFor(() =>
        expect(screen.queryByRole(role, { name: title })).toBeNull(),
      );

      expect(queryClient.getQueryData(capacity.queryKey)).toBeUndefined();
      releaseFormerCapacity();
      expect(isCancelledError(await pending)).toBe(true);
      expect(queryClient.getQueryData(capacity.queryKey)).toBeUndefined();
      for (const { queryKey } of unaffected) {
        expect(queryClient.getQueryData(queryKey)).toBe(former);
        expect(queryClient.getQueryState(queryKey)?.isInvalidated).toBe(false);
      }
      expect(queryClient.getQueryData(runners.queryKey)).toBe(runnerList);
      expect(queryClient.getQueryState(runners.queryKey)?.isInvalidated).toBe(
        false,
      );
    },
  );

  test("a rejected key replacement keeps the cached capacity", async () => {
    const transport = failingTransport("SetOwnSandLink", Code.PermissionDenied);
    const organizationId = MOCK_IDS.acme;
    const queryClient = renderConsole(`/orgs/${organizationId}/integrations`, {
      transport,
      staleTime: 10_000,
    });
    const { queryKey, ...options } = createQueryOptions(
      WorkService.method.getCapacity,
      { organizationId },
      { transport },
    );
    const former = await queryClient.fetchQuery({ queryKey, ...options });

    await click(await screen.findByRole("button", { name: "Replace API key" }));
    const dialog = within(
      await screen.findByRole("dialog", { name: "Replace the API key" }),
    );
    await type(dialog.getByLabelText("OwnSand API key"), "osk_bad_fixture");
    await click(dialog.getByRole("button", { name: "Replace key" }));

    expect(await dialog.findByRole("alert")).toBeTruthy();
    expect(queryClient.getQueryData(queryKey)).toBe(former);
    expect(queryClient.getQueryState(queryKey)?.isInvalidated).toBe(false);
  });

  function renderLinkFixture(i18n?: {
    initial: InitialLanguage;
    onState: (state: I18nState) => void;
  }) {
    const mock = createMockTransport();
    let target: string | undefined = MOCK_IDS.ownsandAcme;
    let createTime = { seconds: 1_700_000_000n, nanos: 0 };
    let linkId: string = MOCK_IDS.ownsandAcmeLink;
    const readLink = rs.fn(() => {
      if (target === undefined) return {};
      return {
        link: {
          organizationId: MOCK_IDS.acme,
          ownsandLinkId: linkId,
          ownsandOrganizationId: target,
          state: OwnSandLinkState.ACTIVE,
          credentialSet: true,
          createTime,
        },
      };
    });
    const writes: SetOwnSandLinkRequest[] = [];
    const removals: RemoveOwnSandLinkRequest[] = [];
    const linkTransport = createRouterTransport((router) => {
      router.service(OwnSandLinkService, {
        getOwnSandLink: readLink,
        setOwnSandLink(request) {
          writes.push(request);
          return {};
        },
        removeOwnSandLink(request) {
          removals.push(request);
          target = undefined;
          return {};
        },
      });
    });
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      i18n,
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.parent === OwnSandLinkService
            ? linkTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    return {
      writes,
      removals,
      readLink,
      async refresh(next: string | undefined, creationNanos = 0) {
        target = next;
        createTime = { ...createTime, nanos: creationNanos };
        linkId =
          next === MOCK_IDS.ownsandAcme && creationNanos === 0
            ? MOCK_IDS.ownsandAcmeLink
            : MOCK_IDS.ownsandNorthwindLink;
        await act(() => invalidateServices(queryClient, OwnSandLinkService));
      },
    };
  }

  test("resets only this organization's work list pages after a dismissed removal succeeds", async () => {
    const mock = createMockTransport();
    const otherTransport = createMockTransport();
    let completeRemoval!: () => void;
    const removal = new Promise<void>((resolve) => {
      completeRemoval = resolve;
    });
    const removed = rs.fn();
    const link = createClient(OwnSandLinkService, mock);
    const delayedLink = createRouterTransport((router) => {
      router.rpc(
        OwnSandLinkService.method.removeOwnSandLink,
        async (request) => {
          removed();
          await removal;
          return link.removeOwnSandLink(request);
        },
      );
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return (
          method.name === OwnSandLinkService.method.removeOwnSandLink.name
            ? delayedLink
            : mock
        ).unary(method, ...args);
      },
    };
    const client = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport,
      staleTime: Infinity,
    });

    const resetKeys = [];
    const preservedKeys = [];
    const methods: DescMethodUnary[] = [
      WorkService.method.listRequests,
      WorkService.method.listRunners,
      DevSessionService.method.listDevSessions,
    ];
    for (const schema of methods) {
      for (const includeEnded of [false, true]) {
        for (const [organizationId, listTransport] of [
          [MOCK_IDS.acme, transport],
          [MOCK_IDS.northwind, transport],
          [MOCK_IDS.acme, otherTransport],
        ] as const) {
          const key = createConnectQueryKey({
            schema,
            input: { organizationId, includeEnded, pageSize: PAGE_SIZE },
            transport: listTransport,
            cardinality: "infinite",
          });
          const page = create(schema.output);
          client.setQueryData(key, {
            pages: [page, page],
            pageParams: ["", "next"],
          });
          if (organizationId === MOCK_IDS.acme && listTransport === transport) {
            resetKeys.push(key);
          } else {
            preservedKeys.push(key);
          }
        }
      }
    }
    const finiteKey = createConnectQueryKey({
      schema: WorkService.method.listRequests,
      input: { organizationId: MOCK_IDS.acme },
      transport,
      cardinality: "finite",
    });
    const finiteData = create(WorkService.method.listRequests.output);
    client.setQueryData(finiteKey, finiteData);

    await click(await screen.findByRole("button", { name: "Remove link" }));
    const dialog = screen.getByRole("alertdialog", {
      name: "Remove the OwnSand link?",
    });
    await click(within(dialog).getByRole("button", { name: "Remove link" }));
    expect(removed).toHaveBeenCalledOnce();
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    for (const key of resetKeys) {
      expect(client.getQueryData(key)?.pageParams).toEqual(["", "next"]);
    }

    completeRemoval();
    await screen.findByText("OwnSand is not linked");
    for (const key of resetKeys) {
      expect(client.getQueryData(key)).toBeUndefined();
    }
    for (const key of preservedKeys) {
      expect(client.getQueryData(key)?.pageParams).toEqual(["", "next"]);
    }
    expect(client.getQueryData(finiteKey)).toBe(finiteData);
  });

  async function openReplacement(key: string) {
    await click(await screen.findByRole("button", { name: "Replace API key" }));
    const dialog = screen.getByRole("dialog", { name: "Replace the API key" });
    const input =
      within(dialog).getByLabelText<HTMLInputElement>("OwnSand API key");
    await type(input, key);
    return {
      dialog,
      input,
      submit: within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Replace key",
      }),
    };
  }

  test.each([
    ["removed", undefined],
    ["changed", MOCK_IDS.ownsandNorthwind],
  ] as const)(
    "disables a replacement opening when the link is %s",
    async (_, next) => {
      const { writes, refresh } = renderLinkFixture();
      const { dialog, input, submit } = await openReplacement("osk_stale");

      await refresh(next);

      const notice = await within(dialog).findByRole("alert");
      expect(notice.textContent).toContain("Close this dialog and start again");
      expect(input.value).toBe("");
      expect(input.disabled).toBe(true);
      expect(submit.disabled).toBe(true);

      await refresh(MOCK_IDS.ownsandAcme);
      expect(within(dialog).getByRole("alert")).toBeTruthy();
      expect(submit.disabled).toBe(true);
      await refresh(next);

      await click(submit);
      // Simulate the form submission that Enter can trigger.
      await act(async () => fireEvent.submit(submit.form!));
      expect(writes).toHaveLength(0);

      await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

      if (next === undefined) {
        expect(
          screen.getByRole("button", { name: "Link OwnSand" }),
        ).toBeTruthy();
      } else {
        const replacement = await openReplacement("osk_fresh");
        await click(replacement.submit);
        expect(writes).toMatchObject([
          { ownsandOrganizationId: next, ownsandApiKey: "osk_fresh" },
        ]);
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      }
    },
  );

  test("names the Integrations page the same way in the Korean heading, navigation and stale alert", async () => {
    const initial = await loadInitialLanguage(["en-US"]);
    let i18n: I18nState | undefined;
    const { refresh } = renderLinkFixture({
      initial,
      onState: (state) => (i18n = state),
    });
    const { dialog } = await openReplacement("osk_stale");

    await act(async () => {
      await i18n!.setLanguage("ko");
    });
    await settle();
    await refresh(MOCK_IDS.ownsandNorthwind);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain("연동 페이지에서 다시 시작하세요.");
    expect(notice.textContent).not.toContain("통합 페이지");
    expect(screen.getByRole("heading", { name: "연동" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "연동" })).toBeTruthy();
  });

  test("replaces the key for the original organization after an unchanged refresh", async () => {
    const { writes, readLink, refresh } = renderLinkFixture();
    const { input, submit } = await openReplacement("osk_replacement");

    await refresh(MOCK_IDS.ownsandAcme);
    expect(input.value).toBe("osk_replacement");
    expect(submit.disabled).toBe(false);
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    expect(writes).toMatchObject([
      {
        organizationId: MOCK_IDS.acme,
        ownsandOrganizationId: MOCK_IDS.ownsandAcme,
        ownsandApiKey: "osk_replacement",
        expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit);
  });

  /**
   * A control plane whose SetOwnSandLink always fails with `failure`. After
   * the failure the link read reports the competing link, like the server.
   */
  function renderLinkConflictFixture(options: {
    linked: boolean;
    failure: ConnectError;
  }) {
    const mock = createMockTransport();
    let linked = options.linked;
    const writes: SetOwnSandLinkRequest[] = [];
    const readLink = rs.fn(() =>
      linked
        ? {
            link: {
              organizationId: MOCK_IDS.acme,
              ownsandLinkId: MOCK_IDS.ownsandAcmeLink,
              ownsandOrganizationId: MOCK_IDS.ownsandAcme,
              state: OwnSandLinkState.ACTIVE,
              credentialSet: true,
              createTime: { seconds: 1_700_000_000n, nanos: 0 },
            },
          }
        : {},
    );
    const linkTransport = createRouterTransport((router) => {
      router.service(OwnSandLinkService, {
        getOwnSandLink: readLink,
        setOwnSandLink(request) {
          writes.push(request);
          linked = true;
          throw options.failure;
        },
      });
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.parent === OwnSandLinkService
            ? linkTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    return { writes, readLink };
  }

  test("explains that a removal in progress blocks a key replacement", async () => {
    const { writes, readLink } = renderLinkConflictFixture({
      linked: true,
      failure: new ConnectError(
        "the OwnSand link is being removed",
        Code.FailedPrecondition,
        undefined,
        [{ desc: OwnSandLinkRemovalInProgressSchema, value: {} }],
      ),
    });
    const { dialog, input, submit } = await openReplacement("osk_removing");
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain(
      "SandRun is removing the OwnSand link",
    );
    expect(notice.textContent).not.toContain("start again");
    expect(writes).toMatchObject([
      {
        ownsandApiKey: "osk_removing",
        expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
        createOnly: false,
      },
    ]);
    expect(input.value).toBe("");
    expect(input.disabled).toBe(true);
    expect(submit.disabled).toBe(true);
    await waitFor(() =>
      expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit),
    );
    // A later refresh of the same link keeps the removal explanation.
    expect(within(dialog).getByRole("alert").textContent).toContain(
      "SandRun is removing",
    );
  });

  test("keeps the changed-link guidance for a replacement conflict without the removal detail", async () => {
    const { writes, readLink } = renderLinkConflictFixture({
      linked: true,
      failure: new ConnectError(
        "the OwnSand link changed; refresh and try again",
        Code.FailedPrecondition,
      ),
    });
    const { dialog, input, submit } = await openReplacement("osk_changed");
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain("Close this dialog and start again");
    expect(notice.textContent).not.toContain("removing");
    expect(writes).toHaveLength(1);
    expect(input.value).toBe("");
    expect(input.disabled).toBe(true);
    expect(submit.disabled).toBe(true);
    await waitFor(() =>
      expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit),
    );
  });

  test("a first link request is create-only and reports a competing link without replacing it", async () => {
    const { writes, readLink } = renderLinkConflictFixture({
      linked: false,
      failure: new ConnectError(
        "the organization already has an OwnSand link; replace its key instead",
        Code.FailedPrecondition,
        undefined,
        [{ desc: OwnSandLinkAlreadyExistsSchema, value: {} }],
      ),
    });
    await click(await screen.findByRole("button", { name: "Link OwnSand" }));
    const dialog = await screen.findByRole("dialog", { name: "Link OwnSand" });
    await type(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
      MOCK_IDS.ownsandAcme,
    );
    const key =
      within(dialog).getByLabelText<HTMLInputElement>("OwnSand API key");
    await type(key, "osk_first_link");
    const submit = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Link",
    });
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain("already has an OwnSand link");
    expect(notice.textContent).toContain("Replace API key");
    expect(writes).toHaveLength(1);
    expect(writes[0]).toMatchObject({
      ownsandApiKey: "osk_first_link",
      createOnly: true,
    });
    expect(writes[0].expectedOwnsandLinkId).toBeUndefined();
    expect(key.value).toBe("");
    expect(key.disabled).toBe(true);
    expect(submit.disabled).toBe(true);
    await waitFor(() =>
      expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit),
    );
    // The refresh shows the competing link, which the admin can replace.
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      await screen.findByRole("button", { name: "Replace API key" }),
    ).toBeTruthy();
  });

  test("a first link request keeps its form for a failed precondition without the existing-link detail", async () => {
    const { writes } = renderLinkConflictFixture({
      linked: false,
      failure: new ConnectError("Link failed", Code.FailedPrecondition),
    });
    await click(await screen.findByRole("button", { name: "Link OwnSand" }));
    const dialog = await screen.findByRole("dialog", { name: "Link OwnSand" });
    await type(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
      MOCK_IDS.ownsandAcme,
    );
    await type(within(dialog).getByLabelText("OwnSand API key"), "osk_other");
    await click(within(dialog).getByRole("button", { name: "Link" }));

    expect(await within(dialog).findByText("Link failed")).toBeTruthy();
    expect(writes).toHaveLength(1);
    expect(
      within(dialog).getByRole<HTMLButtonElement>("button", { name: "Link" })
        .disabled,
    ).toBe(false);
  });

  test("never keeps the OwnSand API key in the mutation cache", async () => {
    const mock = createMockTransport();
    const rejected = "osk_synthetic_rejected_value";
    const retried = "osk_synthetic_retried_value";
    const accepted = "osk_synthetic_accepted_value";
    const received: string[] = [];
    const linkTransport = createRouterTransport((router) => {
      router.service(OwnSandLinkService, {
        getOwnSandLink: () => ({
          link: {
            organizationId: MOCK_IDS.acme,
            ownsandLinkId: MOCK_IDS.ownsandAcmeLink,
            ownsandOrganizationId: MOCK_IDS.ownsandAcme,
            state: OwnSandLinkState.ACTIVE,
            credentialSet: true,
            createTime: { seconds: 1_700_000_000n, nanos: 0 },
          },
        }),
        setOwnSandLink(request) {
          received.push(request.ownsandApiKey);
          if (request.ownsandApiKey === rejected) {
            throw new ConnectError("Key rejected", Code.PermissionDenied);
          }
          return {};
        },
      });
    });
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.parent === OwnSandLinkService
            ? linkTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    // A mutation keeps its variables after it settles, so serialize every
    // cached mutation and look for the synthetic values.
    const expectKeysAbsent = () => {
      const cached = JSON.stringify(
        queryClient
          .getMutationCache()
          .getAll()
          .map(({ options, state }) => ({
            key: options.mutationKey,
            variables: state.variables,
            context: state.context,
            data: state.data,
            error: state.error?.message,
          })),
        (_, value: unknown) =>
          typeof value === "bigint" ? value.toString() : value,
      );
      for (const key of [rejected, retried, accepted]) {
        expect(cached).not.toContain(key);
      }
    };

    const first = await openReplacement(rejected);
    await click(first.submit);
    // The rejection is shown and the dialog stays open for a retry.
    expect(await within(first.dialog).findByRole("alert")).toBeTruthy();
    expect(received).toEqual([rejected]);
    expect(first.input.value).toBe("");
    expectKeysAbsent();

    await type(first.input, retried);
    await click(first.submit);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(received).toEqual([rejected, retried]);
    expectKeysAbsent();

    const second = await openReplacement(accepted);
    await click(second.submit);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(received).toEqual([rejected, retried, accepted]);
    expectKeysAbsent();
  });

  test("removing the link needs a confirmation", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`);
    await click(await screen.findByRole("button", { name: "Remove link" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("deletes every runner");
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: "Remove link" })).toBeTruthy();
  });

  test.each([
    ["removed", undefined, 0],
    ["changed", MOCK_IDS.ownsandNorthwind, 0],
    ["recreated", MOCK_IDS.ownsandAcme, 1],
  ] as const)(
    "clears a removal confirmation when the link is %s",
    async (_, next, creationNanos) => {
      const { removals, refresh } = renderLinkFixture();
      await click(await screen.findByRole("button", { name: "Remove link" }));
      await screen.findByRole("alertdialog");

      await refresh(next, creationNanos);
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(removals).toHaveLength(0);

      await refresh(MOCK_IDS.ownsandAcme);
      const remove = await screen.findByRole("button", { name: "Remove link" });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(removals).toHaveLength(0);
      await click(remove);
      const fresh = await screen.findByRole("alertdialog");
      await click(within(fresh).getByRole("button", { name: "Remove link" }));
      expect(removals).toMatchObject([
        {
          organizationId: MOCK_IDS.acme,
          expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
        },
      ]);
    },
  );

  test("removes the OwnSand link once after an unchanged refresh", async () => {
    const { removals, refresh } = renderLinkFixture();
    await click(await screen.findByRole("button", { name: "Remove link" }));

    await refresh(MOCK_IDS.ownsandAcme);

    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Remove link" }));
    expect(await screen.findByText("OwnSand is not linked")).toBeTruthy();
    expect(removals).toMatchObject([
      {
        organizationId: MOCK_IDS.acme,
        expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
  });
});
