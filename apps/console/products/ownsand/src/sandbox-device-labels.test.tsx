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
import { clone } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceSchema,
  type ListDevicesRequest,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import type {
  CreateSandboxRequest,
  ListSandboxesRequest,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { deviceSelectLabels } from "./format.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  DEFAULT_WAIT_MS,
  TEST_SETUP_MS,
  renderConsole,
  settle,
} from "./test-support.tsx";

const DUPLICATE_ID = "0192f3c4-0000-7000-8000-0000000000d1";
const LITERAL_ID = "0192f3c4-0000-7000-8000-0000000000d2";
const WAIT = { timeout: 10_000 };
const BUILD_BOX_ID_TEXT = `build-box-1 (${MOCK_IDS.buildBox})`;
const DUPLICATE_ID_TEXT = `build-box-1 (${DUPLICATE_ID})`;
const TEST_BUDGET_MS = 6 * WAIT.timeout + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("deviceSelectLabels", () => {
  test("adds the full ID only to labels that repeat", () => {
    const labels = deviceSelectLabels([
      { deviceId: "id-1", label: "build-box-1" },
      { deviceId: "id-2", label: "build-box-1" },
      { deviceId: "id-3", label: "Build-Box-1" },
      { deviceId: "id-4", label: "studio-mac" },
    ]);
    expect([...labels]).toEqual([
      ["id-1", "build-box-1 (id-1)"],
      ["id-2", "build-box-1 (id-2)"],
      ["id-3", "Build-Box-1"],
      ["id-4", "studio-mac"],
    ]);
  });

  test("separates device labels from reserved option labels", () => {
    const labels = deviceSelectLabels(
      [
        { deviceId: "id-1", label: "All devices" },
        { deviceId: "id-2", label: "studio-mac" },
      ],
      ["All devices"],
    );
    expect([...labels]).toEqual([
      ["id-1", "All devices (id-1)"],
      ["id-2", "studio-mac"],
    ]);
  });

  test("separates a literal name that equals a generated label", () => {
    const labels = deviceSelectLabels([
      { deviceId: "id-1", label: "worker" },
      { deviceId: "id-2", label: "worker" },
      { deviceId: "id-3", label: "worker (id-1)" },
    ]);
    expect([...labels]).toEqual([
      ["id-1", "worker (id-1) (id-1)"],
      ["id-2", "worker (id-2)"],
      ["id-3", "worker (id-1) (id-3)"],
    ]);
  });

  test("keeps labels that differ in the state text", () => {
    const labels = deviceSelectLabels([
      { deviceId: "id-1", label: "build-box-1 (Online)" },
      { deviceId: "id-2", label: "build-box-1 (Offline)" },
    ]);
    expect([...labels.values()]).toEqual([
      "build-box-1 (Online)",
      "build-box-1 (Offline)",
    ]);
  });

  test("adds the full ID when displayed whitespace collapses labels together", () => {
    const labels = deviceSelectLabels([
      { deviceId: "id-1", label: "Atlas Team (Online)" },
      { deviceId: "id-2", label: "Atlas  Team (Online)" },
      { deviceId: "id-3", label: "studio-mac (Online)" },
    ]);
    expect([...labels]).toEqual([
      ["id-1", "Atlas Team (Online) (id-1)"],
      ["id-2", "Atlas  Team (Online) (id-2)"],
      ["id-3", "studio-mac (Online)"],
    ]);
  });

  test("separates a label from a reserved label whose whitespace collapses", () => {
    const labels = deviceSelectLabels(
      [{ deviceId: "id-1", label: "All  devices" }],
      ["All devices"],
    );
    expect([...labels]).toEqual([["id-1", "All  devices (id-1)"]]);
  });
});

/**
 * A control plane that lists a second device named like the seeded build box.
 * With `splitPages`, the second device is on a later page that the test
 * releases with `releaseLaterPage`. `state` is the state of the second device.
 * `literalName` adds a third device with that name. `secondName` gives the
 * second device its own name instead of the one in `name`.
 */
