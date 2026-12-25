// SPDX-License-Identifier: Apache-2.0
import type { Browser } from "@e2e-dev/web";
import { API_RESOURCE } from "../src/config.ts";
import { requiredEnv } from "./env.ts";

/** A user of the test issuer that the control plane trusts. */
export interface HarnessUser {
  userId: string;
  /** A signed access token that the control plane validates. */
  accessToken: string;
  /** A billing account in good standing that the user owns. */
  billingAccountName: string;
}

async function harnessUser(path: string): Promise<HarnessUser> {
  const response = await fetch(
    `${requiredEnv("OWNSAND_E2E_CONTROL_URL")}${path}`,
    { method: "POST" },
  );
  if (!response.ok) {
    throw new Error(
      `POST ${path}: ${response.status} ${await response.text()}`,
    );
  }
  return (await response.json()) as HarnessUser;
}

/**
 * A new user without an organization. Every test takes its own user, because
 * all tests share one database.
 */
export const newUser = () => harnessUser("/users");

/** The owner of the organization that has the enrolled device. */
export const deviceOwner = () => harnessUser("/users/device-owner");

function sessionItems(user: HarnessUser): [string, string][] {
  const prefix = `logto:${requiredEnv("OWNSAND_E2E_LOGTO_APP_ID")}`;
  const now = Math.floor(Date.now() / 1000);
  const encode = (value: unknown) =>
    Buffer.from(JSON.stringify(value)).toString("base64url");
  // The SDK reads the claims of a stored ID token and does not verify its
  // signature. The control plane never receives this token.
  const idToken = [
    encode({ alg: "ES384", typ: "JWT" }),
    encode({
      sub: user.userId,
      iss: `${requiredEnv("OWNSAND_E2E_LOGTO_ENDPOINT")}/oidc`,
      aud: requiredEnv("OWNSAND_E2E_LOGTO_APP_ID"),
      iat: now,
      exp: now + 3600,
    }),
    "fixture",
  ].join(".");
  const accessTokens = {
    [`@${API_RESOURCE}`]: {
      token: user.accessToken,
      scope: "ownsand:use",
      expiresAt: now + 3600,
    },
  };
  return [
    [`${prefix}:idToken`, idToken],
    [`${prefix}:accessToken`, JSON.stringify(accessTokens)],
  ];
}

/**
 * Stores a session for `user` before the first page load, as the Logto SDK
 * does after sign-in. The suite has no Logto tenant, so it does not cover the
 * sign-in redirect.
 */
export async function signIn(browser: Browser, user: HarnessUser) {
  await browser.addInitScript(
    ({ origin, items }) => {
      if (location.origin !== origin) return;
      // Seed one time, so that `switchUser` stays in effect after a reload.
      if (sessionStorage.getItem("e2e-session-seeded") !== null) return;
      sessionStorage.setItem("e2e-session-seeded", "true");
      for (const [key, value] of items) localStorage.setItem(key, value);
    },
    {
      origin: requiredEnv("OWNSAND_E2E_CONSOLE_URL"),
      items: sessionItems(user),
    },
  );
}

/** Replaces the stored session. The next page load uses it. */
export async function switchUser(browser: Browser, user: HarnessUser) {
  await browser.evaluate((items) => {
    for (const [key, value] of items) localStorage.setItem(key, value);
    return true;
  }, sessionItems(user));
}
