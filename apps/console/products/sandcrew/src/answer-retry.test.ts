// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { AnswerRetryStore } from "./answer-retry.tsx";

describe("AnswerRetryStore", () => {
  const snapshotSession = () => ({ query: undefined, updateCount: 1 });

  function idFor(
    store: AnswerRetryStore,
    org: string,
    session: string,
    request: string,
    option: string,
  ) {
    return store.attemptFor(org, session, request, option, snapshotSession)
      .clientMessageId;
  }

  test("reuses the ID and snapshot of a choice until a reply confirms it", () => {
    const store = new AnswerRetryStore();
    let updateCount = 1;
    const attempt = (option: string) =>
      store.attemptFor("org", "s1", "perm", option, () => ({
        query: undefined,
        updateCount,
      }));
    const first = attempt("allow");
    updateCount++;
    const other = attempt("reject");
    expect(other.clientMessageId).not.toBe(first.clientMessageId);
    expect(other.since.updateCount).toBe(2);
    expect(attempt("allow")).toEqual(first);
    expect(first.since.updateCount).toBe(1);
    store.confirm("org", "s1", "perm", "allow");
    expect(attempt("allow").clientMessageId).not.toBe(first.clientMessageId);
  });

  test("keeps the IDs of other organizations and sessions apart", () => {
    const store = new AnswerRetryStore();
    const id = idFor(store, "org", "s1", "perm", "allow");
    expect(idFor(store, "org2", "s1", "perm", "allow")).not.toBe(id);
    expect(idFor(store, "org", "s2", "perm", "allow")).not.toBe(id);
  });

  test("forgets the requests that the transcript no longer shows as pending", () => {
    const store = new AnswerRetryStore();
    const settled = idFor(store, "org", "s1", "perm-1", "allow");
    const pending = idFor(store, "org", "s1", "perm-2", "allow");
    const other = idFor(store, "org", "s2", "perm-1", "allow");
    store.retainPending("org", "s1", ["perm-2"]);
    expect(idFor(store, "org", "s1", "perm-1", "allow")).not.toBe(settled);
    expect(idFor(store, "org", "s1", "perm-2", "allow")).toBe(pending);
    expect(idFor(store, "org", "s2", "perm-1", "allow")).toBe(other);
  });

  test("records the accepted answer until the request is no longer pending", () => {
    const store = new AnswerRetryStore();
    let notified = 0;
    store.subscribe(() => {
      notified += 1;
    });
    idFor(store, "org", "s1", "perm-1", "allow");
    expect(store.acceptedOption("org", "s1", "perm-1")).toBeUndefined();
    store.confirm("org", "s1", "perm-1", "allow");
    expect(store.acceptedOption("org", "s1", "perm-1")).toBe("allow");
    expect(store.acceptedOption("org", "s2", "perm-1")).toBeUndefined();
    expect(notified).toBe(1);
    store.retainPending("org", "s1", ["perm-1"]);
    expect(store.acceptedOption("org", "s1", "perm-1")).toBe("allow");
    store.retainPending("org", "s1", []);
    expect(store.acceptedOption("org", "s1", "perm-1")).toBeUndefined();
    expect(notified).toBe(2);
  });

  test("keeps only one outstanding answer per request until it settles", () => {
    const store = new AnswerRetryStore();
    let notified = 0;
    store.subscribe(() => {
      notified += 1;
    });
    expect(store.pendingOption("org", "s1", "perm-1")).toBeUndefined();
    expect(store.beginAnswer("org", "s1", "perm-1", "allow")).toBe(true);
    expect(store.pendingOption("org", "s1", "perm-1")).toBe("allow");
    expect(store.pendingOption("org", "s2", "perm-1")).toBeUndefined();
    expect(store.beginAnswer("org", "s1", "perm-1", "reject")).toBe(false);
    expect(store.pendingOption("org", "s1", "perm-1")).toBe("allow");
    expect(store.beginAnswer("org", "s1", "perm-2", "allow")).toBe(true);
    expect(store.pendingOption("org", "s1", "perm-2")).toBe("allow");
    expect(notified).toBe(2);
    store.endAnswer("org", "s1", "perm-1");
    expect(store.pendingOption("org", "s1", "perm-1")).toBeUndefined();
    expect(store.pendingOption("org", "s1", "perm-2")).toBe("allow");
    expect(store.beginAnswer("org", "s1", "perm-1", "reject")).toBe(true);
    expect(store.pendingOption("org", "s1", "perm-1")).toBe("reject");
    expect(notified).toBe(4);
    store.endAnswer("org", "s1", "missing");
    expect(notified).toBe(4);
  });

  test("forgets everything on clear", () => {
    const store = new AnswerRetryStore();
    const id = idFor(store, "org", "s1", "perm", "allow");
    store.beginAnswer("org", "s1", "pending", "allow");
    store.confirm("org", "s1", "other", "allow");
    store.clear();
    expect(idFor(store, "org", "s1", "perm", "allow")).not.toBe(id);
    expect(store.acceptedOption("org", "s1", "other")).toBeUndefined();
    expect(store.pendingOption("org", "s1", "pending")).toBeUndefined();
    expect(store.beginAnswer("org", "s1", "pending", "allow")).toBe(true);
  });
});
