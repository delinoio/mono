// SPDX-License-Identifier: Apache-2.0
import type { DescMethod } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

export const SANDBOX_DELETE_FIXTURE = "ownsand-e2e-sandbox-delete";

export enum SandboxDeleteOutcome {
  StillRunning = "still-running",
  Immediate = "immediate",
  Delayed = "delayed",
  Accepted = "accepted",
}

type PollAction = "hold" | "fail" | "settle" | "settle-on-deleted-filter";

declare global {
  interface Window {
    sandboxDeleteFixture: {
      setPollAction(action: PollAction): void;
      readCounts(): {
        deletes: number;
        detailReadsAfterDelete: number;
        deviceReads: number;
        allocatedVcpus: number;
      };
    };
  }
}

export function sandboxDeleteTransport(
  createBase: (options: MockTransportOptions) => Transport,
  outcome: SandboxDeleteOutcome,
): Transport {
  let pending = false;
  // The base mock projects DELETING for the pending sandbox before it filters
  // and pages ListSandboxes, as the control plane does.
  const base = createBase({
    sandboxDisplayState: (sandbox) =>
      pending && sandbox.sandboxId === MOCK_IDS.runningSandbox
        ? SandboxState.DELETING
        : undefined,
  });
  const sandboxClient = createClient(SandboxService, base);
  const deviceClient = createClient(DeviceService, base);
  const ids = {
    organizationId: MOCK_IDS.acme,
    sandboxId: MOCK_IDS.runningSandbox,
  };
  let pollAction: PollAction = "hold";
  let deletes = 0;
  let detailReadsAfterDelete = 0;
  let deviceReads = 0;
  let allocatedVcpus = 0;
  window.sandboxDeleteFixture = {
    setPollAction(action) {
      pollAction = action;
    },
    readCounts: () => ({
      deletes,
      detailReadsAfterDelete,
      deviceReads,
      allocatedVcpus,
    }),
  };

  async function settle() {
    await sandboxClient.deleteSandbox(ids);
    pending = false;
  }

  const { deleteSandbox, getSandbox, listSandboxes } = SandboxService.method;
  const { getDevice, listDevices } = DeviceService.method;
  const fixture = createRouterTransport((router) => {
    router.rpc(deleteSandbox, async (request) => {
      // Like the control plane, select the target by the request IDs. A wrong
      // or empty ID must not count as a delete or change the pending state,
      // so the browser assertions cannot pass for the wrong target. UUIDs
      // match case-insensitively, as in the base mock and on the server.
      if (
        request.organizationId.toLowerCase() !== ids.organizationId ||
        request.sandboxId.toLowerCase() !== ids.sandboxId
      ) {
        throw new ConnectError(
          "organization_id and sandbox_id must select the fixture sandbox",
          Code.InvalidArgument,
        );
      }
      deletes++;
      if (outcome === SandboxDeleteOutcome.Immediate) {
        await settle();
      } else if (outcome !== SandboxDeleteOutcome.StillRunning) {
        pending = true;
      }
      if (outcome !== SandboxDeleteOutcome.Accepted) {
        throw new ConnectError(
          "The delete wait expired",
          Code.DeadlineExceeded,
        );
      }
      const response = await sandboxClient.getSandbox(ids);
      if (response.sandbox) response.sandbox.state = SandboxState.DELETING;
      return { sandbox: response.sandbox };
    });
    router.rpc(getSandbox, async (request) => {
      if (deletes > 0) detailReadsAfterDelete++;
      if (pending && pollAction === "settle") await settle();
      const response = await sandboxClient.getSandbox(request);
      if (pending && response.sandbox?.sandboxId === ids.sandboxId) {
        response.sandbox.state = SandboxState.DELETING;
      }
      return response;
    });
    router.rpc(listSandboxes, async (request) => {
      if (pending && pollAction === "fail") {
        throw new ConnectError("Synthetic poll failure", Code.Internal);
      }
      if (
        pending &&
        (pollAction === "settle" ||
          (pollAction === "settle-on-deleted-filter" &&
            request.state === SandboxState.DELETED))
      ) {
        await settle();
      }
      return sandboxClient.listSandboxes(request);
    });
    // The sandbox detail page reads its device with GetDevice, the device
    // list page with ListDevices; both report the device allocation.
    router.rpc(getDevice, async (request) => {
      const response = await deviceClient.getDevice(request);
      if (response.device?.deviceId === MOCK_IDS.buildBox) {
        deviceReads++;
        allocatedVcpus = Number(
          response.device.allocation?.vcpuTotalCount ?? 0n,
        );
      }
      return response;
    });
    router.rpc(listDevices, async (request) => {
      const response = await deviceClient.listDevices(request);
      deviceReads++;
      allocatedVcpus = Number(
        response.devices.find((device) => device.deviceId === MOCK_IDS.buildBox)
          ?.allocation?.vcpuTotalCount ?? 0n,
      );
      return response;
    });
  });
  const methods = new Set<DescMethod>([
    deleteSandbox,
    getSandbox,
    listSandboxes,
    getDevice,
    listDevices,
  ]);
  return {
    ...base,
    unary(method, ...args) {
      return methods.has(method)
        ? fixture.unary(method, ...args)
        : base.unary(method, ...args);
    },
  };
}
