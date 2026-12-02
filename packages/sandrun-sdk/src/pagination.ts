// SPDX-License-Identifier: Apache-2.0
import type { DescMessage, MessageInitShape } from "@bufbuild/protobuf";
import type { CallOptions } from "@connectrpc/connect";
import { SandRunError } from "./errors.ts";

/** A list request without its page token, which the iterator sets. */
export type PageRequest<Schema extends DescMessage> = Omit<
  MessageInitShape<Schema>,
  "pageToken" | "$typeName"
>;

/**
 * Iterates over every item of a list RPC. It calls the RPC with the request
 * and then with each `next_page_token` until the server returns an empty
 * token. The request's `page_size` applies to every page. The iterator
 * deep-copies the request when the caller first calls `next()`, not when it
 * creates the iterator. Changes the caller makes to the request before that
 * first `next()` apply, and later changes to the request object, its arrays
 * or its `oneof` selector have no effect on any page. The caller's request
 * object is never modified. Errors of a page
 * end the iteration with the `ConnectError` of the call. A server that
 * returns the same page token twice ends the iteration with a `SandRunError`
 * instead of looping forever.
 */
export async function* paginate<
  Request extends object,
  Response extends { nextPageToken: string },
  Item,
>(
  call: (
    request: Request & { pageToken: string },
    options?: CallOptions,
  ) => Promise<Response>,
  request: Request,
  items: (response: Response) => readonly Item[],
  options?: CallOptions,
): AsyncGenerator<Item, void, undefined> {
  // Capture point: a generator body starts at the first `next()`. The copy
  // keeps the organization, page size, filters, repeated fields and `oneof`
  // selector fixed for every page. `structuredClone` handles plain objects,
  // arrays, `bigint` values and byte arrays, which are all that a request
  // init shape holds.
  const snapshot = structuredClone(request);
  const seen = new Set<string>();
  let pageToken = "";
  for (;;) {
    const response = await call({ ...snapshot, pageToken }, options);
    yield* items(response);
    if (response.nextPageToken === "") {
      return;
    }
    if (seen.has(response.nextPageToken)) {
      throw new SandRunError("the server repeated a page token");
    }
    seen.add(response.nextPageToken);
    pageToken = response.nextPageToken;
  }
}

/** Collects every item of an async iterable into an array. */
export async function collect<T>(items: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = [];
  for await (const item of items) {
    out.push(item);
  }
  return out;
}
