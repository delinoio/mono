// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, test, beforeEach, afterEach } from "@rstest/core";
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
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import type { DescMethodUnary } from "@bufbuild/protobuf";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { AuditAction, AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  GuestOs,
  Role,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  type GetOrganizationResponse,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import {
  type CreateRunnerProfileRequest,
  type ListRunnerProfilesRequest,
  type ListRunnerProfilesResponse,
  RunnerProfileService,
  type UpdateRunnerProfileRequest,
  UpdateRunnerProfileRequestSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type ListRequestsRequest,
  type ListRunnersRequest,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { completeListFixture } from "../e2e/complete-list-fixture.ts";
import { MAX_PAGE_SIZE, PAGE_SIZE } from "./api.ts";
import { loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { refreshRunnerProfiles } from "./runner-profiles.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  type I18nState,
  renderConsole,
  settle,
  click,
  type,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

function profileRoleTransport({
  role,
  profiles,
}: {
  role: Role;
  profiles: "dev-session" | "empty" | "windows-github";
}): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name === OrganizationService.method.getOrganization.name) {
        const message = response.message as GetOrganizationResponse;
        if (message.organization) {
          message.organization = { ...message.organization, callerRole: role };
        }
      }
      if (method.name === RunnerProfileService.method.listRunnerProfiles.name) {
        const message = response.message as ListRunnerProfilesResponse;
        message.profiles =
          profiles === "empty"
            ? []
            : message.profiles
                .filter((profile) =>
                  profiles === "windows-github"
                    ? profile.runnerProfileId === MOCK_IDS.devProfile
                    : profile.runnerProfileId === MOCK_IDS.linuxDevProfile,
                )
                .map((profile) =>
                  profiles === "windows-github"
                    ? { ...profile, workloadKind: WorkloadKind.GITHUB_JOB }
                    : profile,
                );
      }
      return response;
    },
  };
}

