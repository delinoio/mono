// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";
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
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  GitHubInstallOrganizationMismatchSchema,
  GitHubService,
  type ListGitHubInstallationsResponse,
  type UnlinkGitHubInstallationRequest,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  ListOrganizationsResponseSchema,
  type Organization,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { toast } from "delino-ui/toast";
import {
  integrationOpenings,
  integrationPermissionFixture,
} from "../e2e/integration-permission-fixture.ts";
import { invalidateServices, MAX_PAGE_SIZE, PAGE_SIZE } from "./api.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { organizationPages } from "./mock/organization-pages.ts";
import { externalNavigation } from "./navigation.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
  settle,
  click,
  holdDialogExit,
  waitForDialogExit,
  UNMOUNTED_ON_DISMISSAL,
  type,
  refetch,
  gatedTransport,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("integrations", () => {
  test.each(["success", "rejected"] as const)(
    "scopes work cache resets after GitHub unlink (%s)",
    async (result) => {
      const mock = createMockTransport();
      const { transport, calls } = gatedTransport(
        GitHubService.method.unlinkGitHubInstallation.name,
        mock,
      );
      const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport,
        staleTime: Infinity,
      });
      function prime(
        schema: DescMethodUnary,
        organizationId: string,
        includeEnded: boolean,
        scopedTransport = transport,
      ) {
        const queryKey = createConnectQueryKey({
          schema,
          input: { organizationId, includeEnded, pageSize: PAGE_SIZE },
          pageParamKey: "pageToken",
          transport: scopedTransport,
          cardinality: "infinite",
        });
        const cachedPages = {
          pages: [create(schema.output), create(schema.output)],
          pageParams: ["", "next"],
        };
        queryClient.setQueryData(queryKey, cachedPages);
        return { queryKey, cachedPages };
      }

      const requests = WorkService.method.listRequests;
      const runners = WorkService.method.listRunners;
      const affected = [requests, runners].flatMap((method) => [
        prime(method, MOCK_IDS.acme, false),
        prime(method, MOCK_IDS.acme, true),
      ]);
      const unaffected = [
        prime(requests, MOCK_IDS.northwind, false),
        prime(runners, MOCK_IDS.northwind, true),
        prime(requests, MOCK_IDS.acme, true, mock),
        prime(runners, MOCK_IDS.acme, false, mock),
        prime(DevSessionService.method.listDevSessions, MOCK_IDS.acme, true),
      ];
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(within(installation).getByRole("button", { name: "Unlink" }));
      const dialog = await screen.findByRole("alertdialog", {
        name: "Unlink acme-robotics?",
      });
      const submit = within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Unlink",
      });
      await click(submit);
      expect(calls).toHaveLength(1);
      for (const { queryKey, cachedPages } of affected) {
        expect(queryClient.getQueryData(queryKey)).toBe(cachedPages);
      }

      if (result === "rejected") {
        await act(() =>
          calls[0].settle(
            new ConnectError("Unlink rejected", Code.FailedPrecondition),
          ),
        );
        expect(await within(dialog).findByText("Unlink rejected")).toBeTruthy();
        expect(submit.disabled).toBe(false);
        expect(installation.isConnected).toBe(true);
      } else {
        await act(() => calls[0].settle());
        await waitFor(() => expect(installation.isConnected).toBe(false));
      }

      for (const { queryKey, cachedPages } of affected) {
        expect(queryClient.getQueryData(queryKey)).toBe(
          result === "success" ? undefined : cachedPages,
        );
      }
      for (const { queryKey, cachedPages } of unaffected) {
        expect(queryClient.getQueryData(queryKey)).toBe(cachedPages);
      }
    },
  );

  test("keeps a reopened unlink confirmation disabled while the request is pending", async () => {
    const mock = createMockTransport();
    const { transport, calls } = gatedTransport(
      GitHubService.method.unlinkGitHubInstallation.name,
      mock,
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
    const installation = (
      await screen.findByText("acme-robotics · Active")
    ).closest("li")!;
    const openUnlink = () =>
      click(within(installation).getByRole("button", { name: "Unlink" }));
    await openUnlink();
    const dialog = await screen.findByRole("alertdialog", {
      name: "Unlink acme-robotics?",
    });
    await click(within(dialog).getByRole("button", { name: "Unlink" }));
    expect(calls).toHaveLength(1);

    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await openUnlink();
    const reopened = await screen.findByRole("alertdialog", {
      name: "Unlink acme-robotics?",
    });
    const confirm = within(reopened).getByRole<HTMLButtonElement>("button", {
      name: "Unlink",
    });
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    expect(calls).toHaveLength(1);

    await act(async () => calls[0].settle());
    await waitFor(() => expect(installation.isConnected).toBe(false));
    expect(calls).toHaveLength(1);
  });

  test("keeps the unlink confirmation disabled after Audit and Back while the request is pending", async () => {
    const { transport, calls } = gatedTransport(
      GitHubService.method.unlinkGitHubInstallation.name,
      createMockTransport(),
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
    const open = async () => {
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(within(installation).getByRole("button", { name: "Unlink" }));
      return screen.findByRole("alertdialog", {
        name: "Unlink acme-robotics?",
      });
    };
    const dialog = await open();
    await click(within(dialog).getByRole("button", { name: "Unlink" }));
    expect(calls).toHaveLength(1);

    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await click(screen.getByRole("link", { name: /Audit/ }));
    await screen.findByRole("table", { name: "Audit events" });
    await act(async () => window.history.back());

    const reopened = await open();
    const confirm = within(reopened).getByRole<HTMLButtonElement>("button", {
      name: "Unlink",
    });
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    expect(calls).toHaveLength(1);

    await act(async () =>
      calls[0].settle(new ConnectError("Unavailable", Code.Unavailable)),
    );
    await waitFor(() => expect(confirm.disabled).toBe(false));
    await click(confirm);
    expect(calls).toHaveLength(2);
    await act(async () => calls[1].settle());
  });

  test("keeps a confirmed GitHub unlink when the list refresh fails", async () => {
    const mock = createMockTransport();
    const unlinks: UnlinkGitHubInstallationRequest[] = [];
    let failRefresh = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === GitHubService.method.unlinkGitHubInstallation.name
        ) {
          unlinks.push(args[3] as UnlinkGitHubInstallationRequest);
        }
        if (method.name !== GitHubService.method.listGitHubInstallations.name) {
          return mock.unary(method, ...args);
        }
        if (failRefresh)
          throw new ConnectError("Refresh failed", Code.Internal);
        const response = await mock.unary(method, ...args);
        const page = response.message as ListGitHubInstallationsResponse;
        page.installations = page.installations.filter(
          (item) =>
            item.githubAccountLogin === "acme-robotics" ||
            item.githubAccountLogin === "acme-robotics-2",
        );
        page.nextPageToken = "";
        return response;
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
    const first = (await screen.findByText("acme-robotics · Active")).closest(
      "li",
    )!;
    expect(screen.getByText("2 installations")).toBeTruthy();
    await click(within(first).getByRole("button", { name: "Unlink" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Unlink acme-robotics?",
    });
    failRefresh = true;
    await click(within(dialog).getByRole("button", { name: "Unlink" }));
    const retry = await screen.findByRole("button", { name: "Try again" });
    await waitFor(() => expect(dialog.isConnected).toBe(false));

    function expectRemainingInstallation() {
      expect(screen.queryByText("acme-robotics · Active")).toBeNull();
      expect(screen.getByText("1 installation")).toBeTruthy();
      const row = screen.getByText("acme-robotics-2 · Active").closest("li")!;
      expect(screen.getByRole("button", { name: "Unlink" })).toBe(
        within(row).getByRole("button", { name: "Unlink" }),
      );
      expect(
        within(row).getByRole("button", {
          name: "Change runner group for acme-robotics-2",
        }),
      ).toBeTruthy();
    }
    expectRemainingInstallation();
    failRefresh = false;
    await click(retry);
    await waitFor(() => expect(retry.isConnected).toBe(false));
    expectRemainingInstallation();
    expect(unlinks.map((request) => request.installationId)).toEqual([
      MOCK_IDS.installation,
    ]);
  });

  test("names the current GitHub login in the unlink confirmation after a rename", async () => {
    const mock = createMockTransport();
    let login = "acme-robotics";
    const unlinks: UnlinkGitHubInstallationRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name === GitHubService.method.listGitHubInstallations.name) {
          for (const installation of (
            response.message as ListGitHubInstallationsResponse
          ).installations) {
            if (installation.installationId === MOCK_IDS.installation) {
              installation.githubAccountLogin = login;
            }
          }
        }
        if (
          method.name === GitHubService.method.unlinkGitHubInstallation.name
        ) {
          unlinks.push(args[3] as UnlinkGitHubInstallationRequest);
        }
        return response;
      },
    };
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport,
    });
    const installation = (
      await screen.findByText("acme-robotics · Active")
    ).closest("li")!;
    await click(within(installation).getByRole("button", { name: "Unlink" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Unlink acme-robotics?",
    });

    login = "acme-renamed";
    await refetch(queryClient);

    const renamed = await screen.findByRole("alertdialog", {
      name: "Unlink acme-renamed?",
    });
    expect(screen.queryByText("Unlink acme-robotics?")).toBeNull();
    await click(
      within(renamed).getByRole("button", {
        name: "Unlink",
      }),
    );
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(unlinks).toEqual([
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        installationId: MOCK_IDS.installation,
      }),
    ]);
  });

  function renderIntegrationPermissionFixture(unlinked = false) {
    const fixture = integrationPermissionFixture(
      createMockTransport(),
      unlinked,
    );
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: fixture.transport,
    });
    return {
      ...fixture,
      async refreshRole(role: Role) {
        const readCount = fixture.organizationReads.length;
        fixture.setRole(role);
        await act(() => invalidateServices(queryClient, OrganizationService));
        expect(fixture.organizationReads.slice(readCount)).toEqual([role]);
      },
    };
  }

  async function openIntegrationDialog(
    opening: (typeof integrationOpenings)[number],
  ) {
    const scope = opening.row
      ? within((await screen.findByText(opening.row)).closest("li")!)
      : screen;
    await click(await scope.findByRole("button", { name: opening.opener }));
    return screen.findByRole(opening.role, { name: opening.title });
  }

  test.each(integrationOpenings)(
    "closes $title on loss of integration management access",
    async (opening) => {
      const { mutations, refreshRole } = renderIntegrationPermissionFixture(
        opening.opener === "Link OwnSand",
      );
      const dialog = await openIntegrationDialog(opening);
      const form = within(dialog);
      if (opening.draftField) {
        await type(form.getByLabelText(opening.draftField), "unsent-draft");
      }
      if (opening.credential) {
        await type(
          form.getByLabelText(opening.credential),
          "synthetic-unsent-key",
        );
      }
      const submit = form.getByRole("button", { name: opening.action });
      if (opening.opener === "Change runner group for acme-robotics") {
        await form.findByRole("combobox", { name: "Runner group" });
      }
      const endExit = holdDialogExit(dialog);

      await refreshRole(Role.MEMBER);
      if (UNMOUNTED_ON_DISMISSAL.has(opening.title)) {
        await waitFor(() => expect(submit.isConnected).toBe(false));
      } else {
        await waitForDialogExit(dialog);
        await click(submit);
        expect(mutations).toEqual([]);
        await endExit();
      }
      expect(screen.queryByRole(opening.role)).toBeNull();
      expect(
        screen.getByRole("heading", { name: "Integrations" }),
      ).toBeTruthy();
      expect(
        screen.queryByRole("button", { name: "Connect GitHub" }),
      ).toBeNull();
      expect(
        screen.getByText(
          opening.opener === "Link OwnSand"
            ? "OwnSand is not linked"
            : MOCK_IDS.ownsandAcme,
        ),
      ).toBeTruthy();
      expect(screen.getByText("acme-robotics · Active")).toBeTruthy();
      expect(mutations).toEqual([]);

      await refreshRole(Role.ADMIN);
      await screen.findByRole("button", { name: "Connect GitHub" });
      expect(screen.queryByRole(opening.role)).toBeNull();
      const reopened = within(await openIntegrationDialog(opening));
      if (opening.credential) {
        expect(
          reopened.getByLabelText<HTMLInputElement>(opening.credential).value,
        ).toBe("");
      }
      if (opening.draftField) {
        expect(
          reopened.getByLabelText<HTMLInputElement>(opening.draftField).value,
        ).toBe("");
      }
      expect(mutations).toEqual([]);
    },
  );

  test("keeps a valid credential draft across an admin refresh and submits it once", async () => {
    const { mutations, refreshRole } = renderIntegrationPermissionFixture();
    const opening = integrationOpenings.find(
      ({ opener }) => opener === "Replace API key",
    )!;
    const dialog = await openIntegrationDialog(opening);
    const form = within(dialog);
    const key = form.getByLabelText<HTMLInputElement>("OwnSand API key");
    await type(key, "osk_synthetic_replacement");

    await refreshRole(Role.ADMIN);

    expect(screen.getByRole("dialog", { name: opening.title })).toBe(dialog);
    expect(key.value).toBe("osk_synthetic_replacement");
    expect(mutations).toEqual([]);
    await click(form.getByRole("button", { name: opening.action }));
    expect(mutations).toEqual(["SetOwnSandLink"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  test("Connect GitHub opens the installation URL from the control plane", async () => {
    const assigned: string[] = [];
    const original = externalNavigation.assign;
    externalNavigation.assign = (url) => assigned.push(url);
    try {
      const { transport, calls } = gatedTransport("CreateGitHubInstallUrl");
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
      await click(
        await screen.findByRole("button", { name: "Connect GitHub" }),
      );
      expect(calls).toHaveLength(1);
      expect(assigned).toHaveLength(0);
      await act(async () => calls[0].settle());
      expect(assigned.length).toBe(1);
      expect(assigned[0]).toMatch(
        /^https:\/\/github\.com\/apps\/sandrun\/installations\/new\?state=/,
      );
    } finally {
      externalNavigation.assign = original;
    }
  });

  test.each(
    [
      ["leaving Integrations", `/orgs/${MOCK_IDS.acme}/members`],
      ["switching organizations", `/orgs/${MOCK_IDS.globex}/integrations`],
      ["leaving and returning", `/orgs/${MOCK_IDS.acme}/integrations`],
      [
        "leaving and returning in one render",
        `/orgs/${MOCK_IDS.acme}/integrations`,
      ],
      ["a location change before popstate", `/orgs/${MOCK_IDS.acme}/members`],
    ].flatMap(([scenario, path]) =>
      (["success", "error"] as const).map((status) => ({
        scenario,
        path,
        status,
      })),
    ),
  )(
    "Connect GitHub discards a $status response after $scenario",
    async ({ scenario, path, status }) => {
      const assigned: string[] = [];
      const original = externalNavigation.assign;
      const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
      externalNavigation.assign = (url) => assigned.push(url);
      try {
        const { transport, calls } = gatedTransport("CreateGitHubInstallUrl");
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/integrations`,
          {
            transport,
          },
        );
        await click(
          await screen.findByRole("button", { name: "Connect GitHub" }),
        );
        expect(calls).toHaveLength(1);
        expect(calls[0].input).toMatchObject({ organizationId: MOCK_IDS.acme });
        const members = screen.getByRole("link", { name: "Members" });
        const integrations = screen.getByRole("link", { name: "Integrations" });
        switch (scenario) {
          case "leaving Integrations":
            await click(members);
            break;
          case "switching organizations":
            await click(
              await screen.findByRole("combobox", { name: "Organization" }),
            );
            await click(await screen.findByRole("option", { name: "Globex" }));
            break;
          case "leaving and returning":
            await click(members);
            await click(screen.getByRole("link", { name: "Integrations" }));
            break;
          case "leaving and returning in one render":
            act(() => {
              fireEvent.click(members);
              fireEvent.click(integrations);
            });
            break;
          case "a location change before popstate":
            window.history.pushState(null, "", path);
            break;
        }
        expect(window.location.pathname).toBe(path);

        const error =
          status === "error"
            ? new ConnectError("Request failed", Code.PermissionDenied)
            : undefined;
        await act(async () => calls[0].settle(error));

        expect(queryClient.getMutationCache().getAll()[0]?.state.status).toBe(
          status,
        );
        expect(notify).not.toHaveBeenCalled();
        expect(assigned).toHaveLength(0);
        expect(window.location.pathname).toBe(path);
      } finally {
        externalNavigation.assign = original;
        notify.mockRestore();
      }
    },
  );

  describe.each([
    { mode: "manual", mount: undefined, deviceTab: "OwnSand" },
    {
      mode: "embedded",
      mount: {
        organizationPath: "/orgs/studio",
        organizationId: MOCK_IDS.acme,
      },
      deviceTab: "Device pool",
    },
  ])(
    "Connect GitHub across tab changes in $mode Integrations",
    ({ mount, deviceTab }) => {
      const integrationsPath = mount
        ? `${mount.organizationPath}/sandrun/integrations`
        : `/orgs/${MOCK_IDS.acme}/integrations`;
      const selectTab = (name: string) =>
        click(
          within(
            screen.getByRole("radiogroup", { name: "Integration category" }),
          ).getByRole("radio", { name }),
        );

      async function startConnect() {
        const assigned: string[] = [];
        const original = externalNavigation.assign;
        externalNavigation.assign = (url) => assigned.push(url);
        const { transport, calls } = gatedTransport("CreateGitHubInstallUrl");
        renderConsole(integrationsPath, { transport, mount });
        await click(
          await screen.findByRole("button", { name: "Connect GitHub" }),
        );
        expect(calls).toHaveLength(1);
        return {
          assigned,
          calls,
          restore: () => {
            externalNavigation.assign = original;
          },
        };
      }

      test("opens the installation URL once after the tab changes", async () => {
        const { assigned, calls, restore } = await startConnect();
        try {
          await selectTab(deviceTab);
          expect(screen.queryByRole("button", { name: "Connect GitHub" })).toBe(
            null,
          );
          expect(window.location.pathname).toBe(integrationsPath);
          await act(async () => calls[0].settle());

          expect(assigned).toHaveLength(1);
          expect(assigned[0]).toMatch(
            /^https:\/\/github\.com\/apps\/sandrun\/installations\/new\?state=/,
          );
          expect(calls).toHaveLength(1);
          expect(window.location.pathname).toBe(integrationsPath);
        } finally {
          restore();
        }
      });

      test("opens the installation URL once after the tab changes and returns", async () => {
        const { assigned, calls, restore } = await startConnect();
        try {
          await selectTab(deviceTab);
          await selectTab("GitHub");
          await act(async () => calls[0].settle());

          expect(assigned).toHaveLength(1);
          expect(calls).toHaveLength(1);
        } finally {
          restore();
        }
      });

      test("keeps the connection pending across a tab change and opens one destination", async () => {
        const destinations = ["#fixture-1", "#fixture-2"];
        const assigned: string[] = [];
        const original = externalNavigation.assign;
        externalNavigation.assign = (url) => assigned.push(url);
        const mock = createMockTransport();
        const calls: { settle(destination: string): void }[] = [];
        const transport: Transport = {
          ...mock,
          async unary(method, ...args) {
            if (
              method.name === GitHubService.method.createGitHubInstallUrl.name
            ) {
              const response = await mock.unary(method, ...args);
              const destination = await new Promise<string>((settle) => {
                calls.push({ settle });
              });
              Object.assign(response.message, { url: destination });
              return response;
            }
            return mock.unary(method, ...args);
          },
        };
        try {
          renderConsole(integrationsPath, { transport, mount });
          await click(
            await screen.findByRole("button", { name: "Connect GitHub" }),
          );
          expect(calls).toHaveLength(1);

          await selectTab(deviceTab);
          await selectTab("GitHub");
          const again = await screen.findByRole("button", {
            name: "Connect GitHub",
          });
          expect(again.hasAttribute("disabled")).toBe(true);
          await click(again);
          expect(calls).toHaveLength(1);

          await act(async () => calls[0].settle(destinations[0]!));
          expect(assigned).toEqual([destinations[0]]);
          expect(window.location.pathname).toBe(integrationsPath);
          expect(calls).toHaveLength(1);
        } finally {
          externalNavigation.assign = original;
        }
      });

      test("shows the action toast for a failure after the tab changes", async () => {
        const notify = rs
          .spyOn(toast, "error")
          .mockReturnValue("fixture-toast");
        const { assigned, calls, restore } = await startConnect();
        try {
          await selectTab(deviceTab);
          await act(async () =>
            calls[0].settle(new ConnectError("Denied", Code.PermissionDenied)),
          );

          expect(notify).toHaveBeenCalledTimes(1);
          expect(assigned).toHaveLength(0);
          await selectTab("GitHub");
          expect(
            screen
              .getByRole("button", { name: "Connect GitHub" })
              .hasAttribute("disabled"),
          ).toBe(false);
        } finally {
          restore();
          notify.mockRestore();
        }
      });

      test("keeps the session-ended notice for a failure after the tab changes", async () => {
        const { assigned, calls, restore } = await startConnect();
        try {
          await selectTab(deviceTab);
          await act(async () =>
            calls[0].settle(
              new ConnectError("Request failed", Code.Unauthenticated),
            ),
          );
          await selectTab("GitHub");

          expect(
            await screen.findByText("Your session ended. Sign in again.", {
              selector: '[role="alert"]',
            }),
          ).toBeTruthy();
          expect(assigned).toHaveLength(0);
        } finally {
          restore();
        }
      });
    },
  );

  for (const empty of [false, true]) {
    test(`retries a failed GitHub continuation with ${empty ? "an empty" : "an overlapping"} final page`, async () => {
      const mock = createMockTransport();
      const gitHub = createClient(GitHubService, mock);
      const input = {
        organizationId: MOCK_IDS.acme,
        pageSize: MAX_PAGE_SIZE,
      };
      const first = await gitHub.listGitHubInstallations(input);
      const last = await gitHub.listGitHubInstallations({
        ...input,
        pageToken: first.nextPageToken,
      });
      const requests: { organizationId: string; pageToken: string }[] = [];
      const nextPageToken = "github-installations-cursor";
      const pages = createRouterTransport((router) => {
        router.service(GitHubService, {
          listGitHubInstallations(req) {
            requests.push(req);
            if (req.pageToken === "") return { ...first, nextPageToken };
            if (requests.length === 2) {
              throw new ConnectError(
                "Cannot load installations",
                Code.Internal,
              );
            }
            return {
              installations: empty
                ? []
                : [...first.installations.slice(-1), ...last.installations],
            };
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary: (method, ...rest) =>
          (method.name === "ListGitHubInstallations" ? pages : mock).unary(
            method,
            ...rest,
          ),
      };
      renderConsole(`/orgs/${MOCK_IDS.globex}/integrations`, { transport });

      const rows = () =>
        within(
          screen.getByRole("list", { name: "GitHub installations" }),
        ).getAllByRole("listitem");
      await click(await screen.findByRole("button", { name: "Show more" }));
      expect(
        await screen.findByText("Something went wrong. Try again."),
      ).toBeTruthy();
      expect(rows()).toHaveLength(200);

      await click(screen.getByRole("button", { name: "Try again" }));
      expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      const loaded = rows();
      expect(loaded).toHaveLength(empty ? 200 : 201);
      expect(loaded[0]?.textContent).toContain("acme-robotics · Active");
      expect(loaded[199]?.textContent).toContain("acme-robotics-200 · Active");
      if (!empty) {
        const later = within(loaded[200]!);
        expect(later.getByText("acme-robotics-201 · Active")).toBeTruthy();
        expect(later.getByRole("button", { name: "Unlink" })).toBeTruthy();
        expect(
          later.getByRole("button", {
            name: "Change runner group for acme-robotics-201",
          }),
        ).toBeTruthy();
      }
      expect(
        requests.map(({ organizationId, pageToken }) => [
          organizationId,
          pageToken,
        ]),
      ).toEqual([
        [MOCK_IDS.globex, ""],
        [MOCK_IDS.globex, nextPageToken],
        [MOCK_IDS.globex, nextPageToken],
      ]);
    });
  }
});

describe("GitHub setup callback", () => {
  const callbackPath =
    "/github/setup?installation_id=51000001&code=gh_code&state=mock-state&setup_action=install";
  const integrationsPath = `/orgs/${MOCK_IDS.globex}/integrations`;
  const installationName = /github-org-51000001/;

  /** The supported rejection of a callback for another organization. */
  function mismatchError() {
    return new ConnectError(
      "The installation state was issued for another organization",
      Code.InvalidArgument,
      undefined,
      [{ desc: GitHubInstallOrganizationMismatchSchema, value: {} }],
    );
  }

  function holdLinkRequest() {
    const mock = createMockTransport();
    let completeLink!: (error?: ConnectError) => void;
    const response = new Promise<ConnectError | undefined>((resolve) => {
      completeLink = resolve;
    });
    const linkRequest = rs.fn();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === GitHubService.method.linkGitHubInstallation.name) {
          linkRequest(args[3]);
          const error = await response;
          if (error !== undefined) throw error;
        }
        return mock.unary(method, ...args);
      },
    };
    return { transport, completeLink, linkRequest };
  }

  const picker = () =>
    screen.getByRole("combobox", { name: "SandRun organization" });
  const submitButton = () =>
    screen.getByRole<HTMLButtonElement>("button", {
      name: "Link installation",
    });
  const refreshNotice = /The last refresh failed/;
  const eligibilityNotice = /Only an owner or admin/;
  const restartNotice = /The installation link works only once/;

  async function chooseOrganization(name: string) {
    await screen.findByRole("combobox", { name: "SandRun organization" });
    await click(picker());
    await click(await screen.findByRole("option", { name }));
  }

  async function submitToGlobex() {
    await chooseOrganization("Globex (admin)");
    await click(submitButton());
  }

  async function setupRefreshFixture() {
    const heldLink = holdLinkRequest();
    const client = createClient(OrganizationService, heldLink.transport);
    const { organizations } = await client.listOrganizations({});
    const eligible = organizations.map((org) =>
      org.organizationId === MOCK_IDS.northwind
        ? { ...org, callerRole: Role.ADMIN }
        : org,
    );
    let list = async () => eligible;
    const listRequest = rs.fn();
    const transport: Transport = {
      ...heldLink.transport,
      async unary(method, ...args) {
        if (method.name !== "ListOrganizations") {
          return heldLink.transport.unary(method, ...args);
        }
        listRequest();
        const organizations = await list();
        const response = await heldLink.transport.unary(method, ...args);
        Object.assign(response.message, { organizations });
        return response;
      },
    };
    return {
      ...heldLink,
      transport,
      eligible,
      listRequest,
      setList(read: () => Promise<Organization[]>) {
        list = read;
      },
      holdList() {
        let resolve!: (value: Organization[]) => void;
        let reject!: (error: Error) => void;
        const response = new Promise<Organization[]>((accept, fail) => {
          resolve = accept;
          reject = fail;
        });
        list = () => response;
        return { resolve, reject };
      },
    };
  }

  // The top bar also has an organization combobox.
  const setupMain = () => within(screen.getByRole("main"));

  /**
   * Loads the organization list on the home page, so that the shared cache
   * holds `cached`, then opens the callback while the visit's own list request
   * waits on the returned controls.
   */
  async function openCallbackWithCachedList(
    cached: (typeof MOCK_IDS)[keyof typeof MOCK_IDS][],
  ) {
    const fixture = await setupRefreshFixture();
    const only = (ids: string[]) =>
      fixture.eligible.filter((org) => ids.includes(org.organizationId));
    fixture.setList(async () => only(cached));
    renderConsole("/", { transport: fixture.transport, staleTime: 10_000 });
    await screen.findByRole("heading", { name: "Organizations" });
    expect(fixture.listRequest).toHaveBeenCalledTimes(1);
    const visitList = fixture.holdList();
    await act(async () => {
      window.history.pushState(null, "", callbackPath);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    // The cached list is still fresh for the shared client, so only the
    // visit's own request can produce the second list call.
    await waitFor(() => expect(fixture.listRequest).toHaveBeenCalledTimes(2));
    return { fixture, visitList, only };
  }

  test("links only after the visit's own list refresh shows a sole eligible organization", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
    ]);
    await settle();
    expect(fixture.linkRequest).not.toHaveBeenCalled();
    expect(setupMain().queryByRole("combobox")).toBeNull();
    expect(screen.queryByText(eligibilityNotice)).toBeNull();
    expect(
      screen.getByRole("status", { name: "Loading your organizations" }),
    ).toBeTruthy();

    await act(async () => visitList.resolve(only([MOCK_IDS.acme])));
    await waitFor(() => expect(fixture.linkRequest).toHaveBeenCalledTimes(1));
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId: MOCK_IDS.acme }),
    );
    await settle();
    expect(fixture.linkRequest).toHaveBeenCalledTimes(1);
  });

  test("keeps the callback with a retry notice when the visit's list refresh fails", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
    ]);
    await act(async () =>
      visitList.reject(new ConnectError("internal", Code.Internal)),
    );
    expect(await screen.findByText(refreshNotice)).toBeTruthy();
    await settle();
    expect(fixture.linkRequest).not.toHaveBeenCalled();
    expect(setupMain().queryByRole("combobox")).toBeNull();
    expect(screen.queryByText(eligibilityNotice)).toBeNull();
    expect(window.location.pathname).toBe("/github/setup");

    fixture.setList(async () => only([MOCK_IDS.acme]));
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(fixture.linkRequest).toHaveBeenCalledTimes(1));
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      }),
    );
  });

  test("shows the picker only for the visit's own list and does not latch it from a cached list", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
      MOCK_IDS.acme,
    ]);
    await settle();
    expect(setupMain().queryByRole("combobox")).toBeNull();
    expect(fixture.linkRequest).not.toHaveBeenCalled();

    // The cached list had two choices, but the visit's list has only one. The
    // cached choices must not have required a confirmation.
    await act(async () => visitList.resolve(only([MOCK_IDS.acme])));
    await waitFor(() => expect(fixture.linkRequest).toHaveBeenCalledTimes(1));
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId: MOCK_IDS.acme }),
    );
  });

  test("shows the picker from the visit's own list when several organizations are eligible", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
    ]);
    await act(async () =>
      visitList.resolve(only([MOCK_IDS.globex, MOCK_IDS.acme])),
    );
    await chooseOrganization("Acme Robotics (owner)");
    expect(fixture.linkRequest).not.toHaveBeenCalled();
    await click(submitButton());
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId: MOCK_IDS.acme }),
    );
  });

  test("a GitHub organization mismatch requires another explicit choice with the same callback", async () => {
    const mock = createMockTransport();
    const github = createClient(GitHubService, mock);
    const { url } = await github.createGitHubInstallUrl({
      organizationId: MOCK_IDS.globex,
    });
    const state = new URL(url).searchParams.get("state");
    if (!state) throw new Error("Expected issued state");
    const linkRequest = rs.fn();
    let onlyIssuer = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === GitHubService.method.linkGitHubInstallation.name) {
          linkRequest(args[3]);
        }
        const response = await mock.unary(method, ...args);
        if (
          onlyIssuer &&
          method.name === OrganizationService.method.listOrganizations.name &&
          isMessage(response.message, ListOrganizationsResponseSchema)
        ) {
          Object.assign(response.message, {
            organizations: response.message.organizations.filter(
              (org) => org.organizationId === MOCK_IDS.globex,
            ),
          });
        }
        return response;
      },
    };

    const queryClient = renderConsole(
      `/github/setup?installation_id=51000001&code=gh_code&state=${encodeURIComponent(state)}`,
      { transport },
    );
    const historyLength = window.history.length;
    await chooseOrganization("Acme Robotics (owner)");
    await click(submitButton());
    expect(
      await screen.findByText(/Choose the SandRun organization/),
    ).toBeTruthy();
    expect(screen.queryByText(restartNotice)).toBeNull();
    expect(picker().textContent?.trim()).toBe("");
    expect(submitButton().disabled).toBe(true);
    expect(window.location.search).toBe("");

    onlyIssuer = true;
    await refetch(queryClient);
    expect(linkRequest).toHaveBeenCalledTimes(1);
    expect(submitButton().disabled).toBe(true);

    await submitToGlobex();
    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(window.history.length).toBe(historyLength);
    expect(linkRequest.mock.calls).toEqual(
      [MOCK_IDS.acme, MOCK_IDS.globex].map((organizationId) => [
        expect.objectContaining({
          organizationId,
          githubInstallationId: 51000001n,
          code: "gh_code",
          state,
        }),
      ]),
    );
    // The mismatch and the retry in the same visit never created a mutation.
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test("clears a choice that loses eligibility and waits for another choice", async () => {
    const fixture = await setupRefreshFixture();
    const queryClient = renderConsole(callbackPath, fixture);
    await chooseOrganization("Acme Robotics (owner)");
    const demoted = fixture.eligible.map((org) =>
      org.organizationId === MOCK_IDS.acme
        ? { ...org, callerRole: Role.MEMBER }
        : org,
    );
    fixture.setList(async () => demoted);
    await refetch(queryClient);

    await waitFor(() => expect(submitButton().disabled).toBe(true));
    expect(picker().textContent?.trim()).toBe("");
    const form = picker().closest("form")!;
    fireEvent.submit(form);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    expect(fixture.linkRequest).not.toHaveBeenCalled();

    await click(picker());
    await screen.findByRole("option", { name: "Globex (admin)" });
    expect(screen.queryByRole("option", { name: /Acme Robotics/ })).toBeNull();
    await act(async () => fireEvent.keyDown(picker(), { key: "Escape" }));
    fixture.setList(async () => fixture.eligible);
    await refetch(queryClient);
    if (picker().getAttribute("aria-expanded") !== "true")
      await click(picker());
    await screen.findByRole("option", { name: "Acme Robotics (owner)" });
    await act(async () => fireEvent.keyDown(picker(), { key: "Escape" }));
    expect(picker().textContent?.trim()).toBe("");
    expect(submitButton().disabled).toBe(true);

    await chooseOrganization("Globex (admin)");
    await click(submitButton());
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        organizationId: MOCK_IDS.globex,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      }),
    );
    fixture.completeLink();
    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
  });

  test.each(["issuer ineligible", "issuer selected", "no selection"] as const)(
    "requires confirmation after eligibility shrinks with %s",
    async (scenario) => {
      const fixture = await setupRefreshFixture();
      const github = createClient(GitHubService, fixture.transport);
      const { url } = await github.createGitHubInstallUrl({
        organizationId: MOCK_IDS.globex,
      });
      const state = new URL(url).searchParams.get("state");
      if (!state) throw new Error("Expected issued state");
      const organizations = fixture.eligible.filter(
        (org) => org.organizationId !== MOCK_IDS.northwind,
      );
      fixture.setList(async () => organizations);

      const query = new URLSearchParams({
        installation_id: "51000001",
        code: "gh_code",
        state,
      });
      const queryClient = renderConsole(`/github/setup?${query}`, fixture);
      const originalPicker = await screen.findByRole("combobox", {
        name: "SandRun organization",
      });
      if (scenario !== "no selection") {
        await chooseOrganization("Globex (admin)");
      }

      const issuerLostEligibility = scenario === "issuer ineligible";
      const ineligibleOrg = issuerLostEligibility
        ? MOCK_IDS.globex
        : MOCK_IDS.acme;
      fixture.setList(async () =>
        organizations.map((org) =>
          org.organizationId === ineligibleOrg
            ? { ...org, callerRole: Role.MEMBER }
            : org,
        ),
      );
      await refetch(queryClient);

      await click(picker());
      const remainingName = issuerLostEligibility
        ? "Acme Robotics (owner)"
        : "Globex (admin)";
      await waitFor(() => {
        expect(
          screen.getAllByRole("option").map((option) => option.textContent),
        ).toEqual([remainingName]);
      });
      await act(async () => fireEvent.keyDown(picker(), { key: "Escape" }));

      expect(fixture.linkRequest).not.toHaveBeenCalled();
      expect(screen.queryByText(restartNotice)).toBeNull();
      expect(picker()).toBe(originalPicker);
      const hasSelection = scenario === "issuer selected";
      expect(picker().textContent?.trim()).toBe(
        hasSelection ? "Globex (admin)" : "",
      );
      expect(submitButton().disabled).toBe(!hasSelection);

      if (issuerLostEligibility) {
        fixture.setList(async () => organizations);
        await refetch(queryClient);
        expect(picker().textContent?.trim()).toBe("");
        expect(submitButton().disabled).toBe(true);
        expect(fixture.linkRequest).not.toHaveBeenCalled();
      }
      if (!hasSelection) await chooseOrganization("Globex (admin)");
      await click(submitButton());
      fixture.completeLink();

      expect(await screen.findByText(installationName)).toBeTruthy();
      expect(window.location.pathname).toBe(integrationsPath);
      expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          organizationId: MOCK_IDS.globex,
          githubInstallationId: 51000001n,
          code: "gh_code",
          state,
        }),
      );
    },
  );

  test.each([
    ["unavailable", new ConnectError("offline", Code.Unavailable)],
    ["internal", new ConnectError("internal", Code.Internal)],
    ["deadline", new ConnectError("deadline", Code.DeadlineExceeded)],
    ["network", new TypeError("Failed to fetch")],
  ] as const)(
    "keeps the chosen organization through a pending refresh and %s failure",
    async (failure, error) => {
      const fixture = await setupRefreshFixture();
      const queryClient = renderConsole(callbackPath, fixture);
      await chooseOrganization("Globex (admin)");
      const originalPicker = picker();
      const originalForm = originalPicker.closest("form");
      const pending = fixture.holdList();
      const refreshing = queryClient.refetchQueries({ type: "active" });
      await waitFor(() => expect(fixture.listRequest).toHaveBeenCalledTimes(2));
      expect(
        screen.queryByRole("status", { name: "Loading your organizations" }),
      ).toBeNull();
      expect(picker()).toBe(originalPicker);
      expect(picker().textContent).toBe("Globex (admin)");
      expect(submitButton().disabled).toBe(false);

      await act(async () => {
        pending.reject(error);
        await refreshing;
      });
      const notice = await screen.findByText(refreshNotice);
      expect(picker()).toBe(originalPicker);
      expect(picker().closest("form")).toBe(originalForm);
      expect(picker().textContent).toBe("Globex (admin)");
      expect(submitButton().disabled).toBe(false);
      expect(notice.compareDocumentPosition(originalForm!)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      );

      // Exercise both recovery paths: retry the list, or submit from the cache.
      if (failure === "internal") {
        fixture.setList(async () => fixture.eligible);
        await click(screen.getByRole("button", { name: "Try again" }));
        expect(screen.queryByText(refreshNotice)).toBeNull();
        expect(picker()).toBe(originalPicker);
        expect(picker().textContent).toBe("Globex (admin)");
      }
      await click(submitButton());
      expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ organizationId: MOCK_IDS.globex }),
      );
      fixture.completeLink();
      expect(await screen.findByText(installationName)).toBeTruthy();
    },
  );

  test("keeps the eligibility notice through a transient failure and retry", async () => {
    const fixture = await setupRefreshFixture();
    fixture.setList(async () => []);
    const queryClient = renderConsole(callbackPath, fixture);
    const notice = await screen.findByText(eligibilityNotice);
    fixture.setList(async () => {
      throw new ConnectError("internal", Code.Internal);
    });
    await refetch(queryClient);
    expect(await screen.findByText(refreshNotice)).toBeTruthy();
    expect(screen.getByText(eligibilityNotice)).toBe(notice);
    expect(fixture.linkRequest).not.toHaveBeenCalled();

    fixture.setList(async () => []);
    await click(screen.getByRole("button", { name: "Try again" }));
    expect(screen.queryByText(refreshNotice)).toBeNull();
    expect(screen.getByText(eligibilityNotice)).toBe(notice);
  });

  test.each([
    ["not found", Code.NotFound],
    ["permission denied", Code.PermissionDenied],
    ["unauthenticated", Code.Unauthenticated],
  ] as const)(
    "shows a full notice after a %s refresh error",
    async (_, code) => {
      const fixture = await setupRefreshFixture();
      const queryClient = renderConsole(callbackPath, fixture);
      await chooseOrganization("Globex (admin)");
      fixture.setList(async () => {
        throw new ConnectError("List failed", code);
      });
      await refetch(queryClient);

      const main = within(screen.getByRole("main"));
      expect(await main.findByRole("alert")).toBeTruthy();
      expect(main.queryByRole("combobox")).toBeNull();
      expect(main.queryByText(refreshNotice)).toBeNull();
      expect(window.location.search).toBe("");
      expect(fixture.linkRequest).not.toHaveBeenCalled();
      if (code === Code.Unauthenticated) {
        expect(
          main.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
        expect(main.queryByRole("button", { name: "Try again" })).toBeNull();
        return;
      }

      fixture.setList(async () => fixture.eligible);
      await click(main.getByRole("button", { name: "Try again" }));
      expect(picker().textContent).toBe("Globex (admin)");
      expect(submitButton().disabled).toBe(false);
      await click(submitButton());
      expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ code: "gh_code", state: "mock-state" }),
      );
      fixture.completeLink();
      expect(await screen.findByText(installationName)).toBeTruthy();
    },
  );

  test.each(["error", "zero eligible"] as const)(
    "keeps the link operation in view after a late organization refresh returns %s",
    async (result) => {
      const fixture = await setupRefreshFixture();
      const queryClient = renderConsole(callbackPath, fixture);
      await chooseOrganization("Globex (admin)");
      const pending = fixture.holdList();
      const refreshing = queryClient.refetchQueries({ type: "active" });
      await waitFor(() => expect(fixture.listRequest).toHaveBeenCalledTimes(2));
      await click(submitButton());
      expect(fixture.linkRequest).toHaveBeenCalledTimes(1);

      const linkStatus = screen.getByRole("status", {
        name: "Linking the GitHub installation",
      });
      await act(async () => {
        if (result === "error") {
          pending.reject(new ConnectError("List failed", Code.Unauthenticated));
        } else {
          pending.resolve([]);
        }
        await refreshing;
      });
      expect(linkStatus.isConnected).toBe(true);
      expect(screen.queryByText(eligibilityNotice)).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Sign in with Delino" }),
      ).toBeNull();
      await refetch(queryClient);
      expect(fixture.listRequest).toHaveBeenCalledTimes(2);

      fixture.completeLink(
        new ConnectError(
          "The installation state expired",
          Code.FailedPrecondition,
        ),
      );
      expect(await screen.findByText(restartNotice)).toBeTruthy();
      await refetch(queryClient);
      expect(screen.getByText("The installation state expired")).toBeTruthy();
      expect(screen.queryByText(eligibilityNotice)).toBeNull();
      expect(fixture.listRequest).toHaveBeenCalledTimes(2);
      expect(fixture.linkRequest).toHaveBeenCalledTimes(1);
    },
  );

  test("waits for the last page before offering every eligible organization", async () => {
    let releaseLastPage!: () => void;
    const lastPage = new Promise<void>((resolve) => {
      releaseLastPage = resolve;
    });
    const { transport, listRequests, linkRequests } = await organizationPages({
      firstRole: Role.OWNER,
      lastRole: Role.ADMIN,
      beforeLastPage: () => lastPage,
    });
    renderConsole(callbackPath, { transport });

    await waitFor(() => expect(listRequests).toHaveLength(2));
    expect(
      screen.getByRole("status", { name: "Loading your organizations" }),
    ).toBeTruthy();
    expect(linkRequests).toHaveLength(0);
    expect(window.location.search).toBe("");

    releaseLastPage();
    await click(
      await screen.findByRole("combobox", { name: "SandRun organization" }),
    );
    expect(
      screen.getAllByRole("option").map((option) => option.textContent),
    ).toEqual(["Acme Robotics (owner)", "Globex (admin)"]);
    await click(screen.getByRole("option", { name: "Globex (admin)" }));
    await click(screen.getByRole("button", { name: "Link installation" }));

    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(linkRequests.map((request) => request.organizationId)).toEqual([
      MOCK_IDS.globex,
    ]);
  });

  test("retries a failed later page before linking to the sole eligible organization", async () => {
    let attempts = 0;
    const { transport, listRequests, linkRequests } = await organizationPages({
      lastRole: Role.ADMIN,
      beforeLastPage: async () => {
        if (++attempts === 1)
          throw new ConnectError("Page failed", Code.Internal);
      },
    });
    renderConsole(callbackPath, { transport });

    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(within(screen.getByRole("main")).getByRole("alert")).toBeTruthy();
    expect(window.location.search).toBe("");
    expect(linkRequests).toHaveLength(0);
    await click(retry);

    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(linkRequests).toMatchObject([
      {
        organizationId: MOCK_IDS.globex,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      },
    ]);
    expect(listRequests.slice(0, 4).map(({ pageToken }) => pageToken)).toEqual([
      "",
      "after-200",
      "",
      "after-200",
    ]);
  });

  test("keeps a full first page when the terminal page is empty", async () => {
    const { transport, listRequests, linkRequests } = await organizationPages(
      {},
    );
    renderConsole(callbackPath, { transport, staleTime: 10_000 });

    expect(await screen.findByText(/Only an owner or admin/)).toBeTruthy();
    expect(listRequests.map(({ pageToken }) => pageToken)).toEqual([
      "",
      "after-200",
    ]);
    expect(linkRequests).toHaveLength(0);

    await click(screen.getByRole("link", { name: "Go to your organizations" }));
    const list = await screen.findByRole("list", {
      name: "Your organizations",
    });
    expect(within(list).getAllByRole("listitem")).toHaveLength(200);
    expect(listRequests).toHaveLength(2);
  });

  test("strips callback values and replaces the setup entry on success", async () => {
    const { transport, completeLink, linkRequest } = holdLinkRequest();
    renderConsole(callbackPath, { transport });
    await submitToGlobex();
    expect(window.location.search).toBe("");
    expect(linkRequest).toHaveBeenCalledTimes(1);
    const historyLength = window.history.length;

    completeLink();

    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(window.history.length).toBe(historyLength);
    expect(linkRequest).toHaveBeenCalledTimes(1);
  });

  test.each(["SandRun link", "Back", "return to setup"] as const)(
    "preserves the current entry after leaving with %s and refreshes Integrations",
    async (navigation) => {
      const { transport, completeLink, linkRequest } = holdLinkRequest();
      window.history.replaceState({ entry: "organizations" }, "", "/");
      window.history.pushState(null, "", callbackPath);
      const queryClient = renderConsole(callbackPath, { transport });
      const installations = createQueryOptions(
        GitHubService.method.listGitHubInstallations,
        { organizationId: MOCK_IDS.globex, pageSize: MAX_PAGE_SIZE },
        { transport },
      );
      queryClient.setQueryDefaults(installations.queryKey, {
        staleTime: Infinity,
      });
      const before = await queryClient.fetchQuery(installations);
      expect(before.installations).toHaveLength(0);
      await submitToGlobex();
      expect(linkRequest).toHaveBeenCalledTimes(1);

      if (navigation === "Back") {
        await act(async () => window.history.back());
      } else {
        await click(screen.getByRole("link", { name: "SandRun" }));
      }
      expect(
        await screen.findByRole("heading", { name: "Organizations" }),
      ).toBeTruthy();
      if (navigation === "return to setup") {
        await act(async () => window.history.back());
        expect(
          await screen.findByText(/has no GitHub installation details/),
        ).toBeTruthy();
      }
      const currentPath =
        navigation === "return to setup" ? "/github/setup" : "/";
      const currentEntry = { entry: navigation };
      window.history.replaceState(currentEntry, "", currentPath);
      const historyLength = window.history.length;

      completeLink();
      // The page has unmounted, so the success refresh of the submitting
      // organization is the signal that the response arrived.
      await waitFor(() => {
        expect(
          queryClient.getQueryState(installations.queryKey)?.isInvalidated,
        ).toBe(true);
      });

      expect(window.location.pathname).toBe(currentPath);
      expect(window.history.state).toEqual(currentEntry);
      expect(window.history.length).toBe(historyLength);
      expect(
        queryClient.getQueryState(installations.queryKey)?.isInvalidated,
      ).toBe(true);
      if (navigation === "return to setup") {
        await click(
          screen.getByRole("link", { name: "Go to your organizations" }),
        );
      }
      await click(await screen.findByRole("link", { name: /Globex/ }));
      await click(await screen.findByRole("link", { name: "Integrations" }));
      expect(await screen.findByText(installationName)).toBeTruthy();
      expect(linkRequest).toHaveBeenCalledTimes(1);
    },
  );

  test.each([
    {
      outcome: "success before render",
      releaseInBatch: true,
      error: undefined,
    },
    {
      outcome: "success after render",
      releaseInBatch: false,
      error: undefined,
    },
    {
      outcome: "failure after render",
      releaseInBatch: false,
      error: new ConnectError(
        "Previous callback failed",
        Code.FailedPrecondition,
      ),
    },
    {
      outcome: "organization mismatch after render",
      releaseInBatch: false,
      error: mismatchError(),
    },
  ])(
    "preserves a batched setup return on $outcome",
    async ({ releaseInBatch, error }) => {
      const { transport, completeLink, linkRequest } = holdLinkRequest();
      const queryClient = renderConsole(callbackPath, { transport });
      const installations = createQueryOptions(
        GitHubService.method.listGitHubInstallations,
        { organizationId: MOCK_IDS.globex, pageSize: MAX_PAGE_SIZE },
        { transport },
      );
      await queryClient.fetchQuery(installations);
      await submitToGlobex();

      const currentEntry = { entry: "returned setup" };
      const returnedPath = "/github/setup#returned";
      const historyLength = window.history.length + 2;
      // The response is not observable in a shared cache, so let it and its
      // handler run before the address is checked.
      const settled = () => new Promise((resolve) => setTimeout(resolve, 50));
      await act(async () => {
        window.history.pushState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate"));
        window.history.pushState(currentEntry, "", returnedPath);
        window.dispatchEvent(new PopStateEvent("popstate"));
        if (releaseInBatch) {
          completeLink(error);
          await settled();
        }
      });
      if (!releaseInBatch) {
        await act(async () => {
          completeLink(error);
          await settled();
        });
      }

      expect(
        within(screen.getByRole("main")).getByRole("alert").textContent,
      ).toMatch(/has no GitHub installation details/);
      expect(window.location.pathname + window.location.hash).toBe(
        returnedPath,
      );
      expect(window.history.state).toEqual(currentEntry);
      expect(window.history.length).toBe(historyLength);
      expect(linkRequest).toHaveBeenCalledTimes(1);
      expect(
        queryClient.getQueryState(installations.queryKey)?.isInvalidated,
      ).toBe(error === undefined);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    },
  );

  test("checks the address before the router renders a navigation", async () => {
    const { transport, completeLink, linkRequest } = holdLinkRequest();
    renderConsole(callbackPath, { transport });
    await submitToGlobex();
    expect(linkRequest).toHaveBeenCalledTimes(1);
    // Change the browser entry before the router receives its popstate event.
    window.history.pushState({ entry: "organizations" }, "", "/");
    completeLink();
    // Let the response and its success handler run before checking the
    // address.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });

    expect(window.location.pathname).toBe("/");
    expect(window.history.state).toEqual({ entry: "organizations" });
  });

  test.each([
    { outcome: "success", error: undefined },
    {
      outcome: "failure",
      error: new ConnectError("State expired", Code.FailedPrecondition),
    },
    {
      outcome: "organization mismatch",
      error: mismatchError(),
    },
    { outcome: "abandoned visit", error: undefined },
  ])(
    "never puts callback values in the mutation cache on $outcome",
    async ({ outcome, error }) => {
      const { transport, completeLink, linkRequest } = holdLinkRequest();
      const queryClient = renderConsole(callbackPath, { transport });
      // The single-use code and state go through a direct transport call, so
      // no mutation exists before, during or after the request.
      const noMutations = () =>
        expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      noMutations();
      await submitToGlobex();
      expect(linkRequest).toHaveBeenCalledTimes(1);
      noMutations();

      const settle = async () => {
        completeLink(error);
        await act(async () => {
          await new Promise((resolve) => setTimeout(resolve, 50));
        });
      };
      if (outcome !== "abandoned visit") {
        await settle();
        noMutations();
      }
      // Leaving the setup page, or its automatic navigation after a
      // success, ends the visit.
      cleanup();
      noMutations();
      if (outcome === "abandoned visit") await settle();
      noMutations();
    },
  );

  test("keeps setup open and shows restart instructions after a failure", async () => {
    const { transport, completeLink, linkRequest } = holdLinkRequest();
    renderConsole(callbackPath, { transport });
    await submitToGlobex();
    expect(linkRequest).toHaveBeenCalledTimes(1);
    const historyLength = window.history.length;

    completeLink(
      new ConnectError(
        "The installation state expired",
        Code.FailedPrecondition,
      ),
    );

    const message = await screen.findByText("The installation state expired");
    expect(message.closest('[role="alert"]')).toBeTruthy();
    expect(
      screen.getByText(
        /The installation link works only once. Start the installation again/,
      ),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/github/setup");
    expect(window.history.length).toBe(historyLength);
    expect(linkRequest).toHaveBeenCalledTimes(1);
  });

  test("an expired issued state keeps the callback on setup and shows restart guidance", async () => {
    const transport = createMockTransport();
    const github = createClient(GitHubService, transport);
    const { url, expireTime } = await github.createGitHubInstallUrl({
      organizationId: MOCK_IDS.globex,
    });
    const state = new URL(url).searchParams.get("state");
    if (!state || !expireTime) throw new Error("Expected state and expiry");
    const clock = rs
      .spyOn(Date, "now")
      .mockReturnValue(timestampMs(expireTime));
    try {
      const query = new URLSearchParams({
        installation_id: "51000002",
        code: "fixture-code",
        state,
      });
      renderConsole(`/github/setup?${query}`, { transport });
      await click(
        await screen.findByRole("combobox", { name: "SandRun organization" }),
      );
      await click(await screen.findByRole("option", { name: /Globex/ }));
      await click(screen.getByRole("button", { name: "Link installation" }));

      expect(
        await screen.findByText(
          /Start the installation again from your organization/,
        ),
      ).toBeTruthy();
      expect(window.location.pathname).toBe("/github/setup");
    } finally {
      clock.mockRestore();
    }
  });

  test("an address without the callback values explains what to do", async () => {
    renderConsole("/github/setup");
    expect(
      await screen.findByText(/has no GitHub installation details/),
    ).toBeTruthy();
  });

  test.each([
    ["one eligible organization", Role.MEMBER],
    ["two eligible organizations", Role.OWNER],
  ] as const)(
    "rejects an out-of-range installation ID with %s",
    async (_scenario, firstRole) => {
      const { transport, linkRequests } = await organizationPages({
        firstRole,
        lastRole: Role.ADMIN,
      });
      renderConsole(
        "/github/setup?installation_id=9223372036854775808&code=c&state=s",
        { transport },
      );

      const alert = await within(screen.getByRole("main")).findByRole("alert");
      expect(alert.textContent).toContain("has no GitHub installation details");
      expect(window.location.search).toBe("");
      expect(
        screen.queryByRole("combobox", { name: "SandRun organization" }),
      ).toBeNull();
      expect(linkRequests).toHaveLength(0);
    },
  );
});

describe("GitHub setup callback size limits", () => {
  test.each([
    ["a code over 512 bytes", { code: "a".repeat(513), state: "s" }],
    ["a multibyte code over 512 bytes", { code: "é".repeat(257), state: "s" }],
    ["a state over 128 bytes", { code: "c", state: "a".repeat(129) }],
    ["a multibyte state over 128 bytes", { code: "c", state: "€".repeat(43) }],
  ] as const)(
    "rejects %s without organization or link requests",
    async (_name, values) => {
      const { transport, listRequests, linkRequests } = await organizationPages(
        {
          firstRole: Role.OWNER,
          lastRole: Role.ADMIN,
        },
      );
      const query = new URLSearchParams({
        installation_id: "51000001",
        ...values,
      });
      renderConsole(`/github/setup?${query}`, { transport });

      const alert = await within(screen.getByRole("main")).findByRole("alert");
      expect(alert.textContent).toContain("has no GitHub installation details");
      expect(window.location.search).toBe("");
      expect(
        screen.queryByRole("combobox", { name: "SandRun organization" }),
      ).toBeNull();
      expect(listRequests).toHaveLength(0);
      expect(linkRequests).toHaveLength(0);
    },
  );

  test("accepts values exactly at the limits and links the one eligible organization", async () => {
    // Exactly 512 and 128 UTF-8 bytes.
    const code = "é".repeat(256);
    const state = "€".repeat(42) + "aa";
    // Globex is the only eligible organization, and it has few installations,
    // so its Integrations page shows the new one.
    const { transport, linkRequests } = await organizationPages({
      firstRole: Role.MEMBER,
      lastRole: Role.ADMIN,
      githubInstallStateFixtures: [{ organizationId: MOCK_IDS.globex, state }],
    });
    const query = new URLSearchParams({
      installation_id: "51000001",
      code,
      state,
    });
    renderConsole(`/github/setup?${query}`, { transport });

    expect(await screen.findByText(/github-org-51000001/)).toBeTruthy();
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.globex}/integrations`,
    );
    expect(linkRequests).toHaveLength(1);
    expect(linkRequests[0]).toMatchObject({
      organizationId: MOCK_IDS.globex,
      githubInstallationId: 51000001n,
      code,
      state,
    });
  });
});