function duplicateNameFixture(
  options: {
    splitPages?: boolean;
    state?: DeviceState;
    literalName?: string;
    name?: string;
    secondName?: string;
  } = {},
) {
  const mock = createMockTransport();
  let releaseLaterPage!: () => void;
  const laterPage = new Promise<void>((resolve) => {
    releaseLaterPage = resolve;
  });
  const sandboxRequests: ListSandboxesRequest[] = [];
  const createRequests: CreateSandboxRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListSandboxes") {
        sandboxRequests.push(rest[3] as ListSandboxesRequest);
      }
      if (method.name === "CreateSandbox") {
        createRequests.push(rest[3] as CreateSandboxRequest);
      }
      if (method.name !== "ListDevices") return mock.unary(method, ...rest);

      const { pageToken } = rest[3] as ListDevicesRequest;
      if (options.splitPages && pageToken !== "") await laterPage;
      // The mock does not know the fixture's cursor, so it always answers
      // for the first page and the fixture derives the page from it.
      const request = rest[3] as ListDevicesRequest;
      const firstPageArgs = [...rest] as typeof rest;
      firstPageArgs[3] = {
        ...request,
        pageToken: "",
      } as unknown as (typeof rest)[3];
      const response = await mock.unary(method, ...firstPageArgs);
      const { devices } = response.message as ListDevicesResponse;
      const buildBox = devices.find((d) => d.deviceId === MOCK_IDS.buildBox)!;
      const duplicate = clone(DeviceSchema, buildBox);
      duplicate.deviceId = DUPLICATE_ID;
      if (options.name !== undefined) {
        buildBox.name = options.name;
        duplicate.name = options.name;
      }
      if (options.secondName !== undefined) {
        duplicate.name = options.secondName;
      }
      duplicate.state = options.state ?? buildBox.state;
      const firstPage = devices.filter((d) => d.deviceId !== DUPLICATE_ID);
      const extra = [duplicate];
      if (options.literalName !== undefined) {
        const literal = clone(DeviceSchema, buildBox);
        literal.deviceId = LITERAL_ID;
        literal.name = options.literalName;
        extra.push(literal);
      }
      return {
        ...response,
        message: {
          ...response.message,
          devices: options.splitPages
            ? pageToken === ""
              ? firstPage
              : extra
            : [...firstPage, ...extra],
          nextPageToken:
            options.splitPages && pageToken === "" ? "device-page-2" : "",
        },
      } as typeof response;
    },
  };
  return { transport, sandboxRequests, createRequests, releaseLaterPage };
}

async function openOptions(combobox: HTMLElement) {
  await act(async () => {
    fireEvent.click(combobox);
  });
  return screen.findAllByRole("option", {}, WAIT);
}

/** Opens a select once and waits until the option with this text is listed. */
async function openUntil(combobox: HTMLElement, name: string) {
  await act(async () => {
    fireEvent.click(combobox);
  });
  await screen.findByRole("option", { name }, WAIT);
}

async function chooseOption(name: string) {
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name }, WAIT));
  });
}

