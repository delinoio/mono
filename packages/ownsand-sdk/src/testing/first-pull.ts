// SPDX-License-Identifier: Apache-2.0
import type { VirtualClock } from "./virtual-clock.ts";

/**
 * Waits for the first pull of a write source. `outcome` is the write turned
 * into a value: `"resolved"` or its rejection reason. A write that settles
 * before the pull fails this wait with that reason, so the runner shows the
 * original error instead of a test timeout. A write that stays pending
 * without a pull or a virtual timer fails at once. The caller must abort the
 * write in a `finally` block, because a failed wait leaves it running.
 */
export async function awaitFirstPull(
  clock: VirtualClock,
  pulled: Promise<void>,
  outcome: Promise<unknown>,
): Promise<void> {
  const early = outcome.then((result) => {
    throw result === "resolved"
      ? new Error("the write resolved before its first pull")
      : result;
  });
  await clock.run(Promise.race([pulled, early]), 0);
}