describe("runner profiles", () => {
  test("clears all work list variants only for the organization and transport that deleted the profile", async () => {
    const transport = createMockTransport();
    const otherTransport = createMockTransport();
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport,
      staleTime: 10_000,
    });
    const methods: readonly DescMethodUnary[] = [
      WorkService.method.listRequests,
      WorkService.method.listRunners,
      DevSessionService.method.listDevSessions,
    ];
    const clearedKeys = methods.flatMap((schema) =>
      [false, true].map((includeEnded) =>
        createConnectQueryKey({
          schema,
          transport,
          cardinality: "infinite",
          input: {
            organizationId: MOCK_IDS.acme,
            includeEnded,
            pageSize: PAGE_SIZE,
            pageToken: "",
          },
        }),
      ),
    );
    const retainedKeys = methods.flatMap((schema) => [
      createConnectQueryKey({
        schema,
        transport,
        cardinality: "infinite",
        input: { organizationId: MOCK_IDS.northwind, pageSize: PAGE_SIZE },
      }),
      createConnectQueryKey({
        schema,
        transport: otherTransport,
        cardinality: "infinite",
        input: { organizationId: MOCK_IDS.acme, pageSize: PAGE_SIZE },
      }),
    ]);
    const page = { $typeName: "fixture.Page" };
    const cached = { pages: [page, page], pageParams: ["", "next-page"] };
    for (const key of [...clearedKeys, ...retainedKeys]) {
      queryClient.setQueryData(key, cached);
    }
    const profile = (await screen.findByText(/^linux-build · /)).closest("li")!;
    await click(
      within(profile).getByRole("button", { name: "Delete linux-build" }),
    );
    const dialog = screen.getByRole("alertdialog", {
      name: "Delete linux-build?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete profile" }));
    await waitFor(() =>
      expect(screen.queryByText(/^linux-build · /)).toBeNull(),
    );

    for (const key of clearedKeys) {
      expect(queryClient.getQueryData(key)).toBeUndefined();
    }
    for (const key of retainedKeys) {
      expect(queryClient.getQueryData(key)).toBe(cached);
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
  });

  test("refreshes cached Dev Sessions lists of the organization after renaming a profile", async () => {
    const transport = createMockTransport();
    const otherTransport = createMockTransport();
    const organizationId = MOCK_IDS.acme;
    // An infinite freshness window keeps every revisited list cached unless the
    // rename invalidates it.
    const queryClient = renderConsole(`/orgs/${organizationId}/dev-sessions`, {
      transport,
      staleTime: Infinity,
    });
    const showEnded = () =>
      screen.getByRole("checkbox", { name: "Show ended dev sessions" });
    const sessionRow = async (label: string) =>
      within(await screen.findByRole("row", { name: new RegExp(label) }));
    // A revisited list renders its cached rows until the refetch settles.
    const profileCell = (label: string, profile: string) =>
      waitFor(async () =>
        expect(
          (await sessionRow(label)).getByRole("cell", { name: profile }),
        ).toBeTruthy(),
      );

    // Load the default list and the list that includes ended sessions.
    await profileCell("msvc build", "windows-dev");
    await click(showEnded());
    await profileCell("compiler check", "windows-dev");
    await click(showEnded());
    await profileCell("msvc build", "windows-dev");

    const schema = DevSessionService.method.listDevSessions;
    const input = { pageSize: PAGE_SIZE, pageToken: "" };
    const retainedData = {
      pages: [create(schema.output)],
      pageParams: [""],
    };
    const retainedKeys = [
      createConnectQueryKey({
        schema,
        transport,
        cardinality: "infinite",
        input: { ...input, organizationId: MOCK_IDS.northwind },
      }),
      createConnectQueryKey({
        schema,
        transport: otherTransport,
        cardinality: "infinite",
        input: { ...input, organizationId },
      }),
    ];
    for (const key of retainedKeys) queryClient.setQueryData(key, retainedData);

    await click(screen.getByRole("link", { name: "Runner profiles" }));
    const dialog = await editProfile("windows-dev");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "windows-dev-renamed",
    );
    // The seeded profile is a legacy Windows profile: the API rejects any save
    // that keeps the Windows guest, so move it to Linux with a Linux path and
    // a source for Linux.
    await selectProfileOption(dialog, "Guest OS", "Linux");
    await type(
      within(dialog).getByRole("textbox", { name: "Workspace path" }),
      "/work",
    );
    await selectProfileOption(
      dialog,
      "Source",
      "OwnSand base image of the guest OS",
    );
    await click(within(dialog).getByRole("button", { name: "Save changes" }));
    await screen.findByText(/^windows-dev-renamed · /);

    for (const key of retainedKeys) {
      expect(queryClient.getQueryData(key)).toBe(retainedData);
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
    await click(screen.getByRole("link", { name: "Dev sessions" }));
    await profileCell("msvc build", "windows-dev-renamed");
    await click(showEnded());
    await profileCell("compiler check", "windows-dev-renamed");
    await profileCell("msvc build", "windows-dev-renamed");
  });

  async function selectProfileOption(
    form: HTMLElement,
    name: string,
    option: string,
  ) {
    await click(within(form).getByRole("combobox", { name }));
    await click(await screen.findByRole("option", { name: option }));
  }

  async function editProfile(name: string) {
    const row = (await screen.findByText(new RegExp(`^${name} · `))).closest(
      "li",
    )!;
    await click(within(row).getByRole("button", { name: `Edit ${name}` }));
    return screen.getByRole("dialog", { name: `Edit ${name}` });
  }

  test("translates visible profile errors when the language changes", async () => {
    const initial = await loadInitialLanguage(["en-US"]);
    let i18n: I18nState | undefined;
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      i18n: { initial, onState: (state) => (i18n = state) },
    });
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const form = within(
      await screen.findByRole("dialog", { name: "Create a runner profile" }),
    );
    await type(form.getByRole("textbox", { name: "vCPUs" }), "2000");
    await click(form.getByRole("button", { name: "Create profile" }));
    // One error with an example value and one with a limit.
    expect(
      form.getByText(
        "Use 1 to 40 lowercase letters (a–z), digits and single hyphens. The name must start and end with a letter or digit, for example linux-build.",
      ),
    ).toBeTruthy();
    expect(
      form.getByText("Enter a whole number of vCPUs from 1 to 1,024."),
    ).toBeTruthy();

    await act(async () => {
      await i18n!.setLanguage("ko");
    });
    await settle();

    // The dialog stays open with its draft and shows the Korean errors.
    const korean = within(
      await screen.findByRole("dialog", { name: "러너 프로필 만들기" }),
    );
    expect(
      korean.getByText(
        "소문자(a~z), 숫자, 연속되지 않는 하이픈으로 1~40자를 입력하세요. 첫 글자와 마지막 글자는 소문자 또는 숫자여야 합니다. 예: linux-build",
      ),
    ).toBeTruthy();
    expect(
      korean.getByText("vCPU 개수를 1~1,024 사이의 정수로 입력하세요."),
    ).toBeTruthy();
    expect(
      (korean.getByRole("textbox", { name: "vCPU 수" }) as HTMLInputElement)
        .value,
    ).toBe("2000");
    expect(
      screen.queryByText("Enter a whole number of vCPUs from 1 to 1,024."),
    ).toBeNull();
  });

  test("offers only Linux and macOS and explains why Windows is missing", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    expect(
      form.getByText(
        "Windows is not available yet because Windows guests cannot use the outbound networking that SandRun requires.",
      ),
    ).toBeTruthy();
    await click(form.getByRole("combobox", { name: "Guest OS" }));
    expect(
      screen
        .getAllByRole("option", { name: /^(Linux|macOS|Windows)$/ })
        .map((option) => option.textContent),
    ).toEqual(["Linux", "macOS"]);
  });

  test("keeps a legacy Windows profile editable and deletable", async () => {
    const mock = createMockTransport();
    const updated: UpdateRunnerProfileRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          const request = create(method.input, input);
          if (isMessage(request, UpdateRunnerProfileRequestSchema)) {
            updated.push(request);
          }
          return mock.unary(method, signal, timeout, header, input, context);
        },
      },
    });
    const row = (await screen.findByText(/^windows-dev · /)).closest("li")!;
    expect(
      within(row).getByText(
        "Windows runner profiles are not supported yet, so this profile cannot run work. Edit it to use Linux or macOS, or delete it.",
      ),
    ).toBeTruthy();
    await click(within(row).getByRole("button", { name: "Edit windows-dev" }));
    const dialog = screen.getByRole("dialog", { name: "Edit windows-dev" });
    const form = within(dialog);
    // The dialog does not offer Windows, so the saved guest OS shows no choice.
    expect(
      form.getByRole("combobox", { name: "Guest OS" }).textContent,
    ).toContain("Select a guest OS");

    await click(form.getByRole("button", { name: "Save changes" }));
    expect(
      form.getByText(
        "Windows runner profiles are not supported yet. Select Linux or macOS.",
      ),
    ).toBeTruthy();
    expect(updated).toHaveLength(0);

    await selectProfileOption(dialog, "Guest OS", "macOS");
    await type(form.getByRole("textbox", { name: "Workspace path" }), "/work");
    await selectProfileOption(
      dialog,
      "Source",
      "OwnSand base image of the guest OS",
    );
    await click(form.getByRole("button", { name: "Save changes" }));
    await screen.findByText(/^windows-dev · Dev session · macOS/);
    expect(updated).toHaveLength(1);
    expect(updated[0]?.profile?.guestOs).toBe(GuestOs.MACOS);
    expect(updated[0]?.updateMask?.paths).toEqual(
      expect.arrayContaining(["guest_os", "workspace_path", "base_image"]),
    );

    const repaired = (await screen.findByText(/^windows-dev · /)).closest(
      "li",
    )!;
    await click(
      within(repaired).getByRole("button", { name: "Delete windows-dev" }),
    );
    await click(
      within(
        screen.getByRole("alertdialog", { name: "Delete windows-dev?" }),
      ).getByRole("button", { name: "Delete profile" }),
    );
    await waitFor(() =>
      expect(screen.queryByText(/^windows-dev · /)).toBeNull(),
    );
  });

  test("deletes a legacy Windows profile without editing it", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const row = (await screen.findByText(/^windows-dev · /)).closest("li")!;
    await click(
      within(row).getByRole("button", { name: "Delete windows-dev" }),
    );
    await click(
      within(
        screen.getByRole("alertdialog", { name: "Delete windows-dev?" }),
      ).getByRole("button", { name: "Delete profile" }),
    );
    await waitFor(() =>
      expect(screen.queryByText(/^windows-dev · /)).toBeNull(),
    );
  });

  test("rejects duration drafts that only round to the saved values", async () => {
    const mock = createMockTransport();
    let saves = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          saves += 1;
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });
    const label = await screen.findByLabelText("runs-on label of linux-build");
    await click(
      within(label.closest("li")!).getByRole("button", {
        name: "Edit linux-build",
      }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const submit = form.getByRole("button", { name: "Save changes" });
    const name = form.getByRole("textbox", { name: "Name" });

    for (const nextName of ["linux-build", "renamed-build"]) {
      await type(name, nextName);
      for (const field of [
        "Idle TTL (minutes)",
        "Maximum TTL (hours)",
        "Maximum queue wait (minutes)",
      ]) {
        const input = form.getByLabelText<HTMLInputElement>(field);
        const saved = input.value;
        const draft = `${saved}${saved.includes(".") ? "" : "."}00000000000000000001`;
        expect(Number(draft)).toBe(Number(saved));

        await type(input, draft);
        await click(submit);

        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(
          form.getByText("Enter a duration in whole milliseconds."),
        ).toBeTruthy();
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toBe(0);
        await type(input, saved);
      }
    }
  });

  test.each(["create", "edit"] as const)(
    "keeps the %s dialog open without sending a request for invalid resources",
    async (mode) => {
      const mock = createMockTransport();
      const saves: {
        method: string;
        request: CreateRunnerProfileRequest | UpdateRunnerProfileRequest;
      }[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push({
              method: method.name,
              request: args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            });
          }
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const label = await screen.findByLabelText(
          "runs-on label of linux-build",
        );
        const profile = label.closest("li")!;
        await click(
          within(profile).getByRole("button", { name: "Edit linux-build" }),
        );
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(form.getByRole("textbox", { name: "Name" }), "bounds-test");
      }
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      const resources = [
        [
          "vCPUs",
          "1.5",
          "3000000000",
          "1024",
          "Enter at least 1 vCPU.",
          "Enter a whole number of vCPUs from 1 to 1,024.",
        ],
        [
          "Memory (MiB)",
          "4096.5",
          "10000000000000000000",
          "16777216",
          "Enter the memory in MiB.",
          "Enter a whole number of MiB from 1 to 16,777,216.",
        ],
        [
          "Disk (GiB)",
          "32.5",
          "1048577",
          "1048576",
          "Enter the disk size in GiB.",
          "Enter a whole number of GiB from 1 to 1,048,576.",
        ],
      ] as const;
      for (const [
        label,
        fraction,
        oversized,
        maximum,
        missingError,
        rangeError,
      ] of resources) {
        const input = form.getByLabelText<HTMLInputElement>(label);
        for (const [draft, message] of [
          ["0", missingError],
          [fraction, rangeError],
          ["", missingError],
          [oversized, rangeError],
        ] as const) {
          await type(input, draft);
          fireEvent.blur(input);
          await click(submit);

          expect(input.value).toBe(draft);
          expect(input.getAttribute("aria-invalid")).toBe("true");
          expect(form.getByText(message)).toBeTruthy();
          expect(screen.getByRole("dialog")).toBe(dialog);
          expect(saves).toHaveLength(0);
        }
        await type(input, creating ? maximum : "1");
      }
      await click(submit);

      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]).toMatchObject({
        method: creating ? "CreateRunnerProfile" : "UpdateRunnerProfile",
        request: {
          profile: {
            resources: creating
              ? { vcpuCount: 1024, memoryMib: 16777216n, diskGib: 1048576n }
              : { vcpuCount: 1, memoryMib: 1n, diskGib: 1n },
          },
          ...(!creating && {
            updateMask: {
              paths: [
                "resources.vcpu_count",
                "resources.memory_mib",
                "resources.disk_gib",
              ],
            },
          }),
        },
      });
    },
  );

  test.each(["create", "edit"] as const)(
    "validates profile durations as exact decimals in the %s dialog",
    async (mode) => {
      const mock = createMockTransport();
      const saves: {
        method: string;
        request: CreateRunnerProfileRequest | UpdateRunnerProfileRequest;
      }[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push({
              method: method.name,
              request: args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            });
          }
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const label = await screen.findByLabelText(
          "runs-on label of linux-build",
        );
        const profile = label.closest("li")!;
        await click(
          within(profile).getByRole("button", { name: "Edit linux-build" }),
        );
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(
          form.getByRole("textbox", { name: "Name" }),
          "duration-test",
        );
      }
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      // The exponents -1000 and -1001 are on either side of the exponent
      // cutoff that the draft parser once used to skip the exactness check.
      const fractions = [
        "1.0010000000000001",
        "1.00000000000000000001",
        "1.5e-1000",
        "1.5e-1001",
      ] as const;
      for (const label of [
        "Idle TTL (minutes)",
        "Maximum TTL (hours)",
        "Maximum queue wait (minutes)",
      ]) {
        const input = form.getByLabelText<HTMLInputElement>(label);
        for (const draft of fractions) {
          await type(input, draft);
          fireEvent.blur(input);
          await click(submit);

          expect(input.value).toBe(draft);
          expect(input.getAttribute("aria-invalid")).toBe("true");
          expect(
            form.getByText("Enter a duration in whole milliseconds."),
          ).toBeTruthy();
          expect(screen.getByRole("dialog")).toBe(dialog);
          expect(saves).toHaveLength(0);
        }
        await type(input, "1");
      }
      await type(form.getByLabelText("Maximum TTL (hours)"), "2");
      await type(form.getByLabelText("Idle TTL (minutes)"), "1001e-3");
      await type(form.getByLabelText("Maximum queue wait (minutes)"), "1.001");
      if (creating) {
        for (const [label, value] of [
          ["vCPUs", "1"],
          ["Memory (MiB)", "1"],
          ["Disk (GiB)", "1"],
        ] as const) {
          await type(form.getByLabelText(label), value);
        }
      }
      await click(submit);

      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]!.request.profile).toMatchObject({
        idleTtl: { seconds: 60n, nanos: 60_000_000 },
        maxTtl: { seconds: 7200n },
        maxQueueWait: { seconds: 60n, nanos: 60_000_000 },
      });
    },
  );

  test("keeps the idle TTL comparison error until the draft is within the maximum", async () => {
    const mock = createMockTransport();
    const updates: UpdateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          updates.push(args[3] as UpdateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });
    const label = await screen.findByLabelText("runs-on label of linux-build");
    await click(
      within(label.closest("li")!).getByRole("button", {
        name: "Edit linux-build",
      }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const idleTtl = form.getByLabelText<HTMLInputElement>("Idle TTL (minutes)");
    const maxTtl = form.getByLabelText<HTMLInputElement>("Maximum TTL (hours)");

    await type(maxTtl, "1");
    await type(idleTtl, "100");
    await click(form.getByRole("button", { name: "Save changes" }));
    expect(
      form.getByText("The idle TTL must not be longer than the maximum TTL."),
    ).toBeTruthy();
    expect(updates).toHaveLength(0);

    await type(idleTtl, "61");
    expect(
      form.getByText("The idle TTL must not be longer than the maximum TTL."),
    ).toBeTruthy();
    await type(idleTtl, "60");
    expect(
      form.queryByText("The idle TTL must not be longer than the maximum TTL."),
    ).toBeNull();
  });

  test("updates the idle TTL explanation when a dev session maximum TTL is added or removed", async () => {
    const mock = createMockTransport();
    const updates: UpdateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          updates.push(args[3] as UpdateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });
    const item = (
      await screen.findByText("linux-check · Dev session · Linux")
    ).closest("li")!;
    await click(within(item).getByRole("button", { name: "Edit linux-check" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-check",
    });
    const form = within(dialog);
    const idleTtl = form.getByLabelText<HTMLInputElement>("Idle TTL (minutes)");
    const maxTtl = form.getByLabelText<HTMLInputElement>("Maximum TTL (hours)");
    const submit = form.getByRole("button", { name: "Save changes" });
    const withMax = "The idle TTL must not be longer than the maximum TTL.";
    const withoutMax =
      "Without a maximum TTL, the idle TTL cannot exceed 7 days (10,080 minutes).";

    await type(idleTtl, "10081");
    await type(maxTtl, "");
    await click(submit);
    expect(form.getByText(withoutMax)).toBeTruthy();
    expect(form.queryByText(withMax)).toBeNull();
    expect(idleTtl.getAttribute("aria-invalid")).toBe("true");
    expect(updates).toHaveLength(0);

    // Adding a maximum TTL switches the explanation without another save.
    await type(maxTtl, "1");
    fireEvent.blur(maxTtl);
    expect(form.getByText(withMax)).toBeTruthy();
    expect(form.queryByText(withoutMax)).toBeNull();
    expect(idleTtl.getAttribute("aria-invalid")).toBe("true");
    await click(submit);
    expect(form.getByText(withMax)).toBeTruthy();
    expect(updates).toHaveLength(0);

    // Removing the maximum TTL switches back to the 7-day explanation.
    await type(maxTtl, "");
    fireEvent.blur(maxTtl);
    expect(form.getByText(withoutMax)).toBeTruthy();
    expect(form.queryByText(withMax)).toBeNull();
    expect(idleTtl.getAttribute("aria-invalid")).toBe("true");
    await click(submit);
    expect(form.getByText(withoutMax)).toBeTruthy();
    expect(updates).toHaveLength(0);

    // The idle TTL is valid at the 7-day bound without a maximum.
    await type(idleTtl, "10080");
    expect(form.queryByText(withoutMax)).toBeNull();
    expect(idleTtl.getAttribute("aria-invalid")).not.toBe("true");
    await click(submit);
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(updates).toHaveLength(1);
    expect(updates[0]!.profile?.idleTtl).toEqual(
      durationFromMs(10080 * 60_000),
    );
    expect(updates[0]!.profile?.maxTtl).toBeUndefined();
    expect(updates[0]!.updateMask?.paths).toEqual(["idle_ttl", "max_ttl"]);
  });

  test.each([
    ["create", 10],
    ["create", 4],
    ["edit", 0],
    ["edit", 4],
  ] as const)(
    "blocks invalid warm counts on %s and saves the corrected count %i",
    async (mode, corrected) => {
      const mock = createMockTransport();
      const saves: (CreateRunnerProfileRequest | UpdateRunnerProfileRequest)[] =
        [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push(
              args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            );
          }
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const row = (
          await screen.findByLabelText("runs-on label of linux-build")
        ).closest("li")!;
        await click(
          within(row).getByRole("button", { name: "Edit linux-build" }),
        );
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(form.getByLabelText("Name"), "warm-count-check");
      }
      const warmCount = form.getByLabelText<HTMLInputElement>("Warm count");
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });

      for (const [draft, message] of [
        ["1.5", "Enter a whole number for the warm count."],
        ["11", "Enter a warm count from 0 to 10."],
        ["", "Enter a warm count from 0 to 10."],
      ]) {
        await type(warmCount, draft);
        await act(async () => fireEvent.blur(warmCount));
        await click(submit);

        expect(warmCount.value).toBe(draft);
        expect(warmCount.getAttribute("aria-invalid")).toBe("true");
        const error = form.getByText(message);
        expect(error.id).not.toBe("");
        expect(
          warmCount.getAttribute("aria-describedby")?.split(" "),
        ).toContain(error.id);
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toHaveLength(0);
      }

      await type(warmCount, String(corrected));
      await click(submit);

      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]).toMatchObject({
        profile: { warmCount: corrected },
        ...(!creating && { updateMask: { paths: ["warm_count"] } }),
      });
    },
  );

  test("clears the warm count bounds error when the draft returns to the stored value", async () => {
    const mock = createMockTransport();
    const saves: CreateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.createRunnerProfile.name
        ) {
          saves.push(args[3] as CreateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    await type(form.getByLabelText("Name"), "warm-count-restored");
    const warmCount = form.getByLabelText<HTMLInputElement>("Warm count");
    const submit = form.getByRole("button", { name: "Create profile" });
    expect(warmCount.value).toBe("0");

    await type(warmCount, "11");
    await act(async () => fireEvent.blur(warmCount));
    await click(submit);

    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(warmCount.getAttribute("aria-invalid")).toBe("true");
    expect(form.getByText("Enter a warm count from 0 to 10.")).toBeTruthy();
    expect(saves).toHaveLength(0);

    // 0 is already the stored value, so the SDK reports no value change.
    await type(warmCount, "0");
    expect(warmCount.value).toBe("0");
    expect(warmCount.getAttribute("aria-invalid")).not.toBe("true");
    expect(form.queryByText("Enter a warm count from 0 to 10.")).toBeNull();

    await click(submit);
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(saves).toHaveLength(1);
    expect(saves[0]).toMatchObject({ profile: { warmCount: 0 } });
  });

  test("clears the fractional warm count error when an out-of-range draft replaces the fraction", async () => {
    const mock = createMockTransport();
    const saves: CreateRunnerProfileRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.createRunnerProfile.name
        ) {
          saves.push(args[3] as CreateRunnerProfileRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    await type(form.getByLabelText("Name"), "warm-count-fraction");
    const warmCount = form.getByLabelText<HTMLInputElement>("Warm count");
    const submit = form.getByRole("button", { name: "Create profile" });

    await type(warmCount, "1.5");
    await click(submit);
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(warmCount.getAttribute("aria-invalid")).toBe("true");
    expect(
      form.getByText("Enter a whole number for the warm count."),
    ).toBeTruthy();
    expect(saves).toHaveLength(0);

    await type(warmCount, "13");
    expect(warmCount.value).toBe("13");
    expect(warmCount.getAttribute("aria-invalid")).not.toBe("true");
    expect(
      form.queryByText("Enter a whole number for the warm count."),
    ).toBeNull();

    await click(submit);
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(warmCount.getAttribute("aria-invalid")).toBe("true");
    const rangeError = form.getByText("Enter a warm count from 0 to 10.");
    expect(warmCount.getAttribute("aria-describedby")?.split(" ")).toContain(
      rangeError.id,
    );
    expect(saves).toHaveLength(0);
  });

  test("shows a subsecond maximum queue wait in the profile row", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.map((profile) =>
            profile.runnerProfileId === MOCK_IDS.linuxProfile
              ? { ...profile, maxQueueWait: durationFromMs(300) }
              : profile,
          );
        }
        return response;
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    const row = (
      await screen.findByText("linux-build · GitHub job · Linux")
    ).closest("li")!;
    expect(row.textContent).toContain("queue wait at most 300 ms");
  });

  test.each([
    [
      "en-US",
      90_000,
      "linux-build · GitHub job · Linux",
      "queue wait at most 1 min 30 s",
    ],
    ["fr-FR", 1500, null, "1,5 s"],
  ] as const)(
    "shows the exact maximum queue wait in the profile row for %s",
    async (locale, waitMs, rowName, expected) => {
      const mock = createMockTransport();
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          const response = await mock.unary(method, ...args);
          if (
            method.name === RunnerProfileService.method.listRunnerProfiles.name
          ) {
            const message = response.message as ListRunnerProfilesResponse;
            message.profiles = message.profiles.map((profile) =>
              profile.runnerProfileId === MOCK_IDS.linuxProfile
                ? { ...profile, maxQueueWait: durationFromMs(waitMs) }
                : profile,
            );
          }
          return response;
        },
      };
      // loadInitialLanguage sets the document language. Later tests that type
      // decimal values expect the default one.
      const documentLang = document.documentElement.lang;
      const initial = await loadInitialLanguage([locale]);
      try {
        renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
          transport,
          i18n: { initial, onState: () => {} },
        });

        const row = (
          await screen.findByText(
            rowName ?? "linux-build · Tâche GitHub · Linux",
          )
        ).closest("li")!;
        expect(row.textContent).toContain(expected);
      } finally {
        document.documentElement.lang = documentLang;
      }
    },
  );

  test("shows finite idle and maximum lifetimes on dev session profiles for members", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name === OrganizationService.method.getOrganization.name) {
          const message = response.message as GetOrganizationResponse;
          if (message.organization) {
            message.organization = {
              ...message.organization,
              callerRole: Role.MEMBER,
            };
          }
        }
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.map((profile) => {
            if (profile.runnerProfileId === MOCK_IDS.linuxDevProfile) {
              return {
                ...profile,
                idleTtl: durationFromMs(2_000),
                maxTtl: durationFromMs(4_000),
              };
            }
            if (profile.runnerProfileId === MOCK_IDS.devProfile) {
              return {
                ...profile,
                idleTtl: durationFromMs(50_000),
                maxTtl: durationFromMs(3_600_000),
              };
            }
            return profile;
          });
        }
        return response;
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    const short = (
      await screen.findByText("linux-check · Dev session · Linux")
    ).closest("li")!;
    expect(
      within(short).queryByRole("button", { name: "Edit linux-check" }),
    ).toBeNull();
    expect(short.textContent).toContain("idle lifetime 2 s");
    expect(short.textContent).toContain("maximum lifetime 4 s");

    const long = screen
      .getByText("windows-dev · Dev session · Windows")
      .closest("li")!;
    expect(
      within(long).queryByRole("button", { name: "Edit windows-dev" }),
    ).toBeNull();
    expect(long.textContent).toContain("idle lifetime 50 s");
    expect(long.textContent).toContain("maximum lifetime 1 h");
  });

  test("guides a member with no matching profiles to change the workload or ask an admin", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: profileRoleTransport({
        role: Role.MEMBER,
        profiles: "dev-session",
      }),
    });
    await screen.findByText("linux-check · Dev session · Linux");
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();

    await click(screen.getByRole("radio", { name: "GitHub job" }));

    expect(await screen.findByText("No matching runner profiles")).toBeTruthy();
    expect(
      screen.getByText(
        "Choose another workload kind or ask an admin to create a new runner profile.",
      ),
    ).toBeTruthy();
    expect(
      screen.queryByText(
        "Choose another workload kind or create a new runner profile.",
      ),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();

    await click(screen.getByRole("radio", { name: "Dev session" }));
    expect(
      await screen.findByText("linux-check · Dev session · Linux"),
    ).toBeTruthy();
  });

  test("directs a member with only a legacy Windows profile to an admin through the workload filter", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: profileRoleTransport({
        role: Role.MEMBER,
        profiles: "windows-github",
      }),
    });
    const row = (
      await screen.findByText(/^windows-dev · GitHub job · Windows/)
    ).closest("li")!;
    expect(
      within(row).getByText(
        "Windows runner profiles are not supported yet, so this profile cannot run work. Ask an admin to edit it to use Linux or macOS.",
      ),
    ).toBeTruthy();
    expect(
      within(row).queryByText(
        "Windows runner profiles are not supported yet, so this profile cannot run work. Edit it to use Linux or macOS, or delete it.",
      ),
    ).toBeNull();
    expect(
      within(row).queryByRole("button", { name: "Edit windows-dev" }),
    ).toBeNull();
    expect(
      within(row).queryByRole("button", { name: "Delete windows-dev" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();

    await click(screen.getByRole("radio", { name: "Dev session" }));
    expect(await screen.findByText("No matching runner profiles")).toBeTruthy();
    expect(
      screen.getByText(
        "Choose another workload kind or ask an admin to create a new runner profile.",
      ),
    ).toBeTruthy();

    await click(screen.getByRole("radio", { name: "All" }));
    const restored = (
      await screen.findByText(/^windows-dev · GitHub job · Windows/)
    ).closest("li")!;
    expect(
      within(restored).getByText(
        "Windows runner profiles are not supported yet, so this profile cannot run work. Ask an admin to edit it to use Linux or macOS.",
      ),
    ).toBeTruthy();
  });

  test("asks a member with an empty profile list to contact an admin", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: profileRoleTransport({ role: Role.MEMBER, profiles: "empty" }),
    });

    expect(await screen.findByText("No runner profiles")).toBeTruthy();
    expect(
      await screen.findByText("Ask an admin to create a runner profile."),
    ).toBeTruthy();
    expect(
      screen.queryByText(
        "Choose another workload kind or ask an admin to create a new runner profile.",
      ),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();
  });

  test("tells an admin with no matching profiles to choose a workload or create a profile", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: profileRoleTransport({
        role: Role.ADMIN,
        profiles: "dev-session",
      }),
    });
    await screen.findByText("linux-check · Dev session · Linux");

    await click(screen.getByRole("radio", { name: "GitHub job" }));

    expect(await screen.findByText("No matching runner profiles")).toBeTruthy();
    expect(
      screen.getByText(
        "Choose another workload kind or create a new runner profile.",
      ),
    ).toBeTruthy();
    expect(
      screen.queryByText(
        "Choose another workload kind or ask an admin to create a new runner profile.",
      ),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Create runner profile" }),
    ).toBeTruthy();
  });

  test("formats profile resource counts with the selected language", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.map((profile) =>
            profile.runnerProfileId === MOCK_IDS.linuxProfile
              ? {
                  ...profile,
                  warmCount: 1234,
                  resources: {
                    ...profile.resources!,
                    vcpuCount: 1024,
                    // Beyond Number.MAX_SAFE_INTEGER (9007199254740991).
                    memoryMib: 9007199254740993n,
                    diskGib: 4096n,
                  },
                }
              : profile,
          );
        }
        return response;
      },
    };
    // loadInitialLanguage sets the document language. Later tests that type
    // decimal values expect the default one.
    const documentLang = document.documentElement.lang;
    const initial = await loadInitialLanguage(["de-DE"]);
    try {
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport,
        i18n: { initial, onState: () => {} },
      });

      const row = (
        await screen.findByText("linux-build · GitHub-Job · Linux")
      ).closest("li")!;
      const summary = row.querySelector(".muted")!.textContent!;
      expect(summary).toContain("1.024 vCPU");
      expect(summary).toContain("9.007.199.254.740.993 MiB");
      expect(summary).toContain("4.096 GiB");
      expect(summary).toContain("1.234 vorgewärmt");
    } finally {
      document.documentElement.lang = documentLang;
    }
  });

  test("aborts a held runner profile continuation and restarts from the first page on refresh", async () => {
    const { transport, state } = completeListFixture(createMockTransport());
    const client = renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport,
    });
    await waitFor(() =>
      expect(state.profileTokens).toEqual(["", MOCK_IDS.linuxProfile]),
    );

    await act(() => refreshRunnerProfiles(client, transport, MOCK_IDS.acme));

    expect(state.profileContinuationAborted).toBe(true);
    const list = await screen.findByRole("list", { name: "Runner profiles" });
    expect(within(list).getAllByRole("listitem").length).toBeGreaterThan(1);
    expect(state.profileTokens.slice(0, 4)).toEqual([
      "",
      MOCK_IDS.linuxProfile,
      "",
      MOCK_IDS.linuxProfile,
    ]);
  });

  test("follows the token after a full second page to an empty terminal page", async () => {
    const mock = createMockTransport({ runnerProfileCount: 400 });
    const pages: ListRunnerProfilesRequest[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          pages.push(args[3] as ListRunnerProfilesRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    const list = await screen.findByRole("list", { name: "Runner profiles" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(400);
    expect(rows[0]?.textContent).toContain("linux-build");
    expect(rows[399]?.textContent).toContain("fixture-linux-");
    // Each full page resumes after its last profile ID.
    const [, second] = pages.map((page) => page.pageToken);
    expect(second).toMatch(/^[0-9a-f-]{36}$/);
    expect(
      pages.map(({ organizationId, pageSize, pageToken }) => [
        organizationId,
        pageSize,
        pageToken,
      ]),
    ).toEqual([
      [MOCK_IDS.acme, 200, ""],
      [MOCK_IDS.acme, 200, second],
      [MOCK_IDS.acme, 200, MOCK_IDS.lastProfile],
    ]);
  });

  test("keeps work visible after a continuation fails and retries the full list", async () => {
    const mock = createMockTransport({ runnerProfileCount: 201 });
    const pages: string[] = [];
    const selectedProfiles: string[] = [];
    let fail = true;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const { pageSize, pageToken } = args[3] as ListRunnerProfilesRequest;
          if (pageSize === MAX_PAGE_SIZE) {
            pages.push(pageToken);
            if (pageToken !== "" && fail) {
              fail = false;
              throw new ConnectError("continuation failed", Code.Internal);
            }
          }
        }
        if (
          method.name === WorkService.method.listRequests.name ||
          method.name === WorkService.method.listRunners.name
        ) {
          const { runnerProfileId } = args[3] as
            ListRequestsRequest | ListRunnersRequest;
          if (runnerProfileId) selectedProfiles.push(runnerProfileId);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, {
      transport,
      staleTime: 10_000,
    });

    const error = (
      await screen.findByText(/^Could not load runner profiles/)
    ).closest<HTMLElement>('[role="alert"]')!;
    const requests = await screen.findByRole("table", { name: "Requests" });
    const waitingJob = within(requests).getByRole("row", {
      name: /test \(ubuntu\)/,
    });
    expect(within(waitingJob).queryByText("linux-build")).toBeNull();
    const filter = screen.getByRole<HTMLButtonElement>("combobox", {
      name: "Runner profile",
    });
    expect(filter.disabled).toBe(true);

    await click(within(error).getByRole("button", { name: "Try again" }));
    expect(await within(waitingJob).findByText("linux-build")).toBeTruthy();
    expect(filter.disabled).toBe(false);
    await click(filter);
    await click(await screen.findByRole("option", { name: "linux-build" }));

    await click(screen.getByRole("link", { name: "Runners" }));
    const runners = await screen.findByRole("table", { name: "Runners" });
    expect(within(runners).getAllByText("linux-build")).toHaveLength(2);
    await click(screen.getByRole("combobox", { name: "Runner profile" }));
    await click(await screen.findByRole("option", { name: "linux-build" }));

    await click(screen.getByRole("link", { name: "Overview" }));
    const queue = await screen.findByRole("table", {
      name: "Waiting requests",
    });
    expect(within(queue).getByText("linux-build")).toBeTruthy();
    expect(pages[1]).toMatch(/^[0-9a-f-]{36}$/);
    expect(pages).toEqual(["", pages[1], "", pages[1]]);
    expect(selectedProfiles).toEqual([
      MOCK_IDS.linuxProfile,
      MOCK_IDS.linuxProfile,
    ]);
  });

  test("shows the runs-on label of GitHub job profiles", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const label = await screen.findByLabelText("runs-on label of linux-build");
    expect(label.textContent).toBe("sandrun-linux-build");
  });

  test.each(["create", "edit"] as const)(
    "validates the Template ID before %s sends a mutation",
    async (mode) => {
      const mock = createMockTransport();
      const saves: (CreateRunnerProfileRequest | UpdateRunnerProfileRequest)[] =
        [];
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport: {
          ...mock,
          unary(method, ...args) {
            if (
              method.name ===
                RunnerProfileService.method.createRunnerProfile.name ||
              method.name ===
                RunnerProfileService.method.updateRunnerProfile.name
            ) {
              saves.push(args[3] as (typeof saves)[number]);
            }
            return mock.unary(method, ...args);
          },
        },
      });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const row = (await screen.findByText(/^linux-build ·/)).closest("li")!;
        await click(
          within(row).getByRole("button", { name: "Edit linux-build" }),
        );
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(
          form.getByRole("textbox", { name: "Name" }),
          "template-check",
        );
      }
      await selectProfileOption(dialog, "Source", "OwnSand template");
      const template = form.getByRole("textbox", { name: "Template ID" });
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      const invalid = "Enter a valid UUID v7 for the template ID.";
      for (const [value, message] of [
        ["   ", "Enter the ID of an OwnSand template for this guest OS."],
        ["not-a-uuid", invalid],
        ["0193a000-0000-4000-8000-0000000000c9", invalid],
        ["0193a000-0000-7000-4000-0000000000c9", invalid],
      ] as const) {
        await type(template, value);
        await click(submit);
        expect(form.getByText(message)).toBeTruthy();
        expect(template.getAttribute("aria-invalid")).toBe("true");
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toHaveLength(0);
      }

      // The request carries the canonical lowercase form.
      const valid = "0193A000-0000-7000-8000-0000000000CA";
      await type(template, ` ${valid} `);
      await click(submit);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(saves).toHaveLength(1);
      expect(saves[0]?.profile?.source).toEqual({
        case: "ownsandTemplateId",
        value: valid.toLowerCase(),
      });
    },
  );

  test("rejects the retired workload kind without creating a runner profile", async () => {
    const profiles = createClient(RunnerProfileService, createMockTransport());
    const org = { organizationId: MOCK_IDS.acme };
    const { profile } = await profiles.getRunnerProfile({
      ...org,
      runnerProfileId: MOCK_IDS.linuxProfile,
    });
    const before = await profiles.listRunnerProfiles(org);
    await expect(
      profiles.createRunnerProfile({
        ...org,
        profile: {
          ...profile!,
          name: "retired",
          workloadKind: 2 as WorkloadKind,
        },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    expect(await profiles.listRunnerProfiles(org)).toEqual(before);
  });

  test("rejects malformed template sources and stores valid IDs in lowercase", async () => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const organization = { organizationId: MOCK_IDS.acme };
    const target = { ...organization, runnerProfileId: MOCK_IDS.linuxProfile };
    const { profile } = await profiles.getRunnerProfile(target);
    const createProfile = (value: string) =>
      profiles.createRunnerProfile({
        ...organization,
        profile: {
          ...profile!,
          name: "template-check",
          source: { case: "ownsandTemplateId", value },
        },
      });
    const updateProfile = (value: string) =>
      profiles.updateRunnerProfile({
        ...target,
        profile: { source: { case: "ownsandTemplateId", value } },
        updateMask: { paths: ["ownsand_template_id"] },
      });
    const list = () => profiles.listRunnerProfiles(organization);
    const history = () => audit.listAuditEvents(organization);
    const before = structuredClone(await list());
    const auditBefore = structuredClone(await history());
    const valid = "0193A000-0000-7000-8000-0000000000C9";

    for (const paths of [["source"], ["ownsand_template_id", "source"]]) {
      await expect(
        profiles.updateRunnerProfile({
          ...target,
          profile: { source: { case: "ownsandTemplateId", value: valid } },
          updateMask: { paths },
        }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      expect(await list()).toEqual(before);
      expect(await history()).toEqual(auditBefore);
    }

    for (const save of [createProfile, updateProfile]) {
      for (const invalid of [
        "",
        "not-a-uuid",
        "0193a000-0000-4000-8000-0000000000c9",
        "0193a000-0000-7000-4000-0000000000c9",
        ` ${valid} `,
      ]) {
        await expect(save(invalid)).rejects.toMatchObject({
          code: Code.InvalidArgument,
          rawMessage: "invalid ownsand_template_id: must be a UUID v7",
        });
        expect(await list()).toEqual(before);
        expect(await history()).toEqual(auditBefore);
      }
    }

    const { profile: created } = await createProfile(valid);
    const { profile: updated } = await updateProfile(valid);
    const source = { case: "ownsandTemplateId", value: valid.toLowerCase() };
    expect(created?.source).toEqual(source);
    expect(updated?.source).toEqual(source);
    expect((await list()).profiles).toEqual(
      expect.arrayContaining([created, updated]),
    );
    expect((await history()).events).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          action: AuditAction.RUNNER_PROFILE_CREATED,
          targetId: created?.runnerProfileId,
        }),
        expect.objectContaining({
          action: AuditAction.RUNNER_PROFILE_UPDATED,
          targetId: target.runnerProfileId,
        }),
      ]),
    );
  });

  test.each(["create", "edit"] as const)(
    "keeps the %s dialog open for a maximum TTL that is no number",
    async (mode) => {
      const mock = createMockTransport();
      const saves: (CreateRunnerProfileRequest | UpdateRunnerProfileRequest)[] =
        [];
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push(
              args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            );
          }
          return mock.unary(method, ...args);
        },
      };
      const creating = mode === "create";
      // A saved profile without a maximum TTL shows an empty field, so typing
      // text that is no number is its first change.
      if (!creating) {
        await createClient(RunnerProfileService, mock).updateRunnerProfile({
          organizationId: MOCK_IDS.acme,
          runnerProfileId: MOCK_IDS.linuxDevProfile,
          profile: {},
          updateMask: { paths: ["max_ttl"] },
        });
      }
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const item = (
          await screen.findByText("linux-check · Dev session · Linux")
        ).closest("li")!;
        await click(
          within(item).getByRole("button", { name: "Edit linux-check" }),
        );
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-check",
      });
      const form = within(dialog);
      if (creating) {
        await click(form.getByRole("combobox", { name: "Workload kind" }));
        await click(await screen.findByRole("option", { name: "Dev session" }));
        await type(form.getByRole("textbox", { name: "Workspace path" }), "/w");
      }
      await type(
        form.getByRole("textbox", { name: "Name" }),
        "ttl-text-profile",
      );
      const maxTtl = form.getByLabelText<HTMLInputElement>(
        "Maximum TTL (hours)",
      );
      await type(maxTtl, "");
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      for (const text of ["e", "-", " ", "1,5"]) {
        await type(maxTtl, text);
        await click(submit);
        expect(maxTtl.getAttribute("aria-invalid")).toBe("true");
        expect(
          form.getByText("Enter a maximum TTL greater than zero."),
        ).toBeTruthy();
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toHaveLength(0);
      }

      // Only an empty field means no maximum lifetime.
      await type(maxTtl, "");
      await click(submit);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]!.profile?.maxTtl).toBeUndefined();
    },
  );

  test("rechecks a blank maximum TTL after changing a submitted create form to a dev session", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );

    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    await type(form.getByRole("textbox", { name: "Name" }), "optional-ttl");
    const maximumTtl = form.getByLabelText<HTMLInputElement>(
      "Maximum TTL (hours)",
    );
    await type(maximumTtl, "");
    await click(form.getByRole("button", { name: "Create profile" }));

    expect(maximumTtl.getAttribute("aria-invalid")).toBe("true");
    expect(
      form.getByText("Enter a maximum TTL greater than zero."),
    ).toBeTruthy();

    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Dev session" }));

    expect(maximumTtl.getAttribute("aria-invalid")).not.toBe("true");
    expect(
      form.queryByText("Enter a maximum TTL greater than zero."),
    ).toBeNull();
    expect(
      form.getByText(
        "Leave this field empty for dev sessions without a maximum lifetime.",
      ),
    ).toBeTruthy();
  });

  test("keeps a saved duration and the update mask when its displayed text is retyped", async () => {
    const mock = createMockTransport();
    const profiles = createClient(RunnerProfileService, mock);
    const target = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
    };
    // 1 ms, 1.5 s and 1 s have no terminating decimal in minutes or hours.
    await profiles.updateRunnerProfile({
      ...target,
      profile: {
        idleTtl: { seconds: 0n, nanos: 1_000_000 },
        maxTtl: { seconds: 1n, nanos: 500_000_000 },
        maxQueueWait: { seconds: 1n },
      },
      updateMask: { paths: ["idle_ttl", "max_ttl", "max_queue_wait"] },
    });
    const requests: UpdateRunnerProfileRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            requests.push(args[3] as UpdateRunnerProfileRequest);
          }
          return mock.unary(method, ...args);
        },
      },
    });

    const label = await screen.findByLabelText("runs-on label of linux-build");
    await click(
      within(label.closest("li")!).getByRole("button", {
        name: "Edit linux-build",
      }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const submit = form.getByRole("button", { name: "Save changes" });
    const fields = [
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ].map((name) => form.getByLabelText<HTMLInputElement>(name));
    const displayed = fields.map((input) => input.value);
    expect(displayed).toEqual([
      String(1 / 60_000),
      String(1500 / 3_600_000),
      String(1000 / 60_000),
    ]);

    // Replace each value, then type the displayed text again.
    for (const [index, input] of fields.entries()) {
      await type(input, "5");
      await type(input, displayed[index]!);
      fireEvent.blur(input);
      expect(input.value).toBe(displayed[index]);
      expect(input.getAttribute("aria-invalid")).not.toBe("true");
    }
    await click(submit);
    expect(
      screen.queryByText("Enter a duration in whole milliseconds."),
    ).toBeNull();
    // Nothing changed, so the dialog closes without an update request.
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(requests).toHaveLength(0);

    await click(
      within(label.closest("li")!).getByRole("button", {
        name: "Edit linux-build",
      }),
    );
    const reopened = within(
      await screen.findByRole("dialog", { name: "Edit linux-build" }),
    );
    await type(reopened.getByLabelText<HTMLInputElement>("vCPUs"), "3");
    for (const [index, name] of [
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ].entries()) {
      await type(
        reopened.getByLabelText<HTMLInputElement>(name),
        displayed[index]!,
      );
    }
    await click(reopened.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]!.updateMask?.paths).toEqual(["resources.vcpu_count"]);
  });

  test("requires a source decision after a reopened editor sees a saved template", async () => {
    const mock = createMockTransport();
    const profiles = createClient(RunnerProfileService, mock);
    const requests: UpdateRunnerProfileRequest[] = [];
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    const fixture = createRouterTransport((router) => {
      router.rpc(
        RunnerProfileService.method.updateRunnerProfile,
        async (req) => {
          requests.push(req);
          await held;
          return profiles.updateRunnerProfile(req);
        },
      );
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.name ===
            RunnerProfileService.method.updateRunnerProfile.name
            ? fixture.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    const id = "0193a000-0000-7000-8000-0000000000ca";
    const first = await editProfile("linux-check");
    await selectProfileOption(first, "Source", "OwnSand template");
    await type(within(first).getByLabelText("Template ID"), id);
    await click(within(first).getByRole("button", { name: "Save changes" }));
    await waitFor(() =>
      expect(requests[0]?.updateMask?.paths).toEqual(["ownsand_template_id"]),
    );
    await click(within(first).getByRole("button", { name: "Cancel" }));
    const reopened = await editProfile("linux-check");
    await selectProfileOption(reopened, "Guest OS", "macOS");
    release();
    await screen.findByText(new RegExp(`Template ${id}`));
    const form = within(reopened);
    const save = form.getByRole("button", { name: "Save changes" });
    await click(save);
    expect(
      form.getByText(`This profile now uses template ${id}. Select a source.`),
    ).toBeTruthy();
    expect(requests).toHaveLength(1);
    const target = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxDevProfile,
    };
    expect((await profiles.getRunnerProfile(target)).profile?.source).toEqual({
      case: "ownsandTemplateId",
      value: id,
    });

    await selectProfileOption(
      reopened,
      "Source",
      "OwnSand base image of the guest OS",
    );
    await click(save);
    await waitFor(() => expect(reopened.isConnected).toBe(false));
    expect(requests[1]?.updateMask?.paths).toEqual(["guest_os", "base_image"]);
    expect(requests[1]?.requireBaseImage).toBe(false);
    expect((await profiles.getRunnerProfile(target)).profile?.source).toEqual({
      case: "baseImage",
      value: GuestOs.MACOS,
    });
  });

  test("protects an OS-only edit even before the list learns about a template", async () => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const target = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxDevProfile,
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport,
      staleTime: Infinity,
    });
    const dialog = await editProfile("linux-check");
    const form = within(dialog);
    await selectProfileOption(dialog, "Guest OS", "macOS");
    const id = "0193a000-0000-7000-8000-0000000000ca";
    const saved = await profiles.updateRunnerProfile({
      ...target,
      profile: { source: { case: "ownsandTemplateId", value: id } },
      updateMask: { paths: ["ownsand_template_id"] },
    });
    const save = form.getByRole("button", { name: "Save changes" });
    await click(save);
    await screen.findByText(new RegExp(`Template ${id}`));
    expect((await profiles.getRunnerProfile(target)).profile).toEqual(
      saved.profile,
    );
    await click(save);
    expect(
      form.getByText(`This profile now uses template ${id}. Select a source.`),
    ).toBeTruthy();
    await selectProfileOption(dialog, "Source", "OwnSand template");
    expect(form.getByLabelText<HTMLInputElement>("Template ID").value).toBe(id);
    await click(save);
    expect(
      form.getByText(/The inherited Linux template does not match/),
    ).toBeTruthy();
    expect((await profiles.getRunnerProfile(target)).profile).toEqual(
      saved.profile,
    );
    await selectProfileOption(dialog, "Guest OS", "Linux");
    await click(save);
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect((await profiles.getRunnerProfile(target)).profile).toEqual(
      saved.profile,
    );
  });

  test("preserves a newer memory and disk save when a stale dialog edits vCPUs", async () => {
    const mock = createMockTransport();
    const profiles = createClient(RunnerProfileService, mock);
    const target = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
    };
    const saveResources = (
      vcpuCount: number,
      memoryMib: bigint,
      diskGib: bigint,
    ) =>
      profiles.updateRunnerProfile({
        ...target,
        profile: { resources: { vcpuCount, memoryMib, diskGib } },
        updateMask: { paths: ["resources"] },
      });
    await saveResources(2, 4096n, 32n);

    const requests: UpdateRunnerProfileRequest[] = [];
    // The profile fixture supports the API's nested mask independently of the mock.
    const fixture = createRouterTransport((router) => {
      router.rpc(
        RunnerProfileService.method.updateRunnerProfile,
        async (request) => {
          requests.push(request);
          if (!request.updateMask?.paths.includes("resources.vcpu_count")) {
            return profiles.updateRunnerProfile(request);
          }
          const { profile } = await profiles.getRunnerProfile(target);
          return saveResources(
            request.profile!.resources!.vcpuCount,
            profile!.resources!.memoryMib,
            profile!.resources!.diskGib,
          );
        },
      );
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.name ===
            RunnerProfileService.method.updateRunnerProfile.name
            ? fixture.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });

    const label = await screen.findByLabelText("runs-on label of linux-build");
    const row = within(label.closest("li")!);
    expect(row.getByText(/2 vCPU · 4,096 MiB · 32 GiB/)).toBeTruthy();
    await click(row.getByRole("button", { name: "Edit linux-build" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const vcpus = form.getByLabelText<HTMLInputElement>("vCPUs");
    expect(vcpus.value).toBe("2");
    await saveResources(2, 8192n, 64n);
    await type(vcpus, "4");
    await click(form.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(requests.map((request) => request.updateMask?.paths)).toEqual([
      ["resources.vcpu_count"],
    ]);
    const { profile } = await profiles.getRunnerProfile(target);
    expect(profile?.resources).toMatchObject({
      vcpuCount: 4,
      memoryMib: 8192n,
      diskGib: 64n,
    });
  });

  test("rejects a duplicate rename without changing profiles or audit events", async () => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const organization = { organizationId: MOCK_IDS.acme };
    const [profilesBefore, auditBefore] = await Promise.all([
      profiles.listRunnerProfiles(organization),
      audit.listAuditEvents(organization),
    ]);

    await expect(
      profiles.updateRunnerProfile({
        ...organization,
        runnerProfileId: MOCK_IDS.linuxProfile,
        profile: { name: "linux-check" },
        updateMask: { paths: ["name"] },
      }),
    ).rejects.toMatchObject({
      code: Code.AlreadyExists,
      rawMessage: "a runner profile with this name already exists",
    });

    const [profilesAfter, auditAfter] = await Promise.all([
      profiles.listRunnerProfiles(organization),
      audit.listAuditEvents(organization),
    ]);
    expect(profilesAfter).toEqual(profilesBefore);
    expect(auditAfter).toEqual(auditBefore);
  });

  test.each(["linux-build", "linux-build-new"])(
    "accepts a name update to %s and returns the runs-on label",
    async (name) => {
      const profiles = createClient(
        RunnerProfileService,
        createMockTransport(),
      );
      const { profile } = await profiles.updateRunnerProfile({
        organizationId: MOCK_IDS.acme,
        runnerProfileId: MOCK_IDS.linuxProfile,
        profile: { name },
        updateMask: { paths: ["name"] },
      });

      expect(profile).toMatchObject({ name, githubLabel: `sandrun-${name}` });
    },
  );

  test("keeps the edit dialog open and shows the duplicate-name error", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const profiles = await screen.findByRole("list", {
      name: "Runner profiles",
    });
    const row = within(profiles)
      .getByText(/^linux-build ·/)
      .closest("li")!;
    await click(within(row).getByRole("button", { name: "Edit linux-build" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "linux-check",
    );
    await click(within(dialog).getByRole("button", { name: "Save changes" }));

    expect(
      await within(dialog).findByText(
        "a runner profile with this name already exists",
      ),
    ).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Edit linux-build" })).toBe(
      dialog,
    );
  });

  test("a new profile can use the default priority of the workload kind", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    await settle(60);
    const create = screen.getByRole("dialog", {
      name: "Create a runner profile",
    });
    await click(within(create).getByRole("combobox", { name: "Priority" }));
    expect(
      await screen.findByRole("option", {
        name: "Default of the workload kind",
      }),
    ).toBeTruthy();
  });

  test("an edit offers only a concrete priority", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click((await screen.findAllByRole("button", { name: /^Edit / }))[0]!);
    await settle(60);
    const edit = screen.getByRole("dialog", { name: "Edit linux-build" });
    await click(within(edit).getByRole("combobox", { name: "Priority" }));
    expect(await screen.findByRole("option", { name: "High" })).toBeTruthy();
    expect(
      screen.queryByRole("option", { name: "Default of the workload kind" }),
    ).toBeNull();
  });

  test("blocks missing and invalid workspace paths on create", async () => {
    const mock = createMockTransport();
    const creates: CreateRunnerProfileRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (
            method.name === RunnerProfileService.method.createRunnerProfile.name
          ) {
            creates.push(args[3] as CreateRunnerProfileRequest);
          }
          return mock.unary(method, ...args);
        },
      },
    });
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    await settle(60);
    const dialog = screen.getByRole("dialog", {
      name: "Create a runner profile",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "linux-dev",
    );
    await click(
      within(dialog).getByRole("combobox", { name: "Workload kind" }),
    );
    await click(await screen.findByRole("option", { name: "Dev session" }));
    const form = within(dialog);
    const path = form.getByRole("textbox", {
      name: "Workspace path",
    });
    const save = form.getByRole("button", { name: "Create profile" });
    await click(save);
    expect(form.getByText(/^Enter the workspace path/)).toBeTruthy();
    await type(path, "/work/");
    await click(save);
    expect(form.getByText(/with no empty, \. or \.\. components/)).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(creates).toHaveLength(0);

    // A final component of 250 bytes leaves no room for the sync file names.
    await type(path, `/home/${"a".repeat(250)}`);
    await click(save);
    expect(
      form.getByText(/^Limit the last component of the workspace path to 191/),
    ).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(creates).toHaveLength(0);

    await type(path, "/work");
    await click(save);
    expect(await screen.findByText(/linux-dev · Dev session/)).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(creates).toHaveLength(1);
    expect(creates[0]?.profile?.workspacePath).toBe("/work");
  });

  test("marks required profile fields for assistive technology", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = within(
      await screen.findByRole("dialog", { name: "Create a runner profile" }),
    );
    for (const label of [
      "Name",
      "vCPUs",
      "Memory (MiB)",
      "Disk (GiB)",
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ]) {
      expect((dialog.getByLabelText(label) as HTMLInputElement).required).toBe(
        true,
      );
    }

    await click(dialog.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Dev session" }));
    expect(
      (dialog.getByLabelText("Maximum TTL (hours)") as HTMLInputElement)
        .required,
    ).toBe(false);
    expect(
      (dialog.getByLabelText("Idle TTL (minutes)") as HTMLInputElement)
        .required,
    ).toBe(true);
    expect(
      (
        dialog.getByLabelText(
          "Maximum queue wait (minutes)",
        ) as HTMLInputElement
      ).required,
    ).toBe(true);
  });

  test.each(["entered", "legacy"] as const)(
    "replaces a %s reserved Windows workspace path while moving the profile off Windows",
    async (origin) => {
      const invalid = "C:\\work\\nUl.tar.gz";
      const mock = createMockTransport({
        acmeDevWorkspacePath: origin === "legacy" ? invalid : undefined,
      });
      const target = {
        organizationId: MOCK_IDS.acme,
        runnerProfileId: MOCK_IDS.devProfile,
      };
      const updates: UpdateRunnerProfileRequest[] = [];
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport: {
          ...mock,
          unary(method, ...args) {
            if (
              method.name ===
              RunnerProfileService.method.updateRunnerProfile.name
            ) {
              updates.push(args[3] as UpdateRunnerProfileRequest);
            }
            return mock.unary(method, ...args);
          },
        },
      });
      const row = (
        await screen.findByText(/windows-dev · Dev session/)
      ).closest("li")!;
      await click(
        within(row).getByRole("button", { name: "Edit windows-dev" }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Edit windows-dev",
      });
      const form = within(dialog);
      const path = form.getByRole<HTMLInputElement>("textbox", {
        name: "Workspace path",
      });
      if (origin === "entered") await type(path, invalid);
      expect(path.value).toBe(invalid);
      const save = form.getByRole("button", { name: "Save changes" });
      await click(save);
      expect(
        form.getByText(/^Replace reserved Windows device names/),
      ).toBeTruthy();
      expect(path.getAttribute("aria-invalid")).toBe("true");
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(updates).toHaveLength(0);

      // The saved guest is Windows, which the API rejects, so the edit also
      // moves the profile to a supported guest with a path of that guest.
      expect(
        form.getByText(
          "Windows runner profiles are not supported yet. Select Linux or macOS.",
        ),
      ).toBeTruthy();
      await selectProfileOption(dialog, "Guest OS", "macOS");
      // The message described the Windows draft, so the Guest OS change
      // clears it at once and leaves the draft path as it was.
      expect(
        form.queryByText(/^Replace reserved Windows device names/),
      ).toBeNull();
      expect(path.getAttribute("aria-invalid")).not.toBe("true");
      expect(path.value).toBe(invalid);
      // The next save checks the draft against the selected Guest OS.
      await click(save);
      expect(form.getByText(/^Enter an absolute path/)).toBeTruthy();
      expect(path.getAttribute("aria-invalid")).toBe("true");
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(updates).toHaveLength(0);
      await type(path, "/work");
      await selectProfileOption(
        dialog,
        "Source",
        "OwnSand base image of the guest OS",
      );
      await click(save);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(updates).toHaveLength(1);
      expect(updates[0]).toMatchObject({
        ...target,
        profile: { guestOs: GuestOs.MACOS, workspacePath: "/work" },
      });
      expect(updates[0]?.updateMask?.paths).toEqual(
        expect.arrayContaining(["guest_os", "workspace_path"]),
      );
    },
  );
});
