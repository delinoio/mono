// SPDX-License-Identifier: Apache-2.0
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
import { clone } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import type { Transport } from "@connectrpc/connect";
import {
  focusManager,
  type InfiniteData,
  type QueryClient,
} from "@tanstack/react-query";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceSchema,
  DeviceService,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import { createQueryClient } from "./api.ts";
import { deviceOptionLabel, errorMessage } from "./format.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  fullListRefresh,
  holdingTransport,
  DEFAULT_WAIT_MS,
  TEST_SETUP_MS,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  focusManager.setFocused(undefined);
  rs.useRealTimers();
});

describe("device option label", () => {
  test("deviceOptionLabel appends the state name in parentheses", () => {
    expect(deviceOptionLabel("build-box-1", DeviceState.ONLINE)).toBe(
      "build-box-1 (Online)",
    );
    expect(deviceOptionLabel("studio-mac", DeviceState.OFFLINE)).toBe(
      "studio-mac (Offline)",
    );
    expect(deviceOptionLabel("old", DeviceState.REMOVED)).toBe("old (Removed)");
    expect(deviceOptionLabel("x", DeviceState.UNSPECIFIED)).toBe("x (Unknown)");
    // A state value that this build does not know reads as Unknown.
    expect(deviceOptionLabel("x", 99 as DeviceState)).toBe("x (Unknown)");
  });

  test("errorMessage keeps the generic text for Unavailable", () => {
    expect(errorMessage(new ConnectError("x", Code.Unavailable))).toBe(
      "OwnSand is not available right now. Try again in a moment.",
    );
  });
});

const DEVICE_OPTION_WAIT_MS = 10_000;

