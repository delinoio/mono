// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  readStoredSessionIdentity,
  shouldReloadForStorageEvent,
} from "./session-storage.ts";

const appId = "console-fixture";
const key = `logto:${appId}:idToken`;

function idToken(claims = {}) {
  const payload = Buffer.from(
    JSON.stringify({
      iss: "https://logto.test/oidc",
      sub: "fixture-user",
      aud: appId,
      iat: 1000,
      exp: 2000,
      ...claims,
    }),
  ).toString("base64url");
  return `eyJhbGciOiJSUzI1NiJ9.${payload}.signature`;
}

const original = idToken();
const refreshed = idToken({ iat: 2001, exp: 3001 });

function change(values: StorageEventInit = {}) {
  return new StorageEvent("storage", {
    key,
    oldValue: original,
    newValue: refreshed,
    storageArea: localStorage,
    ...values,
  });
}

beforeEach(() => localStorage.setItem(key, original));
afterEach(() => {
  rs.restoreAllMocks();
  localStorage.clear();
});

test("keeps a session when another tab refreshes its ID token", () => {
  const identity = readStoredSessionIdentity(key, appId);
  expect(identity?.subject).toBe("fixture-user");
  localStorage.setItem(key, refreshed);
  expect(shouldReloadForStorageEvent(change(), key, appId, identity)).toBe(
    false,
  );
  localStorage.setItem(key, idToken({ iat: 2002, exp: 3002 }));
  expect(shouldReloadForStorageEvent(change(), key, appId, identity)).toBe(
    false,
  );
});

test.each([
  ["a storage clear", { key: null }],
  ["an ID token removal", { newValue: null }],
  ["an ID token addition", { oldValue: null }],
  ["a malformed previous token", { oldValue: "broken" }],
  ["a malformed replacement", { newValue: "header.bad.signature" }],
  ["a missing subject", { newValue: idToken({ sub: undefined }) }],
  ["a different subject", { newValue: idToken({ sub: "different-user" }) }],
  ["a different issuer", { newValue: idToken({ iss: "https://other.test" }) }],
  ["a different application", { newValue: idToken({ aud: "different-app" }) }],
] as const)("reloads for %s", (_reason, values) => {
  const identity = readStoredSessionIdentity(key, appId);
  expect(
    shouldReloadForStorageEvent(change(values), key, appId, identity),
  ).toBe(true);
});

test("reloads if the event, current storage or tab cannot confirm continuity", () => {
  const identity = readStoredSessionIdentity(key, appId);
  expect(
    shouldReloadForStorageEvent(
      change({ storageArea: sessionStorage }),
      key,
      appId,
      identity,
    ),
  ).toBe(true);
  expect(shouldReloadForStorageEvent(change(), key, appId, undefined)).toBe(
    true,
  );
  localStorage.setItem(key, idToken({ sub: "different-user" }));
  expect(shouldReloadForStorageEvent(change(), key, appId, identity)).toBe(
    true,
  );
  rs.spyOn(window.localStorage, "getItem").mockImplementation(() => {
    throw new Error("Storage unavailable");
  });
  expect(readStoredSessionIdentity(key, appId)).toBeUndefined();
  expect(shouldReloadForStorageEvent(change(), key, appId, identity)).toBe(
    true,
  );
});

test("ignores updates outside this app's ID token key", () => {
  const identity = readStoredSessionIdentity(key, appId);
  expect(
    shouldReloadForStorageEvent(
      change({ key: `logto:${appId}:accessToken` }),
      key,
      appId,
      identity,
    ),
  ).toBe(false);
});
