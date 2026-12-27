// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";

export function createRequestHolds() {
  let nextId = 0;
  const pending = new Map<
    number,
    { key: string; release: (fail: boolean) => void }
  >();

  return {
    hold(key: string, signal: AbortSignal | undefined): Promise<boolean> {
      if (signal?.aborted) {
        return Promise.reject(ConnectError.from(signal.reason, Code.Canceled));
      }

      const id = nextId++;
      return new Promise((resolve, reject) => {
        function cleanup() {
          pending.delete(id);
          signal?.removeEventListener("abort", abort);
        }

        function abort() {
          cleanup();
          reject(ConnectError.from(signal?.reason, Code.Canceled));
        }

        pending.set(id, {
          key,
          release(fail) {
            cleanup();
            resolve(fail);
          },
        });
        signal?.addEventListener("abort", abort, { once: true });
      });
    },
    active() {
      return Array.from(pending, ([id, { key }]) => ({ id, key }));
    },
    release(id: number, fail = false) {
      const hold = pending.get(id);
      if (hold === undefined) throw new Error(`No pending request ${id}.`);
      hold.release(fail);
    },
  };
}
