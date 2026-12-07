// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import {
  OrganizationService,
  type UpdateOrganizationSettingsRequest,
} from "@delino/sandrun-protos/v1/organization_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";
import { createMockTransport as createCredentialMock } from "./credential-mock.ts";

const SETTINGS_FIXTURE = "sandrun-e2e-settings-limit";
export const HOLD_SETTINGS_UPDATE = "sandrun-e2e-hold-settings-update";
/**
 * Makes the read that follows a settings save return what the control plane
 * answered before the save committed, as an overlapping read that started
 * earlier and arrives late does.
 */
export const STALE_READ_AFTER_SETTINGS_UPDATE =
  "sandrun-e2e-stale-read-after-settings-update";
const getOrganization = OrganizationService.method.getOrganization;
const updateSettings = OrganizationService.method.updateOrganizationSettings;

declare global {
  interface Window {
    sandrunReleaseSettingsUpdate?: () => void;
    sandrunSettingsUpdates?: {
      settings: { maxDevSessionsPerUser?: number };
      paths: string[];
    }[];
  }
}

export function createMockTransport(options?: MockTransportOptions): Transport {
  const base = createCredentialMock(options);
  const initial = sessionStorage.getItem(SETTINGS_FIXTURE);
  if (initial === null) return base;

  const updates: NonNullable<Window["sandrunSettingsUpdates"]> = [];
  window.sandrunSettingsUpdates = updates;
  const seeded = createClient(
    OrganizationService,
    base,
  ).updateOrganizationSettings({
    organizationId: MOCK_IDS.globex,
    settings: { maxDevSessionsPerUser: Number(initial) },
    updateMask: { paths: ["max_dev_sessions_per_user"] },
  });
  let staleRead: Promise<unknown> | undefined;
  return {
    ...base,
    async unary(method, ...args) {
      await seeded;
      if (
        method.name === getOrganization.name &&
        staleRead !== undefined &&
        sessionStorage.getItem(STALE_READ_AFTER_SETTINGS_UPDATE) !== null
      ) {
        const answer = staleRead;
        staleRead = undefined;
        // The stale answer is the reply of a GetOrganization call.
        return (await answer) as never;
      }
      if (method.name === updateSettings.name) {
        if (sessionStorage.getItem(STALE_READ_AFTER_SETTINGS_UPDATE) !== null) {
          // Answer the read before the save commits, then return it later.
          const { organizationId } =
            args[3] as UpdateOrganizationSettingsRequest;
          staleRead = base.unary(
            getOrganization,
            args[0],
            args[1],
            args[2],
            { organizationId },
            args[4],
          );
          await staleRead;
        }
        const request = args[3] as UpdateOrganizationSettingsRequest;
        const limit = request.settings?.maxDevSessionsPerUser;
        updates.push({
          settings: limit === undefined ? {} : { maxDevSessionsPerUser: limit },
          paths: request.updateMask?.paths ?? [],
        });
        if (sessionStorage.getItem(HOLD_SETTINGS_UPDATE) !== null) {
          await new Promise<void>((resolve) => {
            window.sandrunReleaseSettingsUpdate = resolve;
          });
          delete window.sandrunReleaseSettingsUpdate;
        }
      }
      return base.unary(method, ...args);
    },
  };
}
