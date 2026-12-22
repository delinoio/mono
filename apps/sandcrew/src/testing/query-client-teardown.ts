// SPDX-License-Identifier: Apache-2.0
import type { QueryClient } from "@tanstack/react-query";

/**
 * Tracks the query clients that a test fixture creates or receives, and
 * disposes of them after the test.
 *
 * A QueryClient keeps its query and mutation caches, and a 300-second
 * garbage-collection timer for every settled entry, until it is cleared.
 * Unmounting React does none of this, so a client that a fixture leaves
 * behind retains the results of its test and its timers for the whole worker.
 */
export class QueryClientTracker {
  readonly #clients = new Set<QueryClient>();

  /** The clients that wait for disposal. */
  get size(): number {
    return this.#clients.size;
  }

  /**
   * Remembers a client that a test uses, whether the fixture created it or
   * the test injected it. Tracking a client twice is harmless, so a manual
   * unmount and remount within one test can pass the same client again.
   */
  track(client: QueryClient): QueryClient {
    this.#clients.add(client);
    return client;
  }

  /**
   * Disposes of every tracked client and forgets them. Call it after React
   * has unmounted, so that no observer starts a new fetch or schedules a
   * timer again.
   *
   * The order matters:
   * 1. `cancelQueries` settles the fetches in flight first. A held query that
   *    settles after `clear()` would otherwise schedule a new GC timer on the
   *    query that `clear()` already dropped from the cache.
   * 2. `destroy` clears the GC timer of each cached mutation. `clear()` alone
   *    only drops mutations from the cache and leaves their timers pending.
   * 3. `clear()` empties the query and mutation caches; removing a query
   *    clears its own GC timer.
   */
  async dispose(): Promise<void> {
    const clients = [...this.#clients];
    this.#clients.clear();
    for (const client of clients) {
      await client.cancelQueries();
      for (const mutation of client.getMutationCache().getAll()) {
        mutation.destroy();
      }
      client.clear();
    }
  }
}