describe("sandbox filter device options", () => {
  test(
    "distinguishes a device named All devices and filters by its ID",
    async () => {
      const fixture = duplicateNameFixture({ literalName: "All devices" });
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: fixture.transport,
      });
      const filter = await screen.findByRole(
        "combobox",
        { name: "Device" },
        WAIT,
      );
      await openUntil(filter, `All devices (${LITERAL_ID})`);
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "All devices",
        BUILD_BOX_ID_TEXT,
        "studio-mac",
        DUPLICATE_ID_TEXT,
        `All devices (${LITERAL_ID})`,
      ]);

      await chooseOption(`All devices (${LITERAL_ID})`);
      expect(filter.textContent).toBe(`All devices (${LITERAL_ID})`);
      await waitFor(
        () => expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(LITERAL_ID),
        WAIT,
      );
    },
    TEST_BUDGET_MS,
  );

  test(
    "tell same-named devices apart and filter by the chosen ID",
    async () => {
      const fixture = duplicateNameFixture();
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: fixture.transport,
      });
      const filter = await screen.findByRole(
        "combobox",
        { name: "Device" },
        WAIT,
      );
      await openUntil(filter, DUPLICATE_ID_TEXT);
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "All devices",
        BUILD_BOX_ID_TEXT,
        "studio-mac",
        DUPLICATE_ID_TEXT,
      ]);

      await chooseOption(DUPLICATE_ID_TEXT);
      expect(filter.textContent).toBe(DUPLICATE_ID_TEXT);
      await waitFor(
        () =>
          expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(DUPLICATE_ID),
        WAIT,
      );

      await openOptions(filter);
      await chooseOption(BUILD_BOX_ID_TEXT);
      await waitFor(
        () =>
          expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(
            MOCK_IDS.buildBox,
          ),
        WAIT,
      );
    },
    TEST_BUDGET_MS,
  );

  test(
    "keeps the selected ID when a later page adds a same-named device",
    async () => {
      const fixture = duplicateNameFixture({ splitPages: true });
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: fixture.transport,
      });
      const filter = await screen.findByRole(
        "combobox",
        { name: "Device" },
        WAIT,
      );
      await openOptions(filter);
      await chooseOption("build-box-1");
      await waitFor(
        () =>
          expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(
            MOCK_IDS.buildBox,
          ),
        WAIT,
      );

      fixture.releaseLaterPage();
      await waitFor(
        () => expect(filter.textContent).toBe(BUILD_BOX_ID_TEXT),
        WAIT,
      );
      expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(MOCK_IDS.buildBox);
      expect((await openOptions(filter)).map((o) => o.textContent)).toContain(
        DUPLICATE_ID_TEXT,
      );
    },
    TEST_BUDGET_MS,
  );

  test(
    "tell a literal name that equals a generated label apart",
    async () => {
      const fixture = duplicateNameFixture({ literalName: BUILD_BOX_ID_TEXT });
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: fixture.transport,
        queryClient,
      });
      const filter = await screen.findByRole(
        "combobox",
        { name: "Device" },
        WAIT,
      );
      const options = [
        [`${BUILD_BOX_ID_TEXT} (${MOCK_IDS.buildBox})`, MOCK_IDS.buildBox],
        [DUPLICATE_ID_TEXT, DUPLICATE_ID],
        [`${BUILD_BOX_ID_TEXT} (${LITERAL_ID})`, LITERAL_ID],
      ] as const;
      await openUntil(filter, options[2][0]);
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "All devices",
        options[0][0],
        "studio-mac",
        options[1][0],
        options[2][0],
      ]);

      for (const [index, [name, id]] of options.entries()) {
        // The list is already open for the first choice.
        if (index > 0) await openOptions(filter);
        await chooseOption(name);
        expect(filter.textContent).toBe(name);
        await waitFor(
          () => expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(id),
          WAIT,
        );
      }

      await act(() => queryClient.refetchQueries());
      expect(filter.textContent).toBe(options[2][0]);
      expect(fixture.sandboxRequests.at(-1)?.deviceId).toBe(LITERAL_ID);
    },
    TEST_BUDGET_MS,
  );

  test(
    "leaves unique names unchanged",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: createMockTransport(),
      });
      const filter = await screen.findByRole(
        "combobox",
        { name: "Device" },
        WAIT,
      );
      await openUntil(filter, "studio-mac");
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "All devices",
        "build-box-1",
        "studio-mac",
      ]);
    },
    TEST_BUDGET_MS,
  );
});

