// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { expect, test } from "@rstest/core";
import { heldRead } from "../e2e/ownsand-capacity-fixture.ts";

async function settled(read: Promise<never>) {
  // A settled read wins over a timer; a held read loses to it.
  return Promise.race([
    read.then(
      () => "resolved" as const,
      (error: unknown) => error,
    ),
    new Promise<"held">((resolve) => setTimeout(() => resolve("held"), 0)),
  ]);
}

test("rejects a held capacity read at once when its signal is already aborted", async () => {
  const controller = new AbortController();
  controller.abort();

  const result = await settled(heldRead(controller.signal));

  expect(result).toBeInstanceOf(ConnectError);
  expect((result as ConnectError).code).toBe(Code.Canceled);
  expect((result as ConnectError).rawMessage).toBe(
    "Held capacity read canceled",
  );
});

test("rejects a held capacity read with the same result when its signal aborts later", async () => {
  const controller = new AbortController();
  const read = heldRead(controller.signal);
  expect(await settled(read)).toBe("held");

  controller.abort();

  const result = await read.then(
    () => "resolved" as const,
    (error: unknown) => error,
  );
  expect(result).toBeInstanceOf(ConnectError);
  expect((result as ConnectError).code).toBe(Code.Canceled);
  expect((result as ConnectError).rawMessage).toBe(
    "Held capacity read canceled",
  );
});

test("keeps a held capacity read pending while its signal is live", async () => {
  const controller = new AbortController();
  const live = heldRead(controller.signal);
  const noSignal = heldRead(undefined);

  expect(await settled(live)).toBe("held");
  expect(await settled(noSignal)).toBe("held");

  // Settle the pending reads so the test leaves no dangling promises.
  controller.abort();
  await expect(live).rejects.toBeInstanceOf(ConnectError);
});
