// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { AnswerRetryStore } from "./answer-retry.tsx";

describe("AnswerRetryStore", () => {
  test("reuses the ID of a choice until a reply confirms it", () => {
    const store = new AnswerRetryStore();
    const first = store.idFor("org", "s1", "perm", "allow");
    expect(store.idFor("org", "s1", "perm", "allow")).toBe(first);
    expect(store.idFor("org", "s1", "perm", "reject")).not.toBe(first);
    store.confirm("org", "s1", "perm", "allow");
    expect(store.idFor("org", "s1", "perm", "allow")).not.toBe(first);
  });

  test("keeps the IDs of other organizations and sessions apart", () => {
    const store = new AnswerRetryStore();
    const id = store.idFor("org", "s1", "perm", "allow");
    expect(store.idFor("org2", "s1", "perm", "allow")).not.toBe(id);
    expect(store.idFor("org", "s2", "perm", "allow")).not.toBe(id);
  });

  test("forgets the requests that the transcript no longer shows as pending", () => {
    const store = new AnswerRetryStore();
    const settled = store.idFor("org", "s1", "perm-1", "allow");
    const pending = store.idFor("org", "s1", "perm-2", "allow");
    const other = store.idFor("org", "s2", "perm-1", "allow");
    store.retainPending("org", "s1", ["perm-2"]);
    expect(store.idFor("org", "s1", "perm-1", "allow")).not.toBe(settled);
    expect(store.idFor("org", "s1", "perm-2", "allow")).toBe(pending);
    expect(store.idFor("org", "s2", "perm-1", "allow")).toBe(other);
  });

  test("records the accepted answer until the request is no longer pending", () => {
    const store = new AnswerRetryStore();
    let notified = 0;
    store.subscribe(() => {
      notified += 1;
    });
    store.idFor("org", "s1", "perm-1", "allow");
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
    const id = store.idFor("org", "s1", "perm", "allow");
    store.beginAnswer("org", "s1", "pending", "allow");
    store.confirm("org", "s1", "other", "allow");
    store.clear();
    expect(store.idFor("org", "s1", "perm", "allow")).not.toBe(id);
    expect(store.acceptedOption("org", "s1", "other")).toBeUndefined();
    expect(store.pendingOption("org", "s1", "pending")).toBeUndefined();
    expect(store.beginAnswer("org", "s1", "pending", "allow")).toBe(true);
  });
});