describe("create sandbox device options", () => {
  async function openForm(
    transport: Transport,
    language = "en",
    queryClient?: QueryClient,
  ) {
    const initial = await loadInitialLanguage([language]);
    const labels =
      language === "ja"
        ? { create: "サンドボックスを作成", dialog: "サンドボックスを作成" }
        : language === "zh-Hans"
          ? { create: "创建沙箱", dialog: "创建沙箱" }
          : { create: "Create sandbox", dialog: "Create a sandbox" };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport,
      queryClient,
      wrap: (console) => (
        <I18nProvider initial={initial}>{console}</I18nProvider>
      ),
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: labels.create }),
      );
    });
    await settle(60);
    return screen.findByRole("dialog", { name: labels.dialog });
  }

  async function create(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(60);
  }

  test(
    "tell same-named devices in one state apart and place on the chosen ID",
    async () => {
      const fixture = duplicateNameFixture();
      const dialog = await openForm(fixture.transport);
      const picker = within(dialog).getByRole("combobox", { name: "Device" });
      await openUntil(picker, `build-box-1 (Online) (${DUPLICATE_ID})`);
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "Any device that fits",
        `build-box-1 (Online) (${MOCK_IDS.buildBox})`,
        "studio-mac (Offline)",
        `build-box-1 (Online) (${DUPLICATE_ID})`,
      ]);

      await chooseOption(`build-box-1 (Online) (${DUPLICATE_ID})`);
      expect(picker.textContent).toContain(DUPLICATE_ID);
      await create(dialog);
      expect(fixture.createRequests.map((r) => r.placement?.deviceId)).toEqual([
        DUPLICATE_ID,
      ]);
    },
    TEST_BUDGET_MS,
  );

  test(
    "tell apart device names whose displayed whitespace collapses",
    async () => {
      const fixture = duplicateNameFixture({
        name: "Atlas Team",
        secondName: "Atlas  Team",
      });
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      });
      const dialog = await openForm(fixture.transport, "en", queryClient);
      const picker = within(dialog).getByRole("combobox", { name: "Device" });
      const first = `Atlas Team (Online) (${MOCK_IDS.buildBox})`;
      const second = `Atlas  Team (Online) (${DUPLICATE_ID})`;
      // The accessible name collapses the space run, as the rendered text does.
      const secondName = `Atlas Team (Online) (${DUPLICATE_ID})`;
      await openUntil(picker, secondName);
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "Any device that fits",
        first,
        "studio-mac (Offline)",
        second,
      ]);

      await chooseOption(secondName);
      expect(picker.textContent).toBe(second);
      const summary = `${DUPLICATE_ID.slice(-8)} · Online`;
      expect(within(dialog).getByText(summary)).toBeTruthy();

      await act(() => queryClient.refetchQueries());
      await settle(60);
      expect(picker.textContent).toBe(second);
      expect(within(dialog).getByText(summary)).toBeTruthy();

      await create(dialog);
      expect(fixture.createRequests.map((r) => r.placement?.deviceId)).toEqual([
        DUPLICATE_ID,
      ]);
    },
    TEST_BUDGET_MS,
  );

  test(
    "shows the selected state and ID suffix with Japanese and Chinese punctuation",
    async () => {
      const longName = "device-".repeat(35);
      for (const [language, stateLabel] of [
        ["ja", "オンライン"],
        ["zh-Hans", "在线"],
      ]) {
        cleanup();
        const fixture = duplicateNameFixture({ name: longName });
        const dialog = await openForm(fixture.transport, language);
        const deviceLabel = language === "ja" ? "デバイス" : "设备";
        const picker = within(dialog).getByRole("combobox", {
          name: deviceLabel,
        });
        const option = `${longName}（${stateLabel}） (${DUPLICATE_ID})`;
        await openUntil(picker, option);
        await chooseOption(option);

        expect(
          within(dialog).getByText(`${DUPLICATE_ID.slice(-8)} · ${stateLabel}`),
        ).toBeTruthy();
        expect(fixture.createRequests).toHaveLength(0);
      }
    },
    TEST_BUDGET_MS,
  );

  test(
    "keep the plain text when the states differ",
    async () => {
      const fixture = duplicateNameFixture({ state: DeviceState.OFFLINE });
      const dialog = await openForm(fixture.transport);
      const picker = within(dialog).getByRole("combobox", { name: "Device" });
      await openUntil(picker, "build-box-1 (Offline)");
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "Any device that fits",
        "build-box-1 (Online)",
        "studio-mac (Offline)",
        "build-box-1 (Offline)",
      ]);
    },
    TEST_BUDGET_MS,
  );

  test(
    "keep the submitted text while the attempt is locked",
    async () => {
      const mock = createMockTransport();
      const longName = "device-".repeat(35);
      const summary = `${DUPLICATE_ID.slice(-8)} · Online`;
      // Changes to the live inventory after the user submits.
      let changed = false;
      const createRequests: CreateSandboxRequest[] = [];
      let failCreate!: () => void;
      const createHeld = new Promise<void>((resolve) => {
        failCreate = resolve;
      });
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "CreateSandbox") {
            createRequests.push(rest[3] as CreateSandboxRequest);
            await createHeld;
            throw new ConnectError("lost response", Code.Unavailable);
          }
          const response = await mock.unary(method, ...rest);
          if (method.name !== "ListDevices") return response;
          const { devices } = response.message as ListDevicesResponse;
          const buildBox = devices.find(
            (d) => d.deviceId === MOCK_IDS.buildBox,
          )!;
          buildBox.name = longName;
          if (changed) {
            return {
              ...response,
              message: {
                ...response.message,
                devices: devices.filter((d) => d.deviceId !== DUPLICATE_ID),
              },
            } as typeof response;
          }
          const duplicate = clone(DeviceSchema, buildBox);
          duplicate.deviceId = DUPLICATE_ID;
          duplicate.name = longName;
          return {
            ...response,
            message: {
              ...response.message,
              devices: [...devices, duplicate],
            },
          } as typeof response;
        },
      };
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      });
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport,
        queryClient,
      });
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Create sandbox" }),
        );
      });
      await settle(60);
      const dialog = await screen.findByRole("dialog", {
        name: "Create a sandbox",
      });
      const picker = within(dialog).getByRole("combobox", { name: "Device" });
      const option = `${longName} (Online) (${DUPLICATE_ID})`;
      await openUntil(picker, option);
      await chooseOption(option);
      expect(within(dialog).getByText(summary)).toBeTruthy();
      await create(dialog);
      expect(createRequests).toHaveLength(1);

      changed = true;
      await act(() => queryClient.refetchQueries());
      await settle(60);
      expect(picker.textContent).toBe(option);
      expect(within(dialog).getByText(summary)).toBeTruthy();

      await act(async () => {
        failCreate();
      });
      const retry = await within(dialog).findByRole(
        "button",
        { name: "Retry original request" },
        WAIT,
      );
      expect(picker.textContent).toBe(option);
      expect(within(dialog).getByText(summary)).toBeTruthy();

      await act(async () => {
        fireEvent.click(retry);
      });
      await settle(60);
      expect(within(dialog).getByText(summary)).toBeTruthy();
      expect(createRequests).toHaveLength(2);
      expect(createRequests[1]).toEqual(createRequests[0]);
      expect(createRequests[0]!.placement?.deviceId).toBe(DUPLICATE_ID);
    },
    TEST_BUDGET_MS,
  );

  test(
    "keep the selected ID when a later page adds a same-named device",
    async () => {
      const fixture = duplicateNameFixture({ splitPages: true });
      const dialog = await openForm(fixture.transport);
      const picker = within(dialog).getByRole("combobox", { name: "Device" });
      await openOptions(picker);
      await chooseOption("build-box-1 (Online)");

      fixture.releaseLaterPage();
      await waitFor(
        () =>
          expect(picker.textContent).toContain(
            `build-box-1 (Online) (${MOCK_IDS.buildBox})`,
          ),
        WAIT,
      );
      await create(dialog);
      expect(fixture.createRequests.map((r) => r.placement?.deviceId)).toEqual([
        MOCK_IDS.buildBox,
      ]);
    },
    TEST_BUDGET_MS,
  );
});
