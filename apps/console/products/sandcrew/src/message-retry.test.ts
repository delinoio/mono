// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  MessageRetryStore,
  type MessageSendAttempt,
} from "./message-retry.tsx";

function attempt(clientMessageId: string): MessageSendAttempt {
  return {
    clientMessageId,
    since: { query: undefined, updateCount: undefined },
    submittedSequence: 0n,
    submittedRevision: 0,
    submittedVisit: Symbol("visit"),
  };
}

describe("MessageRetryStore", () => {
  test("keeps attempts apart by organization, session and message text", () => {
    const store = new MessageRetryStore();
    const first = attempt("id-1");
    store.set("org", "s1", "Explain the fix", first);
    expect(store.get("org", "s1", "Explain the fix")).toBe(first);
    expect(store.get("org2", "s1", "Explain the fix")).toBeUndefined();
    expect(store.get("org", "s2", "Explain the fix")).toBeUndefined();
    expect(store.get("org", "s1", "Other text")).toBeUndefined();
  });

  test("replaces and deletes only the matching message attempt", () => {
    const store = new MessageRetryStore();
    const first = attempt("id-1");
    const replacement = attempt("id-2");
    const other = attempt("id-3");
    store.set("org", "s1", "First", first);
    store.set("org", "s1", "Second", other);
    store.set("org", "s1", "First", replacement);
    expect(store.get("org", "s1", "First")).toBe(replacement);
    expect(store.get("org", "s1", "Second")).toBe(other);
    store.delete("org", "s1", "First");
    expect(store.get("org", "s1", "First")).toBeUndefined();
    expect(store.get("org", "s1", "Second")).toBe(other);
  });

  test("forgets every attempt on clear", () => {
    const store = new MessageRetryStore();
    store.set("org", "s1", "First", attempt("id-1"));
    store.set("org", "s2", "Second", attempt("id-2"));
    store.clear();
    expect(store.get("org", "s1", "First")).toBeUndefined();
    expect(store.get("org", "s2", "Second")).toBeUndefined();
  });
});
