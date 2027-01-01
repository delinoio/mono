// SPDX-License-Identifier: Apache-2.0
// Removing the last device that holds an unexported snapshot deletes that
// snapshot record and the templates that reference it immediately, even while
// the device is offline. Both the danger zone and the confirmation must warn
// about that loss before the user confirms, separately from the later machine
// cleanup, and the post-removal lists keep only the exported snapshot and its
// template.
import { create, isMessage } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import {
  Arch,
  GuestOs,
  HostOs,
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import type { RemoveDeviceRequest } from "@delino/ownsand-protos/v1/device_pb";
import {
  ListSnapshotsResponseSchema,
  ListTemplatesResponseSchema,
  SnapshotSchema,
  TemplateSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const DEVICE_NAME = "studio-mac";
const DETAIL_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.studioMac}`;
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const LOCAL_SNAPSHOT = "0193a000-0000-7000-8000-0000000000f1";
const EXPORTED_SNAPSHOT = "0193a000-0000-7000-8000-0000000000f2";
const LOCAL_TEMPLATE = "0193a000-0000-7000-8000-0000000000f3";
const EXPORTED_TEMPLATE = "0193a000-0000-7000-8000-0000000000f4";
const LOCAL_TEMPLATE_NAME = "local-only-template";
const EXPORTED_TEMPLATE_NAME = "exported-control-template";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A fake control plane whose snapshots and templates follow the documented
 * device-removal rule. The seeded offline studio-mac device holds one
 * unexported snapshot and an exported control, each referenced by a template.
 */
function removalSnapshotTransport() {
  const base = createMockTransport({ userId: ADMIN });
  const createTime = timestampFromDate(new Date("2026-12-28T00:00:00.000Z"));
  const snapshot = (snapshotId: string, exportState: SnapshotExportState) =>
    create(SnapshotSchema, {
      snapshotId,
      organizationId: MOCK_IDS.acme,
      sourceSandboxId: MOCK_IDS.unreachableSandbox,
      deviceId: MOCK_IDS.studioMac,
      state: SnapshotState.READY,
      exportState,
      guestOs: GuestOs.LINUX,
      hostOs: HostOs.MACOS,
      arch: Arch.ARM64,
      resources: { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
      sizeBytes: 3n * 1024n ** 3n,
      createTime,
    });
  const template = (templateId: string, name: string, snapshotId: string) =>
    create(TemplateSchema, {
      templateId,
      organizationId: MOCK_IDS.acme,
      name,
      snapshotId,
      createTime,
    });
  let snapshots = [
    snapshot(LOCAL_SNAPSHOT, SnapshotExportState.NOT_EXPORTED),
    snapshot(EXPORTED_SNAPSHOT, SnapshotExportState.EXPORTED),
  ];
  let templates = [
    template(LOCAL_TEMPLATE, LOCAL_TEMPLATE_NAME, LOCAL_SNAPSHOT),
    template(EXPORTED_TEMPLATE, EXPORTED_TEMPLATE_NAME, EXPORTED_SNAPSHOT),
  ];
  const calls: string[] = [];
  const transport: Transport = {
    ...base,
    async unary(method, ...rest) {
      calls.push(method.name);
      if (method.name === "RemoveDevice") {
        const request = rest[3] as RemoveDeviceRequest;
        const response = await base.unary(method, ...rest);
        if (request.deviceId === MOCK_IDS.studioMac) {
          const dropped = new Set(
            snapshots
              .filter(
                (row) =>
                  row.deviceId === request.deviceId &&
                  row.exportState !== SnapshotExportState.EXPORTED,
              )
              .map((row) => row.snapshotId),
          );
          snapshots = snapshots.filter((row) => !dropped.has(row.snapshotId));
          templates = templates.filter((row) => !dropped.has(row.snapshotId));
          for (const row of snapshots) {
            if (row.deviceId === request.deviceId) row.deviceId = "";
          }
        }
        return response;
      }
      const response = await base.unary(method, ...rest);
      if (
        method.name === "ListSnapshots" &&
        isMessage(response.message, ListSnapshotsResponseSchema)
      ) {
        response.message.snapshots.splice(
          0,
          response.message.snapshots.length,
          ...snapshots,
        );
        response.message.nextPageToken = "";
        return response;
      }
      if (
        method.name === "ListTemplates" &&
        isMessage(response.message, ListTemplatesResponseSchema)
      ) {
        response.message.templates.splice(
          0,
          response.message.templates.length,
          ...templates,
        );
        response.message.nextPageToken = "";
        return response;
      }
      return response;
    },
  };
  return {
    transport,
    calls,
    snapshots: () => snapshots,
    templates: () => templates,
  };
}

test("warns about immediate snapshot and template loss before removing an offline device", async () => {
  const { transport, calls, snapshots, templates } = removalSnapshotTransport();
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport,
    userId: ADMIN,
  });

  const snapshotList = await screen.findByRole(
    "list",
    { name: "Snapshots" },
    WAIT,
  );
  expect(within(snapshotList).getAllByRole("listitem")).toHaveLength(2);
  expect(within(snapshotList).getByText("Only on its device")).toBeTruthy();
  expect(within(snapshotList).getByText("Exported")).toBeTruthy();
  await waitFor(
    () =>
      expect(screen.getByRole("radio", { name: "Templates (2)" })).toBeTruthy(),
    WAIT,
  );
  fireEvent.click(screen.getByRole("radio", { name: "Templates (2)" }));
  const templateList = await screen.findByRole(
    "list",
    { name: "Templates" },
    WAIT,
  );
  expect(within(templateList).getAllByRole("listitem")).toHaveLength(2);
  expect(within(templateList).getByText(LOCAL_TEMPLATE_NAME)).toBeTruthy();
  expect(within(templateList).getByText(EXPORTED_TEMPLATE_NAME)).toBeTruthy();

  fireEvent.click(await screen.findByRole("link", { name: "Devices" }, WAIT));
  fireEvent.click(await screen.findByRole("link", { name: DEVICE_NAME }, WAIT));
  await waitFor(() => expect(window.location.pathname).toBe(DETAIL_PATH), WAIT);
  expect(
    (await screen.findAllByText("Offline", {}, WAIT)).length,
  ).toBeGreaterThan(0);

  const removeHeading = await screen.findByRole(
    "heading",
    { name: "Remove device" },
    WAIT,
  );
  const dangerZone = removeHeading.closest("section");
  expect(dangerZone).not.toBeNull();
  const dangerText = dangerZone!.textContent ?? "";
  expect(dangerText).toContain(
    "immediately deletes unexported snapshots with no remaining copy and the templates that reference them",
  );
  expect(dangerText).toContain("even while the device is offline");
  expect(dangerText).toContain(
    "deletes the remaining local data if it reconnects within 1 year",
  );
  expect(dangerText).toContain("ownsand-agent reset --yes");

  fireEvent.click(screen.getByRole("button", { name: "Remove device" }));
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  const dialogText = dialog.textContent ?? "";
  expect(dialogText).toContain(
    "unexported snapshots with no remaining copy and the templates that reference them",
  );
  expect(dialogText).toContain("deleted immediately");
  expect(dialogText).toContain("Even while the device is offline");

  fireEvent.click(
    within(dialog).getByRole("button", { name: "Remove device" }),
  );
  await waitFor(
    () => expect(window.location.pathname).toBe(DEVICES_PATH),
    WAIT,
  );
  const removeIndex = calls.indexOf("RemoveDevice");
  expect(removeIndex).toBeGreaterThanOrEqual(0);

  // The post-removal reads keep only the exported snapshot and its template.
  expect(snapshots()).toHaveLength(1);
  expect(snapshots()[0]?.snapshotId).toBe(EXPORTED_SNAPSHOT);
  expect(snapshots()[0]?.deviceId).toBe("");
  expect(templates()).toHaveLength(1);
  expect(templates()[0]?.templateId).toBe(EXPORTED_TEMPLATE);

  fireEvent.click(await screen.findByRole("link", { name: "Snapshots" }, WAIT));
  const remainingSnapshots = await screen.findByRole(
    "list",
    { name: "Snapshots" },
    WAIT,
  );
  await waitFor(
    () =>
      expect(within(remainingSnapshots).getAllByRole("listitem")).toHaveLength(
        1,
      ),
    WAIT,
  );
  expect(within(remainingSnapshots).getByText("Exported")).toBeTruthy();
  expect(
    within(remainingSnapshots).queryByText("Only on its device"),
  ).toBeNull();
  await waitFor(
    () =>
      expect(calls.slice(removeIndex + 1).includes("ListSnapshots")).toBe(true),
    WAIT,
  );
  await waitFor(
    () =>
      expect(screen.getByRole("radio", { name: "Templates (1)" })).toBeTruthy(),
    WAIT,
  );
  fireEvent.click(screen.getByRole("radio", { name: "Templates (1)" }));
  const remainingTemplates = await screen.findByRole(
    "list",
    { name: "Templates" },
    WAIT,
  );
  await waitFor(
    () =>
      expect(within(remainingTemplates).getAllByRole("listitem")).toHaveLength(
        1,
      ),
    WAIT,
  );
  expect(
    within(remainingTemplates).getByText(EXPORTED_TEMPLATE_NAME),
  ).toBeTruthy();
  expect(
    within(remainingTemplates).queryByText(LOCAL_TEMPLATE_NAME),
  ).toBeNull();
  await waitFor(
    () =>
      expect(calls.slice(removeIndex + 1).includes("ListTemplates")).toBe(true),
    WAIT,
  );
}, 30_000);
