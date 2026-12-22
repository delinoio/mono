// SPDX-License-Identifier: Apache-2.0
// The after-test hook of `test-support.tsx` disposes of the query clients that
// `renderConsole` used. The two tests below run in order: the second one reads
// what the hook did after the first one.
import { afterAll, beforeAll, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { act, cleanup, screen } from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

/** The delay of a cache GC timer with React Query's default `gcTime`. */
const GC_DELAY_MS = 5 * 60 * 1_000;

const realSetTimeout = globalThis.setTimeout;
const realClearTimeout = globalThis.clearTimeout;
const pendingGcTimers = new Set<unknown>();

beforeAll(() => {
  globalThis.setTimeout = ((
    handler: () => void,
    delay?: number,
  ): ReturnType<typeof setTimeout> => {
    const id = realSetTimeout(handler, delay);
    if (delay === GC_DELAY_MS) pendingGcTimers.add(id);
    return id;
  }) as typeof setTimeout;
  globalThis.clearTimeout = ((id: ReturnType<typeof setTimeout>) => {
    pendingGcTimers.delete(id);
    realClearTimeout(id);
  }) as typeof clearTimeout;
});

afterAll(() => {
  globalThis.setTimeout = realSetTimeout;
  globalThis.clearTimeout = realClearTimeout;
});

describe("the shared console fixture teardown", () => {
  const clients: QueryClient[] = [];
  let releaseHeld!: () => void;
  const path = `/orgs/${MOCK_IDS.acme}/snapshots`;
  const list = () => screen.findByRole("list", { name: "Snapshots" });

  /** Leaves a settled mutation and a query that is still in flight. */
  async function fillCaches(client: QueryClient) {
    await client
      .getMutationCache()
      .build(client, { mutationFn: async () => "done" })
      .execute(undefined);
    const held = new Promise<string>((resolve) => {
      releaseHeld = () => resolve("late");
    });
    void client.prefetchQuery({
      queryKey: ["held"],
      queryFn: () => held,
    });
  }

  test("leaves caches behind and reuses a client across a remount", async () => {
    const { queryClient: created } = renderConsole(path);
    await list();
    await fillCaches(created);
    const releaseCreated = releaseHeld;

    const held = holdingTransport([]);
    const injected = createQueryClient();
    cleanup();
    renderConsole(path, { queryClient: injected, transport: held.transport });
    await list();
    cleanup();
    // A second render in the same test still has the cached snapshots, so it
    // does not read them again.
    renderConsole(path, { queryClient: injected, transport: held.transport });
    await list();
    expect(held.seen.ListSnapshots).toBe(1);
    await fillCaches(injected);
    const releaseInjected = releaseHeld;
    releaseHeld = () => {
      releaseCreated();
      releaseInjected();
    };
    clients.push(created, injected);

    cleanup();
    for (const client of clients) {
      expect(client.getQueryCache().getAll()).not.toHaveLength(0);
      expect(client.getMutationCache().getAll()).not.toHaveLength(0);
    }
    expect(pendingGcTimers.size).toBeGreaterThan(0);
  });

  test("empties them and clears their GC timers, also after a late response", async () => {
    expect(clients).toHaveLength(2);
    const expectDisposed = () => {
      for (const client of clients) {
        expect(client.getQueryCache().getAll()).toHaveLength(0);
        expect(client.getMutationCache().getAll()).toHaveLength(0);
      }
      expect(pendingGcTimers.size).toBe(0);
    };
    expectDisposed();

    await act(async () => releaseHeld());
    await settle();

    expectDisposed();
  });
});
