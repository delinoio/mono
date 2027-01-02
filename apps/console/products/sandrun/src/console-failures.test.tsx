// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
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
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { ApiKeyService } from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  GitHubService,
  type UnlinkGitHubInstallationRequest,
  type UpdateGitHubInstallationRequest,
} from "@delino/sandrun-protos/v1/github_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import {
  type ListRunnerProfilesResponse,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type ListRequestsRequest,
  type ListRunnersRequest,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { onlineManager, QueryClient } from "@tanstack/react-query";
import { runnerGroupFixture } from "../e2e/runner-group-transport.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
  settle,
  click,
  type,
  refetch,
  gatedTransport,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("failed query refreshes", () => {
  const keyPath = `/orgs/${MOCK_IDS.acme}/api-keys`;
  const refreshNotice = /The last refresh failed/;
  const seededKey = /claude-on-laptop/;

  function queryFixture(
    methodName: string,
    fixtureNextPage?: string,
    mock = createMockTransport(),
  ) {
    const pageTokens: string[] = [];
    let failure: Error | undefined;
    let failContinuationOnly = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== methodName) return mock.unary(method, ...args);
        const token = (args[3] as { pageToken?: string }).pageToken ?? "";
        pageTokens.push(token);
        if (failure !== undefined && (!failContinuationOnly || token !== "")) {
          throw failure;
        }
        const response = await mock.unary(method, ...args);
        if (fixtureNextPage !== undefined && token === "") {
          Object.assign(response.message, { nextPageToken: fixtureNextPage });
        }
        return response;
      },
    };
    return {
      underlyingTransport: mock,
      transport,
      pageTokens,
      fail(error: Error | undefined, continuationOnly = false) {
        failure = error;
        failContinuationOnly = continuationOnly;
      },
    };
  }

  describe("the organization switcher", () => {
    const path = `/orgs/${MOCK_IDS.acme}/requests`;
    const orgListKey = createConnectQueryKey({
      schema: OrganizationService.method.listOrganizations,
      cardinality: undefined,
    });
    const combobox = { name: "Organization" };
    const retry = { name: "Try again" };
    const signIn = { name: "Sign in with Delino" };

    async function refreshList(client: QueryClient) {
      await act(async () => {
        await client.refetchQueries({ queryKey: orgListKey });
      });
    }

    test("offers retry after a first-load error", async () => {
      const fixture = queryFixture("ListOrganizations");
      fixture.fail(new ConnectError("offline", Code.Internal));
      renderConsole(path, fixture);
      const topBar = within(screen.getByRole("banner"));

      expect((await topBar.findByRole("alert")).textContent).toContain(
        "Something went wrong. Try again.",
      );
      expect(topBar.queryByRole("combobox", combobox)).toBeNull();
      expect(topBar.queryByText(refreshNotice)).toBeNull();
      await screen.findByRole("heading", { name: "Requests", level: 1 });

      fixture.fail(undefined);
      await click(topBar.getByRole("button", retry));
      expect(await topBar.findByRole("combobox", combobox)).toBeTruthy();
      expect(topBar.queryByRole("alert")).toBeNull();
    });

    test.each([
      [
        Code.NotFound,
        "This item was not found, or you no longer have access to it.",
        retry,
      ],
      [Code.PermissionDenied, "You do not have permission to do this.", retry],
      [Code.Unauthenticated, "Your session ended. Sign in again.", signIn],
    ] as const)(
      "closes the open switcher after %s",
      async (code, message, action) => {
        const fixture = queryFixture("ListOrganizations");
        const client = renderConsole(path, fixture);
        const topBar = within(screen.getByRole("banner"));
        await click(await topBar.findByRole("combobox", combobox));
        await screen.findByRole("option", { name: "Northwind Labs" });

        fixture.fail(new ConnectError("list unavailable", code));
        await refreshList(client);

        expect(await topBar.findByText(message)).toBeTruthy();
        expect(topBar.getByRole("button", action)).toBeTruthy();
        expect(topBar.queryByText(refreshNotice)).toBeNull();
        expect(topBar.queryByRole("combobox", combobox)).toBeNull();
        expect(screen.queryAllByRole("option")).toHaveLength(0);
        expect(topBar.getByRole("link", { name: "SandRun" })).toBeTruthy();
        expect(
          topBar.getByRole("link", { name: "Account settings" }),
        ).toBeTruthy();
        expect(topBar.getByRole("button", { name: "Sign out" })).toBeTruthy();
        expect(
          screen.getByRole("heading", { name: "Requests", level: 1 }),
        ).toBeTruthy();
        expect(window.location.pathname).toBe(path);
      },
    );

    test("keeps open options after a transient error and updates them after retry", async () => {
      const fixture = queryFixture("ListOrganizations");
      const client = renderConsole(path, fixture);
      const topBar = within(screen.getByRole("banner"));
      const selector = await topBar.findByRole("combobox", combobox);
      await click(selector);
      const northwind = await screen.findByRole("option", {
        name: "Northwind Labs",
      });

      fixture.fail(new ConnectError("offline", Code.Internal));
      await refreshList(client);

      expect(await topBar.findByText(refreshNotice)).toBeTruthy();
      expect(topBar.getByRole("combobox", combobox)).toBe(selector);
      expect(screen.getByRole("option", { name: "Northwind Labs" })).toBe(
        northwind,
      );

      const { organization } = await createClient(
        OrganizationService,
        fixture.underlyingTransport,
      ).createOrganization({ name: "Fabrikam" });
      fixture.fail(undefined);
      await click(topBar.getByRole("button", retry));
      await waitFor(() => expect(topBar.queryByText(refreshNotice)).toBeNull());
      if (selector.getAttribute("aria-expanded") !== "true")
        await click(selector);
      await click(await screen.findByRole("option", { name: "Fabrikam" }));

      expect(window.location.pathname).toBe(
        `/orgs/${organization!.organizationId}/requests`,
      );
      expect(
        await screen.findByRole("heading", { name: "Requests", level: 1 }),
      ).toBeTruthy();
    });
  });

  for (const [name, error] of [
    ["unavailable", new ConnectError("offline", Code.Unavailable)],
    ["network error", new TypeError("Failed to fetch")],
    ["internal", new ConnectError("internal", Code.Internal)],
    ["deadline", new ConnectError("deadline", Code.DeadlineExceeded)],
  ] as const) {
    test(`keeps the layout and typed form value after an organization refresh fails with ${name}`, async () => {
      const fixture = queryFixture("GetOrganization");
      const client = renderConsole(keyPath, fixture);
      await screen.findByText(seededKey);
      const nav = screen.getByRole("navigation", { name: "Organization" });
      await click(screen.getByRole("button", { name: "Create API key" }));
      const dialog = screen.getByRole("dialog");
      const input = within(dialog).getByRole<HTMLInputElement>("textbox", {
        name: "Name",
      });
      await type(input, "deploy-bot");

      fixture.fail(error);
      await refetch(client);

      const notice = await screen.findByText(refreshNotice);
      expect(nav.isConnected).toBe(true);
      expect(screen.getByText(seededKey)).toBeTruthy();
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(within(dialog).getByRole("textbox", { name: "Name" })).toBe(input);
      expect(input.value).toBe("deploy-bot");

      fixture.fail(undefined);
      await click(
        within(notice.closest('[role="alert"]') as HTMLElement).getByRole(
          "button",
          {
            name: "Try again",
            hidden: true,
          },
        ),
      );
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(input.value).toBe("deploy-bot");
    });
  }

  test("hides shared organization keys if the directory refresh fails", async () => {
    const fixture = queryFixture("GetOrganization");
    const client = renderConsole("/orgs/studio/sandrun/api-keys", {
      ...fixture,
      mount: {
        organizationPath: "/orgs/studio",
        organizationId: MOCK_IDS.acme,
      },
    });
    await screen.findByText(seededKey);
    fixture.fail(new ConnectError("directory unavailable", Code.Unavailable));
    await refetch(client);
    await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByText(seededKey).closest("[hidden]")).not.toBeNull();
    expect(
      screen.queryByRole("list", { name: "Personal API keys" }),
    ).toBeNull();
  });

  test("keeps the one-time secret dialog after an organization refresh fails", async () => {
    const fixture = queryFixture("GetOrganization");
    const client = renderConsole(keyPath, fixture);
    await screen.findByText(seededKey);
    await click(screen.getByRole("button", { name: "Create API key" }));
    await type(screen.getByRole("textbox", { name: "Name" }), "deploy-bot");
    await click(screen.getByRole("button", { name: "Create key" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Your new personal API key",
    });
    const secret = dialog.querySelector(
      "textarea",
    ) as HTMLTextAreaElement | null;
    expect(secret?.value).toMatch(/^sandrun_/);

    fixture.fail(new ConnectError("refresh failed", Code.Internal));
    await refetch(client);

    await screen.findByText(refreshNotice);
    expect(
      screen.getByRole("dialog", { name: "Your new personal API key" }),
    ).toBe(dialog);
    expect(dialog.querySelector("textarea")).toBe(secret);
  });

  for (const [code, message] of [
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ] as const) {
    test(`shows a full organization error for ${Code[code]} after loading`, async () => {
      const fixture = queryFixture("GetOrganization");
      const client = renderConsole(keyPath, fixture);
      await screen.findByText(seededKey);

      fixture.fail(new ConnectError("organization unavailable", code));
      await refetch(client);

      expect(await screen.findByText(message)).toBeTruthy();
      if (code === Code.Unauthenticated) {
        expect(
          screen.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      } else {
        expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      }
      expect(
        screen.queryByRole("navigation", { name: "Organization" }),
      ).toBeNull();
      expect(screen.queryByText(seededKey)).toBeNull();
      expect(screen.queryByText(refreshNotice)).toBeNull();
    });
  }

  for (const method of ["GetOrganization", "ListApiKeys"]) {
    test(`shows a full error when the first ${method} request fails`, async () => {
      const fixture = queryFixture(method);
      fixture.fail(new ConnectError("offline", Code.Unavailable));
      renderConsole(keyPath, fixture);

      expect(
        await screen.findByText(/SandRun is not available right now/),
      ).toBeTruthy();
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(screen.queryByText(seededKey)).toBeNull();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    });
  }

  for (const [path, method, loadedText] of [
    ["/", "ListOrganizations", "Acme Robotics"],
    [`/orgs/${MOCK_IDS.acme}`, "GetCapacity", "build-box"],
    [
      `/orgs/${MOCK_IDS.acme}/profiles`,
      "ListRunnerProfiles",
      "sandrun-linux-build",
    ],
    [`/orgs/${MOCK_IDS.acme}/members`, "ListMembers", "Ada Park"],
    [
      `/orgs/${MOCK_IDS.acme}/members`,
      "ListInvitations",
      "No pending invitations",
    ],
    [
      `/orgs/${MOCK_IDS.acme}/integrations`,
      "GetOwnSandLink",
      "Manage devices in the OwnSand console",
    ],
    [
      `/orgs/${MOCK_IDS.acme}/integrations`,
      "ListGitHubInstallations",
      "acme-robotics · Active",
    ],
  ] as const) {
    test(`keeps ${method} content after a transient error and replaces it after a terminal error`, async () => {
      const fixture = queryFixture(method);
      const client = renderConsole(path, fixture);
      const content = await screen.findByText(loadedText);

      fixture.fail(new ConnectError("offline", Code.Internal));
      await refetch(client);

      await screen.findByText(refreshNotice);
      expect(screen.getByText(loadedText)).toBe(content);

      fixture.fail(new ConnectError("access revoked", Code.PermissionDenied));
      await refetch(client);

      await screen.findByText(/You do not have permission to do this\.$/);
      expect(screen.queryByText(loadedText)).toBeNull();
      expect(screen.queryByText(refreshNotice)).toBeNull();
    });
  }

  describe("runner profiles on work pages", () => {
    const orgPath = `/orgs/${MOCK_IDS.acme}`;
    const profileError = /^Could not load runner profiles\./;
    const profileShortId = "0193b000…00b1";
    const profilesKey = createConnectQueryKey({
      schema: RunnerProfileService.method.listRunnerProfiles,
      cardinality: undefined,
    });

    function profileFixture() {
      const mock = createMockTransport();
      const listFilters: string[] = [];
      let failure: ConnectError | undefined;
      let linuxProfileName: string | undefined = "linux-build";
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name === "ListRequests" || method.name === "ListRunners") {
            listFilters.push(
              (args[3] as ListRequestsRequest | ListRunnersRequest)
                .runnerProfileId,
            );
          }
          if (method.name !== "ListRunnerProfiles") {
            return mock.unary(method, ...args);
          }
          if (failure) throw failure;

          const response = await mock.unary(method, ...args);
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.flatMap((profile) => {
            if (profile.runnerProfileId !== MOCK_IDS.linuxProfile)
              return [profile];
            return linuxProfileName === undefined
              ? []
              : [{ ...profile, name: linuxProfileName }];
          });
          return response;
        },
      };
      return {
        transport,
        listFilters,
        fail(error: ConnectError) {
          failure = error;
        },
        recover(name: string | undefined) {
          failure = undefined;
          linuxProfileName = name;
        },
      };
    }

    async function refreshProfiles(client: QueryClient) {
      await act(async () => {
        await client.refetchQueries({ queryKey: profilesKey });
      });
    }

    function profileFilter() {
      return screen.getByRole<HTMLButtonElement>("combobox", {
        name: "Runner profile",
      });
    }

    async function chooseProfile(name: string) {
      await click(profileFilter());
      await click(await screen.findByRole("option", { name }));
    }

    for (const { path, tableName, hasFilter } of [
      { path: orgPath, tableName: "Waiting requests", hasFilter: false },
      { path: `${orgPath}/requests`, tableName: "Requests", hasFilter: true },
      { path: `${orgPath}/runners`, tableName: "Runners", hasFilter: true },
    ]) {
      async function workTable() {
        return screen.findByRole("table", { name: tableName });
      }

      test(`${tableName} keeps cached profiles on a transient refresh failure`, async () => {
        const fixture = profileFixture();
        const client = renderConsole(path, fixture);
        await waitFor(async () =>
          expect(
            within(await workTable()).getAllByText("linux-build").length,
          ).toBeGreaterThan(0),
        );
        if (hasFilter) await chooseProfile("linux-build");
        const table = await workTable();

        fixture.fail(new ConnectError("offline", Code.Internal));
        await refreshProfiles(client);

        await screen.findByText(refreshNotice);
        expect(screen.queryByText(profileError)).toBeNull();
        expect(await workTable()).toBe(table);
        expect(
          within(table).getAllByText("linux-build").length,
        ).toBeGreaterThan(0);
        if (hasFilter) {
          expect(profileFilter().disabled).toBe(false);
          expect(profileFilter().textContent).toBe("linux-build");
          expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
          await chooseProfile("All profiles");
          expect(fixture.listFilters.at(-1)).toBe("");
          await chooseProfile("linux-build");
          expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
        }

        fixture.recover("linux-build-renamed");
        await click(screen.getByRole("button", { name: "Try again" }));
        await waitFor(() =>
          expect(
            within(table).getAllByText("linux-build-renamed").length,
          ).toBeGreaterThan(0),
        );
        expect(screen.queryByText(refreshNotice)).toBeNull();
        if (hasFilter) {
          expect(profileFilter().textContent).toBe("linux-build-renamed");
          expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
        }
      });

      for (const code of [
        Code.NotFound,
        Code.PermissionDenied,
        Code.Unauthenticated,
      ]) {
        test(`${tableName} falls back to IDs on ${Code[code]}`, async () => {
          const fixture = profileFixture();
          const client = renderConsole(path, fixture);
          await waitFor(async () =>
            expect(
              within(await workTable()).getAllByText("linux-build").length,
            ).toBeGreaterThan(0),
          );
          if (hasFilter) {
            await chooseProfile("linux-build");
            expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
          }

          fixture.fail(new ConnectError("profile list unavailable", code));
          await refreshProfiles(client);

          expect(screen.queryByText(refreshNotice)).toBeNull();
          const table = await workTable();
          expect(within(table).queryByText("linux-build")).toBeNull();
          expect(
            within(table).getAllByText(profileShortId).length,
          ).toBeGreaterThan(0);
          if (hasFilter) {
            expect(profileFilter().disabled).toBe(true);
            expect(profileFilter().textContent).toBe("All profiles");
            expect(fixture.listFilters.at(-1)).toBe("");
          }
          if (code === Code.Unauthenticated) {
            expect(
              screen.getByText("Your session ended. Sign in again."),
            ).toBeTruthy();
            expect(
              screen.getByRole("button", { name: "Sign in with Delino" }),
            ).toBeTruthy();
            expect(
              screen.queryByRole("button", { name: "Try again" }),
            ).toBeNull();
            return;
          }

          await screen.findByText(profileError);
          // The two retryable failures exercise recovery with and without the
          // previously selected profile.
          const recoveredName =
            code === Code.NotFound ? "linux-build-renamed" : undefined;
          const previousListCalls = fixture.listFilters.length;
          fixture.recover(recoveredName);
          await click(screen.getByRole("button", { name: "Try again" }));
          await waitFor(() =>
            expect(screen.queryByText(profileError)).toBeNull(),
          );
          if (hasFilter) {
            expect(profileFilter().disabled).toBe(false);
            expect(profileFilter().textContent).toBe(
              recoveredName ?? "All profiles",
            );
            if (recoveredName === undefined) {
              expect(fixture.listFilters).toHaveLength(previousListCalls);
            } else {
              expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
            }
          }
          const recoveredTable = await workTable();
          expect(
            within(recoveredTable).getAllByText(recoveredName ?? profileShortId)
              .length,
          ).toBeGreaterThan(0);
        });
      }

      test(`${tableName} keeps work visible when the initial profile load fails`, async () => {
        const fixture = profileFixture();
        fixture.fail(new ConnectError("offline", Code.Internal));
        renderConsole(path, fixture);

        await screen.findByText(profileError);
        const table = await workTable();
        expect(
          within(table).getAllByText(profileShortId).length,
        ).toBeGreaterThan(0);
        expect(screen.queryByText(refreshNotice)).toBeNull();
        if (hasFilter) {
          expect(profileFilter().disabled).toBe(true);
          expect(profileFilter().textContent).toBe("All profiles");
          expect(fixture.listFilters).toEqual([""]);
        }

        fixture.recover("linux-build");
        await click(screen.getByRole("button", { name: "Try again" }));
        await waitFor(() =>
          expect(
            within(table).getAllByText("linux-build").length,
          ).toBeGreaterThan(0),
        );
        expect(screen.queryByText(profileError)).toBeNull();
        if (hasFilter) expect(profileFilter().disabled).toBe(false);
      });
    }
  });

  describe("the runner group picker", () => {
    const selectedGroup = "sandrun-private · selected";
    const defaultGroup = "Default (default) · all";
    const prompt = "Choose a runner group";

    async function openGroupDialog(transport: Transport) {
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport,
      });
      const installation = within(
        await screen.findByRole("list", { name: "GitHub installations" }),
      ).getAllByRole("listitem")[0]!;
      await click(
        within(installation).getByRole("button", {
          name: "Change runner group for acme-robotics",
        }),
      );
      const dialog = screen.getByRole("dialog");
      return {
        client,
        dialog,
        save: within(dialog).getByRole("button", { name: "Save" }),
        form: dialog.querySelector("form")!,
        findGroup: () =>
          within(dialog).findByRole("combobox", { name: "Runner group" }),
      };
    }

    async function choose(group: HTMLElement, name: string) {
      await click(group);
      await click(await screen.findByRole("option", { name }));
    }

    test("identifies the GitHub organization on each trigger and dialog", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport: fixture.transport,
      });
      const list = await screen.findByRole("list", {
        name: "GitHub installations",
      });
      for (const login of ["acme-robotics", "acme-robotics-2"]) {
        const row = within(list)
          .getAllByRole("listitem")
          .find((item) => item.textContent?.startsWith(`${login} · `));
        expect(row).toBeDefined();
        const trigger = within(row!).getByRole("button", {
          name: `Change runner group for ${login}`,
        });
        expect(trigger.textContent).toBe("Change runner group");
        await click(trigger);
        const dialog = await screen.findByRole("dialog", {
          name: `Change the runner group for ${login}`,
        });
        expect(
          await within(dialog).findByRole("combobox", {
            name: "Runner group",
          }),
        ).toBeTruthy();
        await click(within(dialog).getByRole("button", { name: "Cancel" }));
        await waitFor(() => expect(dialog.isConnected).toBe(false));
      }
    });

    test("identifies the GitHub account in each runner group form with the same group names", async () => {
      const mock = createMockTransport();
      const updates: UpdateGitHubInstallationRequest[] = [];
      const unlinks: UnlinkGitHubInstallationRequest[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name === GitHubService.method.updateGitHubInstallation.name
          ) {
            updates.push(args[3] as UpdateGitHubInstallationRequest);
            throw new ConnectError("Update failed", Code.Internal);
          }
          if (
            method.name === GitHubService.method.unlinkGitHubInstallation.name
          ) {
            unlinks.push(args[3] as UnlinkGitHubInstallationRequest);
          }
          return mock.unary(method, ...args);
        },
      };
      const { installations } = await createClient(
        GitHubService,
        mock,
      ).listGitHubInstallations({ organizationId: MOCK_IDS.acme });
      const logins = ["acme-robotics", "acme-robotics-2"] as const;
      const installationIds = logins.map(
        (login) =>
          installations.find(
            (installation) => installation.githubAccountLogin === login,
          )!.installationId,
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
      const list = await screen.findByRole("list", {
        name: "GitHub installations",
      });
      const rowFor = (login: string) =>
        within(list)
          .getAllByRole("listitem")
          .find((item) => item.textContent?.startsWith(`${login} · `))!;

      const formTexts: string[] = [];
      for (const login of logins) {
        await click(
          within(rowFor(login)).getByRole("button", {
            name: `Change runner group for ${login}`,
          }),
        );
        const dialog = await screen.findByRole("dialog", {
          name: `Change the runner group for ${login}`,
        });
        const group = await within(dialog).findByRole("combobox", {
          name: "Runner group",
        });
        expect(group.textContent).toBe("Default (default) · all");
        const form = dialog.querySelector("form")!;
        formTexts.push(form.textContent ?? "");
        expect(form.textContent).toContain(login);
        await click(group);
        await click(
          await screen.findByRole("option", {
            name: "sandrun-private · selected",
          }),
        );
        await click(within(dialog).getByRole("button", { name: "Save" }));
        expect(
          await within(dialog).findByText("Something went wrong. Try again."),
        ).toBeTruthy();
        await click(within(dialog).getByRole("button", { name: "Cancel" }));
        await waitFor(() => expect(dialog.isConnected).toBe(false));
      }
      expect(formTexts[0]).not.toBe(formTexts[1]);
      expect(updates.map(({ installationId }) => installationId)).toEqual(
        installationIds,
      );

      for (const login of logins) {
        await click(
          within(rowFor(login)).getByRole("button", { name: "Unlink" }),
        );
        const confirm = await screen.findByRole("alertdialog", {
          name: `Unlink ${login}?`,
        });
        expect(confirm.textContent).toContain(login);
        await act(async () => fireEvent.keyDown(confirm, { key: "Escape" }));
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
      }
      expect(unlinks).toEqual([]);
    });

    test("requires a new choice after a successful refresh removes the selected group", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, dialog, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      await choose(group, selectedGroup);

      fixture.setGroups([1n]);
      await refetch(client);

      await waitFor(() => expect(group.textContent).toBe(prompt));
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await click(group);
      expect(screen.queryByRole("option", { name: selectedGroup })).toBeNull();
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);

      fixture.setGroups();
      await refetch(client);
      await screen.findByRole("option", { name: selectedGroup });
      expect(group.textContent).toBe(prompt);
      expect((save as HTMLButtonElement).disabled).toBe(true);

      await click(screen.getByRole("option", { name: defaultGroup }));
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);

      await choose(group, selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);
      await click(save);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(fixture.updates).toEqual([
        expect.objectContaining({
          organizationId: MOCK_IDS.acme,
          installationId: MOCK_IDS.installation,
          githubRunnerGroupId: 7n,
        }),
      ]);
    });

    test("disables saving an unchanged runner group", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      expect(group.textContent).toBe(defaultGroup);
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);

      await choose(group, selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);
      await choose(group, defaultGroup);
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);
    });

    test("follows another administrator's change while the picker is untouched", async () => {
      const mock = createMockTransport();
      const fixture = runnerGroupFixture(mock);
      const { client, dialog, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      expect(group.textContent).toBe(defaultGroup);

      await createClient(GitHubService, mock).updateGitHubInstallation({
        organizationId: MOCK_IDS.acme,
        installationId: MOCK_IDS.installation,
        githubRunnerGroupId: 7n,
      });
      await refetch(client);

      await waitFor(() => expect(group.textContent).toBe(selectedGroup));
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);
      expect(dialog.isConnected).toBe(true);
    });

    test("keeps an explicit choice when another administrator changes the group", async () => {
      const mock = createMockTransport();
      const fixture = runnerGroupFixture(mock);
      const { client, dialog, save, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      await choose(group, selectedGroup);
      await choose(group, defaultGroup);

      await createClient(GitHubService, mock).updateGitHubInstallation({
        organizationId: MOCK_IDS.acme,
        installationId: MOCK_IDS.installation,
        githubRunnerGroupId: 7n,
      });
      await refetch(client);

      // Wait for the refreshed installation to render before saving.
      await waitFor(() =>
        expect((save as HTMLButtonElement).disabled).toBe(false),
      );
      expect(group.textContent).toBe(defaultGroup);
      await click(save);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(fixture.updates).toEqual([
        expect.objectContaining({ githubRunnerGroupId: 1n }),
      ]);
    });

    test("refreshes the list and clears a group that the server rejects as missing", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { dialog, save, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      await choose(group, selectedGroup);

      // The group vanished in GitHub, but the cached list still offers it.
      fixture.setGroups([1n]);
      await click(save);

      expect(
        await within(dialog).findByText(/has no such runner group/),
      ).toBeTruthy();
      await waitFor(() => expect(group.textContent).toBe(prompt));
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await click(group);
      expect(screen.queryByRole("option", { name: selectedGroup })).toBeNull();
      await click(screen.getByRole("option", { name: defaultGroup }));
      expect(fixture.updates).toEqual([
        expect.objectContaining({ githubRunnerGroupId: 7n }),
      ]);
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(dialog.isConnected).toBe(false));

      // Reopening inside the stale time reads the list again.
      const reopened = within(
        (
          await screen.findByRole("list", { name: "GitHub installations" })
        ).querySelector("li")!,
      );
      await click(
        reopened.getByRole("button", {
          name: "Change runner group for acme-robotics",
        }),
      );
      const next = await screen.findByRole("combobox", {
        name: "Runner group",
      });
      await click(next);
      expect(screen.queryByRole("option", { name: selectedGroup })).toBeNull();
      expect(screen.getByRole("option", { name: defaultGroup })).toBeTruthy();
    });

    test("rejects a submit that races a cached list without the selected group", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      await choose(group, selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);

      const queryKey = createConnectQueryKey({
        schema: GitHubService.method.listGitHubRunnerGroups,
        input: {
          organizationId: MOCK_IDS.acme,
          installationId: MOCK_IDS.installation,
        },
        transport: fixture.transport,
        cardinality: "finite",
      });
      // The act callback is synchronous, so React cannot commit the cache
      // change before the submit handler runs: the dialog still renders the
      // former list while the query cache already holds the new one.
      await act(async () => {
        client.setQueryData(queryKey, (former) => {
          if (former === undefined) throw new Error("group list not cached");
          return {
            ...former,
            runnerGroups: former.runnerGroups.filter(
              (g) => g.githubRunnerGroupId === 1n,
            ),
          };
        });
        fireEvent.submit(form);
      });
      await settle();

      expect(fixture.updates).toHaveLength(0);
      await waitFor(() => expect(group.textContent).toBe(prompt));
      expect((save as HTMLButtonElement).disabled).toBe(true);
    });

    test("blocks submission when the saved group is absent on first load", async () => {
      const mock = createMockTransport();
      await createClient(GitHubService, mock).updateGitHubInstallation({
        organizationId: MOCK_IDS.acme,
        installationId: MOCK_IDS.installation,
        githubRunnerGroupId: 7n,
      });
      const fixture = runnerGroupFixture(mock);
      fixture.setGroups([1n]);
      const { save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );

      expect((await findGroup()).textContent).toBe(prompt);
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);
    });

    test("explains an empty runner group list and refreshes it", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      fixture.setGroups([]);
      const { dialog, save, form } = await openGroupDialog(fixture.transport);

      expect(
        await within(dialog).findByText("No runner groups are available"),
      ).toBeTruthy();
      expect(
        within(dialog).getByText(
          "This GitHub organization has no runner groups that SandRun can use. Create a runner group in GitHub or grant the SandRun GitHub App access to one, then refresh.",
        ),
      ).toBeTruthy();
      expect(within(dialog).queryByRole("combobox")).toBeNull();
      expect((save as HTMLButtonElement).disabled).toBe(true);
      const refresh = within(dialog).getByRole("button", { name: "Refresh" });
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);

      fixture.setGroups();
      await click(refresh);
      const group = await within(dialog).findByRole("combobox", {
        name: "Runner group",
      });
      expect(group.textContent).toBe(prompt);
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await choose(group, selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);
      await click(save);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(fixture.updates).toEqual([
        expect.objectContaining({
          organizationId: MOCK_IDS.acme,
          installationId: MOCK_IDS.installation,
          githubRunnerGroupId: 7n,
        }),
      ]);
    });

    test("keeps a current selection through a transient failure and a successful retry", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, dialog, save, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      expect(group.textContent).toBe(defaultGroup);
      await choose(group, selectedGroup);

      fixture.fail(Code.Internal);
      await refetch(client);

      await within(dialog).findByText(refreshNotice);
      expect(await findGroup()).toBe(group);
      expect(group.textContent).toBe(selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);

      fixture.fail();
      await click(within(dialog).getByRole("button", { name: "Try again" }));
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(within(dialog).queryByText(refreshNotice)).toBeNull();
      expect(group.textContent).toBe(selectedGroup);
      await click(save);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(fixture.updates).toEqual([
        expect.objectContaining({ githubRunnerGroupId: 7n }),
      ]);
    });

    test("blocks submission when a terminal refresh error hides a cached list", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, dialog, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      await findGroup();

      fixture.fail(Code.PermissionDenied);
      await refetch(client);

      await within(dialog).findByRole("alert");
      expect(within(dialog).queryByRole("combobox")).toBeNull();
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);
    });
  });

  test.each([
    ["requests", "ListRequests", "Requests", "Loading requests"],
    ["runners", "ListRunners", "Runners", "Loading runners"],
    ["dev-sessions", "ListDevSessions", "Dev sessions", "Loading dev sessions"],
  ])(
    "omits the %s table region while loading and after an initial error",
    async (route, methodName, name, loading) => {
      const fixture = queryFixture(methodName);
      fixture.fail(new ConnectError("offline", Code.Internal));
      let releaseFirstPage!: () => void;
      const firstPage = new Promise<void>((resolve) => {
        releaseFirstPage = resolve;
      });
      const transport: Transport = {
        ...fixture.transport,
        async unary(method, ...args) {
          if (method.name === methodName) await firstPage;
          return fixture.transport.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/${route}`, { transport });
      const region = { name: `${name} table` };

      await screen.findByRole("status", { name: loading });
      expect(screen.queryByRole("region", region)).toBeNull();
      expect(document.querySelector('.table-wrap[tabindex="0"]')).toBeNull();

      await act(async () => releaseFirstPage());
      await screen.findByText("Something went wrong. Try again.");
      expect(screen.queryByRole("region", region)).toBeNull();
      expect(document.querySelector('.table-wrap[tabindex="0"]')).toBeNull();
    },
  );

  const infiniteLists = [
    ["api-keys", "ListApiKeys", "list", "Personal API keys"],
    ["audit", "ListAuditEvents", "table", "Audit events"],
    ["requests", "ListRequests", "table", "Requests"],
    ["runners", "ListRunners", "table", "Runners"],
    ["dev-sessions", "ListDevSessions", "table", "Dev sessions"],
  ] as const;

  for (const [route, method, role, name] of infiniteLists) {
    test(`keeps ${route} loaded when a background refresh fails`, async () => {
      const fixture = queryFixture(method);
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/${route}`, fixture);
      const list = await screen.findByRole(role, { name });

      fixture.fail(new ConnectError("offline", Code.Internal));
      await refetch(client);

      await screen.findByText(refreshNotice);
      expect(screen.getByRole(role, { name })).toBe(list);
      fixture.fail(undefined);
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(screen.getByRole(role, { name })).toBe(list);
    });

    test(`retries the failed ${route} continuation with its original page token`, async () => {
      const mock = createMockTransport();
      let nextPage = "50";
      if (route === "audit") {
        const { events } = await createClient(
          AuditService,
          mock,
        ).listAuditEvents({ organizationId: MOCK_IDS.acme });
        nextPage = events.at(-1)!.auditEventId;
      } else if (route === "requests" || route === "runners") {
        const work = createClient(WorkService, mock);
        const firstPage = { organizationId: MOCK_IDS.acme, pageSize: 1 };
        const response =
          route === "requests"
            ? await work.listRequests(firstPage)
            : await work.listRunners(firstPage);
        nextPage = response.nextPageToken;
      } else if (route === "dev-sessions") {
        // Dev session tokens are the last returned session ID, not an offset.
        const response = await createClient(
          DevSessionService,
          mock,
        ).listDevSessions({
          organizationId: MOCK_IDS.acme,
          pageSize: 1,
        });
        nextPage = response.nextPageToken;
      }
      expect(nextPage).not.toBe("");
      const fixture = queryFixture(method, nextPage, mock);
      renderConsole(`/orgs/${MOCK_IDS.acme}/${route}`, fixture);
      const list = await screen.findByRole(role, { name });

      fixture.fail(
        new ConnectError("continuation failed", Code.Internal),
        true,
      );
      await click(screen.getByRole("button", { name: "Show more" }));
      expect(
        await screen.findByText("Something went wrong. Try again."),
      ).toBeTruthy();
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(screen.getByRole(role, { name })).toBe(list);

      fixture.fail(undefined);
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(fixture.pageTokens).toEqual(["", nextPage, nextPage]);
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(screen.getByRole(role, { name })).toBe(list);
    });
  }

  test("replaces an infinite list after a terminal continuation error", async () => {
    const fixture = queryFixture("ListApiKeys", "50");
    renderConsole(keyPath, fixture);
    await screen.findByText(seededKey);

    fixture.fail(
      new ConnectError("access revoked", Code.PermissionDenied),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));

    expect(
      await screen.findByText("You do not have permission to do this."),
    ).toBeTruthy();
    expect(screen.queryByText(seededKey)).toBeNull();
    expect(screen.queryByText(refreshNotice)).toBeNull();
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Try again" }));
    expect(fixture.pageTokens).toEqual(["", "50", ""]);
    expect(await screen.findByText(seededKey)).toBeTruthy();
  });

  test("restarts the audit list from the first page after an invalid page token", async () => {
    const mock = createMockTransport();
    const { events } = await createClient(AuditService, mock).listAuditEvents({
      organizationId: MOCK_IDS.acme,
    });
    const nextPage = events.at(-1)!.auditEventId;
    const fixture = queryFixture("ListAuditEvents", nextPage, mock);
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, fixture);
    const table = await screen.findByRole("table", { name: "Audit events" });

    fixture.fail(
      new ConnectError("invalid page token", Code.InvalidArgument),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));

    await screen.findByRole("button", { name: "Start over" });
    // The same token can never succeed, so no plain retry is offered.
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(screen.getByRole("table", { name: "Audit events" })).toBe(table);

    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Start over" }));

    expect(fixture.pageTokens).toEqual(["", nextPage, ""]);
    expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
    await click(await screen.findByRole("button", { name: "Show more" }));
    expect(fixture.pageTokens).toEqual(["", nextPage, "", nextPage]);
  });

  test("restarts the personal API keys list from the first page after an invalid page token", async () => {
    const fixture = queryFixture("ListApiKeys", "50");
    renderConsole(keyPath, fixture);
    const list = await screen.findByRole("list", {
      name: "Personal API keys",
    });

    fixture.fail(
      new ConnectError("invalid page token", Code.InvalidArgument),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));

    await screen.findByRole("button", { name: "Start over" });
    // The same token can never succeed, so no plain retry is offered.
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(screen.getByRole("list", { name: "Personal API keys" })).toBe(list);

    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Start over" }));

    expect(fixture.pageTokens).toEqual(["", "50", ""]);
    expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
    expect(await screen.findByText(seededKey)).toBeTruthy();
    await click(await screen.findByRole("button", { name: "Show more" }));
    expect(fixture.pageTokens).toEqual(["", "50", "", "50"]);
  });

  test("keeps Start over after an invalid page token on focus, remount and reconnect", async () => {
    const mock = createMockTransport();
    const { events } = await createClient(AuditService, mock).listAuditEvents({
      organizationId: MOCK_IDS.acme,
    });
    const nextPage = events.at(-1)!.auditEventId;
    const fixture = queryFixture("ListAuditEvents", nextPage, mock);
    const audit = `/orgs/${MOCK_IDS.acme}/audit`;
    const queryClient = renderConsole(audit, fixture);
    const table = await screen.findByRole("table", { name: "Audit events" });
    fixture.fail(
      new ConnectError("invalid page token", Code.InvalidArgument),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));
    await screen.findByRole("button", { name: "Start over" });
    const rowCount = within(table).getAllByRole("row").length;
    expect(fixture.pageTokens).toEqual(["", nextPage]);

    // Focus and reconnect would refresh page one and clear the failure.
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
    });
    await settle();
    // Leaving and returning mounts the audit list again.
    await act(async () => {
      window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/members`);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("list", { name: "Members" });
    await act(async () => {
      window.history.pushState(null, "", audit);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("table", { name: "Audit events" });
    await settle();

    expect(fixture.pageTokens).toEqual(["", nextPage]);
    expect(screen.getByRole("button", { name: "Start over" })).toBeTruthy();
    expect(
      within(screen.getByRole("table", { name: "Audit events" })).getAllByRole(
        "row",
      ),
    ).toHaveLength(rowCount);

    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Start over" }));
    expect(fixture.pageTokens).toEqual(["", nextPage, ""]);
    expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
    expect(queryClient.isFetching()).toBe(0);
  });

  test("refreshes a stale successful audit list when the tab regains focus", async () => {
    const fixture = queryFixture("ListAuditEvents", "50");
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, fixture);
    await screen.findByRole("table", { name: "Audit events" });
    expect(fixture.pageTokens).toEqual([""]);

    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();

    expect(fixture.pageTokens).toEqual(["", ""]);
  });
});

describe("confirmation dialog requests", () => {
  const seededKey = "claude-on-laptop";
  const failure = new ConnectError(
    "Revocation failed",
    Code.FailedPrecondition,
  );

  async function openRevoke(name = seededKey) {
    const row = (await screen.findByText(new RegExp(`^${name} ·`))).closest(
      "li",
    )!;
    const prefix = within(row).getByText(/^sandrun_.*…$/).textContent;
    const action = `Revoke ${name} (${prefix})`;
    await click(within(row).getByRole("button", { name: action }));
    return screen.findByRole("alertdialog", { name: `${action}?` });
  }

  function confirmButton(dialog: HTMLElement) {
    return within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Revoke key",
    });
  }

  test("sends one request for two presses and disables confirmation until success", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const button = confirmButton(await openRevoke());
    await act(async () => {
      fireEvent.click(button);
      fireEvent.click(button);
    });
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(button.disabled).toBe(true);

    await act(async () => calls[0].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(calls).toHaveLength(1);
  });

  test("shows a current failure and lets the user retry", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const dialog = await openRevoke();
    const button = confirmButton(dialog);
    await click(button);

    await act(async () => calls[0].settle(failure));
    expect(await within(dialog).findByText("Revocation failed")).toBeTruthy();
    expect(button.disabled).toBe(false);

    await click(button);
    expect(calls).toHaveLength(2);
    expect(button.disabled).toBe(true);
    expect(within(dialog).queryByText("Revocation failed")).toBeNull();
    await act(async () => calls[1].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  test("a late success refreshes the key list and leaves the next confirmation open", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    const { apiKey } = await createClient(
      ApiKeyService,
      transport,
    ).createApiKey({
      organizationId: MOCK_IDS.acme,
      name: "deploy-bot",
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const first = await openRevoke();
    await click(confirmButton(first));
    await act(async () => fireEvent.keyDown(first, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    const second = await openRevoke("deploy-bot");

    await act(async () => calls[0].settle());
    expect(await screen.findByText(`${seededKey} · Revoked`)).toBeTruthy();
    expect(
      screen.getByRole("alertdialog", { name: /^Revoke deploy-bot \(/ }),
    ).toBe(second);
    expect(confirmButton(second).disabled).toBe(false);
    await click(confirmButton(second));
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({ apiKeyId: MOCK_IDS.apiKey }),
      expect.objectContaining({ apiKeyId: apiKey!.apiKeyId }),
    ]);
    await act(async () => calls[1].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  test("keeps a reopened API key revocation disabled while the same key is pending", async () => {
    const now = Date.now();
    const organizationId = MOCK_IDS.northwind;
    const mock = createMockTransport({
      apiKeyFixtures: [
        {
          organizationId,
          userId: MOCK_USER,
          apiKeyId: "0193b000-0000-7000-8000-0000000000a1",
          name: "active-key",
          displayPrefix: "sandrun_act1",
          state: ApiKeyState.ACTIVE,
          createdAt: timestampFromMs(now - 60_000),
          expiresAt: timestampFromMs(now + 86_400_000),
        },
        {
          organizationId,
          userId: MOCK_USER,
          apiKeyId: "0193b000-0000-7000-8000-0000000000a2",
          name: "expired-key",
          displayPrefix: "sandrun_exp1",
          state: ApiKeyState.EXPIRED,
          createdAt: timestampFromMs(now - 120_000),
          expiresAt: timestampFromMs(now - 60_000),
        },
        {
          organizationId,
          userId: MOCK_USER,
          apiKeyId: "0193b000-0000-7000-8000-0000000000a3",
          name: "revoked-key",
          displayPrefix: "sandrun_rev1",
          state: ApiKeyState.REVOKED,
          createdAt: timestampFromMs(now - 180_000),
          expiresAt: timestampFromMs(now + 86_400_000),
        },
      ],
    });
    const { transport, calls } = gatedTransport("RevokeApiKey", mock);
    renderConsole(`/orgs/${organizationId}/api-keys`, { transport });
    expect(await screen.findByText("active-key · Active")).toBeTruthy();
    expect(screen.getByText("expired-key · Expired")).toBeTruthy();
    expect(screen.getByText("revoked-key · Revoked")).toBeTruthy();

    const action = "Revoke active-key (sandrun_act1…)";
    await click(screen.getByRole("button", { name: action }));
    const first = await screen.findByRole("alertdialog", {
      name: `${action}?`,
    });
    await click(confirmButton(first));
    expect(calls).toHaveLength(1);

    await act(async () => fireEvent.keyDown(first, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await click(screen.getByRole("button", { name: action }));
    const reopened = await screen.findByRole("alertdialog", {
      name: `${action}?`,
    });
    const confirm = confirmButton(reopened);
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    expect(calls).toHaveLength(1);

    await act(async () => calls[0].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(await screen.findByText("active-key · Revoked")).toBeTruthy();
    expect(screen.queryByRole("button", { name: action })).toBeNull();
    expect(calls).toHaveLength(1);
  });

  test("a late failure stays hidden after Cancel and reopening the same target", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const first = await openRevoke();
    await click(confirmButton(first));
    await click(within(first).getByRole("button", { name: "Cancel" }));
    const second = await openRevoke();

    await act(async () => calls[0].settle(failure));
    await settle();
    expect(within(second).queryByText("Revocation failed")).toBeNull();
    expect(confirmButton(second).disabled).toBe(false);
  });

  const organizationActions = [
    {
      organizationId: MOCK_IDS.northwind,
      path: `/orgs/${MOCK_IDS.northwind}/members`,
      label: "Leave organization",
      method: "RemoveMember",
      name: "Northwind Labs",
    },
    {
      organizationId: MOCK_IDS.acme,
      path: `/orgs/${MOCK_IDS.acme}/settings`,
      label: "Delete organization",
      method: "DeleteOrganization",
      name: "Acme Robotics",
    },
  ];

  async function submitOrganizationAction(label: string) {
    await click(await screen.findByRole("button", { name: label }));
    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: label }));
    return dialog;
  }

  test.each(organizationActions)(
    "goes home before the list refresh finishes after $label",
    async ({ path, label, method, name }) => {
      const { transport, calls } = gatedTransport(method);
      let releaseList!: () => void;
      const listRefresh = new Promise<void>((resolve) => {
        releaseList = resolve;
      });
      const onListRefresh = rs.fn();
      let holdList = false;
      const heldTransport: Transport = {
        ...transport,
        async unary(method, ...args) {
          if (method.name === "ListOrganizations" && holdList) {
            onListRefresh();
            await listRefresh;
          }
          return transport.unary(method, ...args);
        },
      };
      const client = renderConsole(path, {
        transport: heldTransport,
        staleTime: Infinity,
      });
      const reset = rs.spyOn(client, "resetQueries");
      await screen.findByRole("combobox", { name: "Organization" });
      await submitOrganizationAction(label);

      try {
        holdList = true;
        await act(async () => calls[0].settle());
        await waitFor(() => expect(onListRefresh).toHaveBeenCalled());
        expect(window.location.pathname).toBe("/");
        if (method === "RemoveMember") expect(reset).toHaveBeenCalledTimes(3);
      } finally {
        await act(async () => releaseList());
      }

      const list = await screen.findByRole("list", {
        name: "Your organizations",
      });
      await waitFor(() =>
        expect(
          within(list).queryByRole("link", { name: new RegExp(name) }),
        ).toBeNull(),
      );
      expect(
        screen.queryByText(
          "This item was not found, or you no longer have access to it.",
        ),
      ).toBeNull();
    },
  );

  test.each(organizationActions)(
    "a dismissed $label confirmation refreshes the data without taking the user home",
    async ({ organizationId, path, label, method }) => {
      const { transport, calls } = gatedTransport(method);
      const listReads = rs.fn();
      const observedTransport: Transport = {
        ...transport,
        unary(method, ...args) {
          if (method.name === "ListOrganizations") listReads();
          return transport.unary(method, ...args);
        },
      };
      renderConsole(path, {
        transport: observedTransport,
        staleTime: Infinity,
      });
      await screen.findByRole("combobox", { name: "Organization" });
      const dialog = await submitOrganizationAction(label);
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      await click(screen.getByRole("link", { name: "Requests" }));
      const requestsPath = `/orgs/${organizationId}/requests`;
      const historyLength = window.history.length;
      expect(window.location.pathname).toBe(requestsPath);
      expect(listReads).toHaveBeenCalledTimes(1);

      await act(async () => calls[0].settle());
      await screen.findByText(
        "This item was not found, or you no longer have access to it.",
      );
      expect(listReads).toHaveBeenCalledTimes(2);
      expect(window.location.pathname).toBe(requestsPath);
      expect(window.history.length).toBe(historyLength);
    },
  );

  test.each(organizationActions)(
    "keeps the current route and shows the $label error in the dialog",
    async ({ path, label, method }) => {
      const { transport, calls } = gatedTransport(method);
      renderConsole(path, { transport });
      const dialog = await submitOrganizationAction(label);

      await act(async () =>
        calls[0].settle(
          new ConnectError(
            "Organization action failed",
            Code.FailedPrecondition,
          ),
        ),
      );
      expect(
        await within(dialog).findByText("Organization action failed"),
      ).toBeTruthy();
      expect(window.location.pathname).toBe(path);
    },
  );
});
