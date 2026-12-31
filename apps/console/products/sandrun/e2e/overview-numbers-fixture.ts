// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  DeviceState,
  RequestState,
  RunnerState,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";

export const OVERVIEW_NUMBERS_FIXTURE = "sandrun-e2e-overview-numbers";

declare global {
  interface Window {
    sandrunOverviewNumberReads?: { capacity: number; queue: number };
  }
}

export function overviewNumbersFixture(base: Transport): Transport {
  const reads = { capacity: 0, queue: 0 };
  window.sandrunOverviewNumberReads = reads;
  const fixture = createRouterTransport((router) => {
    router.service(WorkService, {
      getCapacity() {
        reads.capacity++;
        return {
          devices: [
            {
              ownsandDeviceId: "capacity-fixture",
              name: "capacity-fixture",
              state: DeviceState.ONLINE,
              hostOs: "linux",
              arch: "amd64",
              limits: {
                vcpuCount: 2048,
                memoryMib: 8192n,
                diskGib: 9007199254740993n,
                vcpuOvercommitPercent: 1000,
              },
              effectiveVcpuLimit: 20480n,
              allocation: {
                vcpuCount: 1024n,
                memoryMib: 4096n,
                diskGib: 1234n,
              },
              runners: [
                { state: RunnerState.BUSY, count: 1000 },
                { state: RunnerState.WARM, count: 1 },
              ],
              delegatedRunners: [
                { state: RunnerState.BUSY, count: 1000 },
                { state: RunnerState.WARM, count: 1 },
              ],
            },
          ],
        };
      },
      async *watchQueue(
        _request,
        { signal },
      ): AsyncIterable<MessageInitShape<typeof WatchQueueResponseSchema>> {
        reads.queue++;
        for (let index = 0; index < 1000; index++) {
          yield {
            event: {
              case: "request",
              value: {
                requestId: `request-${index}`,
                state: RequestState.QUEUED,
              },
            },
          };
          yield {
            event: {
              case: "runner",
              value: { runnerId: `runner-${index}`, state: RunnerState.BUSY },
            },
          };
        }
        yield { event: { case: "snapshotComplete", value: {} } };
        if (!signal.aborted) {
          await new Promise<void>((resolve) => {
            signal.addEventListener("abort", () => resolve(), { once: true });
          });
        }
      },
    });
  });

  return {
    unary: (method, ...args) =>
      (method.parent === WorkService &&
      method.name === WorkService.method.getCapacity.name
        ? fixture
        : base
      ).unary(method, ...args),
    stream: (method, ...args) =>
      (method.parent === WorkService &&
      method.name === WorkService.method.watchQueue.name
        ? fixture
        : base
      ).stream(method, ...args),
  };
}