describe("create sandbox device select", () => {
  async function openForm(transport: Transport, queryClient?: QueryClient) {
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
    return screen.findByRole("dialog", { name: "Create a sandbox" });
  }

  async function chooseDevice(dialog: HTMLElement, name: string) {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("combobox", { name: "Device" }));
    });
    const option = await screen.findByRole(
      "option",
      { name },
      { timeout: DEVICE_OPTION_WAIT_MS },
    );
    await act(async () => {
      fireEvent.click(option);
    });
  }

  async function create(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(60);
  }

  test("lists each device with its state, keeps the order and shows the same text in the trigger", async () => {
    const dialog = await openForm(createMockTransport());
    const trigger = within(dialog).getByRole("combobox", { name: "Device" });
    await act(async () => {
      fireEvent.click(trigger);
    });
    const texts = (await screen.findAllByRole("option")).map(
      (o) => o.textContent,
    );
    expect(texts).toEqual([
      "Any device that fits",
      "build-box-1 (Online)",
      "studio-mac (Offline)",
    ]);
    await act(async () => {
      fireEvent.click(
        (screen.getAllByRole("option") as HTMLElement[]).find(
          (o) => o.textContent === "studio-mac (Offline)",
        )!,
      );
    });
    expect(trigger.textContent).toContain("studio-mac (Offline)");
  });

  test(
    "sends the ID of a device from the second page for explicit placement",
    async () => {
      const organizationId = MOCK_IDS.acme;
      const mock = createMockTransport({ extraDevices: 199 });
      const client = createClient(DeviceService, mock);
      const first = await client.listDevices({ organizationId, pageSize: 200 });
      const { devices } = await client.listDevices({
        organizationId,
        pageSize: 200,
        pageToken: first.nextPageToken,
      });
      const requests: CreateSandboxRequest[] = [];
      const transport: Transport = {
        ...mock,
        unary(method, ...rest) {
          if (method.name === "CreateSandbox") {
            requests.push(rest[3] as CreateSandboxRequest);
          }
          return mock.unary(method, ...rest);
        },
      };

      const dialog = await openForm(transport);
      await chooseDevice(dialog, "Device 201 (Online)");
      await create(dialog);

      expect(requests.map((request) => request.placement?.deviceId)).toEqual([
        devices[0]!.deviceId,
      ]);
    },
    DEVICE_OPTION_WAIT_MS + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  function deviceFixture(mock = createMockTransport()) {
    let omitSelected = false;
    let failContinuation = false;
    const requests: CreateSandboxRequest[] = [];
    const refresh = fullListRefresh(DeviceService.method.listDevices, {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
        }
        if (
          method.name === "ListDevices" &&
          failContinuation &&
          (rest[3] as { pageToken: string }).pageToken !== ""
        ) {
          throw new ConnectError("Continuation failed", Code.Unavailable);
        }
        const response = await mock.unary(method, ...rest);
        if (method.name === "ListDevices" && failContinuation) {
          // The app follows nextPageToken and does not count rows, so a short
          // first page that names a later page is enough. Filling a real
          // 200-row page renders 200 options and is slow on a busy runner.
          return {
            ...response,
            message: {
              ...response.message,
              nextPageToken: "later-page",
            },
          };
        }
        if (method.name === "ListDevices" && omitSelected) {
          const { devices } = response.message as ListDevicesResponse;
          return {
            ...response,
            message: {
              ...response.message,
              devices: devices.filter(
                (device) => device.deviceId !== MOCK_IDS.buildBox,
              ),
            },
          };
        }
        return response;
      },
    });
    return {
      ...refresh,
      requests,
      omitSelected() {
        omitSelected = true;
        return refresh.refetch();
      },
      failContinuation() {
        failContinuation = true;
      },
    };
  }

  const unavailable = /The selected device is unavailable/;
  const permissionDenied = "You do not have permission to do this.";

  for (const replacement of ["Any device that fits", "Device 003 (Online)"]) {
    test(
      `blocks a missing selection until the user chooses ${replacement}`,
      async () => {
        const mock = createMockTransport({ extraDevices: 1 });
        const { devices } = await createClient(DeviceService, mock).listDevices(
          {
            organizationId: MOCK_IDS.acme,
          },
        );
        const deviceId =
          replacement === "Any device that fits"
            ? undefined
            : devices.find((device) => device.name === "Device 003")!.deviceId;
        const fixture = deviceFixture(mock);
        const dialog = await openForm(fixture.transport, fixture.queryClient);
        await chooseDevice(dialog, "build-box-1 (Online)");
        const form = within(dialog);
        const label = form.getByRole<HTMLTextAreaElement>("textbox", {
          name: "Labels",
        });
        await act(async () => {
          fireEvent.input(label, { target: { value: "team=placement" } });
        });

        await fixture.omitSelected();
        await form.findByText(unavailable);
        expect(
          form.getByRole<HTMLButtonElement>("button", { name: "Create" })
            .disabled,
        ).toBe(true);
        await act(async () => {
          fireEvent.submit(label.form!);
          fireEvent.click(form.getByRole("combobox", { name: "Device" }));
        });
        expect(
          screen.queryByRole("option", { name: "build-box-1 (Online)" }),
        ).toBeNull();
        expect(fixture.requests).toEqual([]);

        await act(async () => {
          fireEvent.click(screen.getByRole("option", { name: replacement }));
        });
        expect(form.queryByText(unavailable)).toBeNull();
        await create(dialog);

        expect(fixture.requests).toHaveLength(1);
        expect(fixture.requests[0]?.placement?.deviceId).toBe(deviceId);
        expect(fixture.requests[0]?.labels).toEqual({ team: "placement" });
      },
      DEVICE_OPTION_WAIT_MS + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
    );
  }

  test(
    "restores a selection when the device list recovers from a terminal error",
    async () => {
      const fixture = deviceFixture();
      const dialog = await openForm(fixture.transport, fixture.queryClient);
      await chooseDevice(dialog, "build-box-1 (Online)");
      const form = within(dialog);
      const submit = form.getByRole<HTMLButtonElement>("button", {
        name: "Create",
      });
      const label = form.getByRole<HTMLTextAreaElement>("textbox", {
        name: "Labels",
      });
      await act(async () => {
        fireEvent.input(label, { target: { value: "team=recovery" } });
      });

      await fixture.refetch(Code.PermissionDenied);
      await form.findByText(permissionDenied);
      expect(form.getByText(unavailable)).toBeTruthy();
      expect(submit.disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(label.form!);
      });
      expect(fixture.requests).toEqual([]);

      await fixture.refetch();
      await waitFor(() => expect(form.queryByText(unavailable)).toBeNull());
      expect(
        form.getByRole("combobox", { name: "Device" }).textContent,
      ).toContain("build-box-1 (Online)");
      expect(submit.disabled).toBe(false);
      await create(dialog);
      expect(fixture.requests).toHaveLength(1);
      expect(fixture.requests[0]?.placement?.deviceId).toBe(MOCK_IDS.buildBox);
      expect(fixture.requests[0]?.labels).toEqual({ team: "recovery" });
    },
    DEVICE_OPTION_WAIT_MS + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  // The submit handler reads the device inventory of the live query cache.
  // Each case changes the cache and clicks Create inside one `act`, so React
  // has not rendered the change and the click handler still sees the previous
  // render, where the selected device is listed and Create is enabled.
  const inventoryKey = createConnectQueryKey({
    schema: DeviceService.method.listDevices,
    cardinality: "infinite",
  });

  test(
    "sends no request when a terminal inventory error lands in the same batch as Create",
    async () => {
      const fixture = deviceFixture();
      const dialog = await openForm(fixture.transport, fixture.queryClient);
      await chooseDevice(dialog, "build-box-1 (Online)");
      const create = within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Create",
      });
      expect(create.disabled).toBe(false);

      await act(async () => {
        fixture.queryClient
          .getQueryCache()
          .findAll({ queryKey: inventoryKey })[0]!
          .setState({
            status: "error",
            fetchStatus: "idle",
            error: new ConnectError("No access", Code.PermissionDenied),
          });
        fireEvent.click(create);
      });
      await settle(60);
      expect(fixture.requests).toEqual([]);

      // The form stays usable: a recovered inventory submits the selection.
      await fixture.refetch();
      await waitFor(() => expect(create.disabled).toBe(false));
      await act(async () => {
        fireEvent.click(create);
      });
      await settle(60);
      expect(fixture.requests.map((r) => r.placement?.deviceId)).toEqual([
        MOCK_IDS.buildBox,
      ]);
    },
    DEVICE_OPTION_WAIT_MS + 6 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "sends no request when a complete inventory without the device lands in the same batch as Create",
    async () => {
      const fixture = deviceFixture();
      const dialog = await openForm(fixture.transport, fixture.queryClient);
      await chooseDevice(dialog, "build-box-1 (Online)");
      const create = within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Create",
      });

      await act(async () => {
        fixture.queryClient.setQueriesData<InfiniteData<ListDevicesResponse>>(
          { queryKey: inventoryKey },
          (data) =>
            data && {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                devices: page.devices.filter(
                  (device) => device.deviceId !== MOCK_IDS.buildBox,
                ),
              })),
            },
        );
        fireEvent.click(create);
      });
      await settle(60);
      expect(fixture.requests).toEqual([]);
    },
    DEVICE_OPTION_WAIT_MS + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "keeps a selection that a partial cached inventory does not list",
    async () => {
      const fixture = deviceFixture();
      const dialog = await openForm(fixture.transport, fixture.queryClient);
      await chooseDevice(dialog, "build-box-1 (Online)");
      const create = within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Create",
      });

      // A first page that names a later page cannot show absence.
      await act(async () => {
        fixture.queryClient.setQueriesData<InfiniteData<ListDevicesResponse>>(
          { queryKey: inventoryKey },
          (data) =>
            data && {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                nextPageToken: "later-page",
              })),
            },
        );
        fireEvent.click(create);
      });
      await settle(60);
      expect(fixture.requests.map((r) => r.placement?.deviceId)).toEqual([
        MOCK_IDS.buildBox,
      ]);
    },
    DEVICE_OPTION_WAIT_MS + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  // Even with a short first page, the device-option wait can exceed the
  // default test timeout. Remove this budget if the waits fit the default.
  test(
    "keeps a visible device usable when a later page fails",
    async () => {
      const fixture = deviceFixture();
      fixture.failContinuation();
      const dialog = await openForm(fixture.transport, fixture.queryClient);
      await within(dialog).findByText("Some devices are not shown yet.");
      await chooseDevice(dialog, "build-box-1 (Online)");
      await create(dialog);
      expect(
        fixture.requests.map((request) => request.placement?.deviceId),
      ).toEqual([MOCK_IDS.buildBox]);
    },
    DEVICE_OPTION_WAIT_MS + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "replays a submitted request with its original device and key after a terminal list error",
    async () => {
      let hold = true;
      const held = holdingTransport(["CreateSandbox"], () => hold);
      const fixture = deviceFixture(held.transport);
      const dialog = await openForm(fixture.transport, fixture.queryClient);
      await chooseDevice(dialog, "build-box-1 (Online)");
      await create(dialog);

      await fixture.refetch(Code.PermissionDenied);
      await within(dialog).findByText(permissionDenied);
      expect(within(dialog).queryByText(unavailable)).toBeNull();
      expect(
        within(dialog).getByRole("combobox", { name: "Device" }).textContent,
      ).toContain("build-box-1 (Online)");
      const [original] = held.calls.CreateSandbox!;
      await act(async () => {
        original!.settle(new ConnectError("Lost reply", Code.Unavailable));
      });
      hold = false;

      const retry = await within(dialog).findByRole<HTMLButtonElement>(
        "button",
        {
          name: "Retry original request",
        },
      );
      expect(retry.disabled).toBe(false);
      await act(async () => {
        fireEvent.click(retry);
      });
      expect(fixture.requests).toEqual([
        fixture.requests[0],
        fixture.requests[0],
      ]);
      expect(fixture.requests[0]?.placement?.deviceId).toBe(MOCK_IDS.buildBox);
    },
    DEVICE_OPTION_WAIT_MS + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "keeps a selected device through a partial refresh and transient continuation error",
    async () => {
      const startMs = Date.UTC(2027, 0, 1);
      rs.useFakeTimers({ toFake: ["Date"] });
      rs.setSystemTime(startMs);

      const mock = createMockTransport({
        devicePlacement: {
          [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
        },
      });
      const continuationToken = "after-host-1";
      const seenTokens: string[] = [];
      const requests: CreateSandboxRequest[] = [];
      let partial = false;
      let phase: "hold" | "fail" | "recover" = "hold";
      let release: (() => void) | undefined;
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "CreateSandbox") {
            requests.push(rest[3] as CreateSandboxRequest);
            return mock.unary(method, ...rest);
          }
          if (method.name !== "ListDevices") {
            return mock.unary(method, ...rest);
          }
          const input = rest[3] as { pageSize: number; pageToken: string };
          seenTokens.push(input.pageToken);
          if (input.pageToken !== "") {
            if (phase === "hold") {
              // Workaround: the console tsconfig lib lacks Promise.withResolvers.
              // Remove this wrapper when the lib target includes ES2024.
              await new Promise<void>((resolve) => {
                release = resolve;
              });
              release = undefined;
            }
            if (phase === "fail") {
              throw new ConnectError("inventory failed", Code.Internal);
            }
            const response = await mock.unary(
              method,
              rest[0],
              rest[1],
              rest[2],
              { ...input, pageToken: "" } as never,
              rest[4],
            );
            const message = response.message as ListDevicesResponse;
            return {
              ...response,
              message: {
                ...response.message,
                devices: message.devices.filter(
                  (device) => device.deviceId === MOCK_IDS.studioMac,
                ),
                nextPageToken: "",
              } as typeof response.message,
            };
          }
          const response = await mock.unary(method, ...rest);
          if (!partial) return response;
          const message = response.message as ListDevicesResponse;
          return {
            ...response,
            message: {
              ...response.message,
              devices: message.devices.filter(
                (device) => device.deviceId === MOCK_IDS.buildBox,
              ),
              nextPageToken: continuationToken,
            } as typeof response.message,
          };
        },
      };
      onFixtureTeardown(() => {
        phase = "fail";
        release?.();
      });

      const dialog = await openForm(transport, createQueryClient());
      await chooseDevice(dialog, "studio-mac (Online)");
      const form = within(dialog);
      const label = form.getByRole<HTMLTextAreaElement>("textbox", {
        name: "Labels",
      });
      await act(async () => {
        fireEvent.input(label, { target: { value: "team=qa" } });
      });
      const device = form.getByRole("combobox", { name: "Device" });
      expect(device.textContent).toContain("studio-mac (Online)");

      // The tab return refetches the stale inventory. The first page now lists
      // only build-box-1 and names another page that stays pending.
      partial = true;
      rs.setSystemTime(startMs + 11_000);
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(
        () => expect(seenTokens).toEqual(["", "", continuationToken]),
        { timeout: DEFAULT_WAIT_MS },
      );
      await waitFor(
        () => expect(form.getByText("Loading more devices")).toBeTruthy(),
        { timeout: DEFAULT_WAIT_MS },
      );
      expect(device.textContent).toContain("studio-mac (Online)");
      expect(device.getAttribute("aria-invalid")).not.toBe("true");
      expect(form.queryByText(unavailable)).toBeNull();
      const createButton = form.getByRole<HTMLButtonElement>("button", {
        name: "Create",
      });
      expect(createButton.disabled).toBe(false);

      // The continuation fails with a transient error and keeps the selection.
      phase = "fail";
      await act(async () => {
        release?.();
      });
      await waitFor(
        () =>
          expect(
            form.getByText("Some devices are not shown yet."),
          ).toBeTruthy(),
        { timeout: DEFAULT_WAIT_MS },
      );
      expect(device.textContent).toContain("studio-mac (Online)");
      expect(device.getAttribute("aria-invalid")).not.toBe("true");
      expect(form.queryByText(unavailable)).toBeNull();
      expect(createButton.disabled).toBe(false);

      // Retrying the page restores studio-mac and keeps the draft label.
      phase = "recover";
      await act(async () => {
        fireEvent.click(form.getByRole("button", { name: "Try again" }));
      });
      await waitFor(
        () =>
          expect(
            form.queryByText("Some devices are not shown yet."),
          ).toBeNull(),
        { timeout: DEFAULT_WAIT_MS },
      );
      expect(device.textContent).toContain("studio-mac (Online)");
      await create(dialog);
      expect(requests).toHaveLength(1);
      expect(requests[0]?.placement?.deviceId).toBe(MOCK_IDS.studioMac);
      expect(requests[0]?.labels).toEqual({ team: "qa" });
    },
    DEVICE_OPTION_WAIT_MS + 8 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "disambiguates a retained device against a refreshed same-named device",
    async () => {
      const startMs = Date.UTC(2027, 0, 1);
      rs.useFakeTimers({ toFake: ["Date"] });
      rs.setSystemTime(startMs);

      const mock = createMockTransport({
        devicePlacement: {
          [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
        },
      });
      const rename = (device: Device): Device => {
        const copy = clone(DeviceSchema, device);
        copy.name = "shared-host";
        return copy;
      };
      const continuationToken = "after-first-page";
      const seenTokens: string[] = [];
      const requests: CreateSandboxRequest[] = [];
      let partial = false;
      let phase: "hold" | "fail" = "hold";
      let release: (() => void) | undefined;
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "CreateSandbox") {
            requests.push(rest[3] as CreateSandboxRequest);
            return mock.unary(method, ...rest);
          }
          if (method.name !== "ListDevices") {
            return mock.unary(method, ...rest);
          }
          const input = rest[3] as { pageSize: number; pageToken: string };
          seenTokens.push(input.pageToken);
          if (input.pageToken !== "") {
            if (phase === "hold") {
              // Workaround: the console tsconfig lib lacks Promise.withResolvers.
              // Remove this wrapper when the lib target includes ES2024.
              await new Promise<void>((resolve) => {
                release = resolve;
              });
              release = undefined;
            }
            throw new ConnectError("inventory failed", Code.Internal);
          }
          const response = await mock.unary(method, ...rest);
          const message = response.message as ListDevicesResponse;
          const listed = partial ? MOCK_IDS.studioMac : MOCK_IDS.buildBox;
          return {
            ...response,
            message: {
              ...response.message,
              devices: message.devices
                .filter((device) => device.deviceId === listed)
                .map(rename),
              nextPageToken: partial ? continuationToken : "",
            } as typeof response.message,
          };
        },
      };
      onFixtureTeardown(() => {
        phase = "fail";
        release?.();
      });

      const dialog = await openForm(transport, createQueryClient());
      await chooseDevice(dialog, "shared-host (Online)");
      const form = within(dialog);
      const picker = form.getByRole("combobox", { name: "Device" });
      expect(picker.textContent).toContain("shared-host (Online)");

      // A stale tab return lists only the other same-named online device.
      partial = true;
      rs.setSystemTime(startMs + 11_000);
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(
        () => expect(seenTokens).toEqual(["", "", continuationToken]),
        { timeout: DEFAULT_WAIT_MS },
      );
      await waitFor(
        () => expect(form.getByText("Loading more devices")).toBeTruthy(),
        { timeout: DEFAULT_WAIT_MS },
      );
      const retainedLabel = `shared-host (Online) (${MOCK_IDS.buildBox})`;
      const refreshedLabel = `shared-host (Online) (${MOCK_IDS.studioMac})`;
      expect(picker.textContent).toContain(retainedLabel);
      expect(
        form.getByText(`${MOCK_IDS.buildBox.slice(-8)} · Online`),
      ).toBeTruthy();

      await act(async () => {
        fireEvent.click(picker);
      });
      const options = await screen.findAllByRole(
        "option",
        {},
        { timeout: DEFAULT_WAIT_MS },
      );
      expect(options.map((option) => option.textContent)).toEqual([
        "Any device that fits",
        refreshedLabel,
        retainedLabel,
      ]);

      await act(async () => {
        fireEvent.click(
          options.find((option) => option.textContent === refreshedLabel)!,
        );
      });
      expect(picker.textContent).toContain("shared-host (Online)");
      await create(dialog);
      expect(requests).toHaveLength(1);
      expect(requests[0]?.placement?.deviceId).toBe(MOCK_IDS.studioMac);
    },
    DEVICE_OPTION_WAIT_MS + 8 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "locks the original request after Unavailable without a reason for a selected offline device",
    async () => {
      const mock = createMockTransport();
      const requests: CreateSandboxRequest[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name !== "CreateSandbox") {
            return mock.unary(method, ...rest);
          }
          requests.push(rest[3] as CreateSandboxRequest);
          // A proxy or an older control plane sends no placement reason.
          await mock.unary(method, ...rest).catch(() => {});
          throw new ConnectError("the device is offline", Code.Unavailable);
        },
      };
      const dialog = await openForm(transport);
      await chooseDevice(dialog, "studio-mac (Offline)");
      await create(dialog);
      expect(
        await within(dialog).findByText(/The sandbox may have been created/),
      ).toBeTruthy();
      const device = within(dialog).getByRole<HTMLButtonElement>("combobox", {
        name: "Device",
      });
      expect(device.textContent).toContain("studio-mac (Offline)");
      expect(device.disabled).toBe(true);
      expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}/sandboxes`);

      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", {
            name: "Retry original request",
          }),
        );
      });
      expect(requests).toEqual([requests[0], requests[0]]);
      expect(device.disabled).toBe(true);
    },
    DEVICE_OPTION_WAIT_MS + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});
