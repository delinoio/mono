// SPDX-License-Identifier: Apache-2.0
import {
  clone,
  create,
  type DescMessage,
  type MessageInitShape,
} from "@bufbuild/protobuf";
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
 * reads the request through the request message `schema` when the caller
 * first calls `next()`, not when it creates the iterator, and keeps the
 * result as a message copy. The read honors every accessor of the init shape,
 * including getters that a class prototype defines, as the unary call does.
 * Changes the caller makes to the request before that first `next()` apply,
 * and later changes to the request object, its arrays or its `oneof`
 * selector have no effect on any page. Each page call receives its own deep
 * copy of that message, so writes by `call` or a client interceptor do not
 * change later pages. The caller's request object is never modified. Errors of a page end the iteration with the `ConnectError` of
 * the call. A server that returns the same page token twice ends the
 * iteration with a `SandRunError` instead of looping forever.
 */
export async function* paginate<
  Schema extends DescMessage,
  Response extends { nextPageToken: string },
  Item,
>(
  schema: Schema,
  call: (
    request: MessageInitShape<Schema> & { pageToken: string },
    options?: CallOptions,
  ) => Promise<Response>,
  request: PageRequest<Schema>,
  items: (response: Response) => readonly Item[],
  options?: CallOptions,
): AsyncGenerator<Item, void, undefined> {
  // Capture point: a generator body starts at the first `next()`. Building
  // the message from the init shape reads every field, including inherited
  // getters, which `structuredClone` would drop. The copy keeps the
  // organization, page size, filters, repeated fields and `oneof` selector
  // fixed for every page. `create` returns a message instance as it is, so
  // the explicit `clone` also detaches a caller's message from the snapshot.
  const snapshot = clone(
    schema,
    create(schema, request as MessageInitShape<Schema>),
  );
  const seen = new Set<string>();
  let pageToken = "";
  for (;;) {
    // A new deep copy for each page: `call` and client interceptors can write
    // into nested arrays and selectors, which must not reach the snapshot.
    const response = await call(
      { ...clone(schema, snapshot), pageToken } as MessageInitShape<Schema> & {
        pageToken: string;
      },
      options,
    );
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
