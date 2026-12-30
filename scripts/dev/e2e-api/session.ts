// SPDX-License-Identifier: Apache-2.0
import { expect } from "e2e";

export function requiredEnv(name: string): string {
  const value = process.env[name];
  if (!value)
    throw new Error(
      `${name} is not set. Run pnpm test:e2e:api from the repository root.`,
    );
  return value;
}

type Session = { origin: string; items: string[][] };

export async function newUser(
  path: "/users" | "/users/device-owner" = "/users",
) {
  const response = await fetch(`${requiredEnv("E2E_LOGTO_ENDPOINT")}${path}`, {
    method: "POST",
  });
  if (!response.ok) throw new Error(`POST ${path}: ${response.status}`);
  return (await response.json()) as {
    accessToken: string;
    items: string[][];
    billingAccountName?: string;
    billingControl?: string;
    organizationId?: string;
  };
}

export async function signIn(
  browser: {
    addInitScript(
      script: (session: Session) => void,
      session: Session,
    ): Promise<void>;
  },
  user: { items: string[][] },
) {
  await browser.addInitScript(
    ({ origin, items }) => {
      if (
        location.origin !== origin ||
        sessionStorage.getItem("e2e-session-seeded")
      )
        return;
      sessionStorage.setItem("e2e-session-seeded", "true");
      for (const [key, value] of items) localStorage.setItem(key, value);
    },
    { origin: requiredEnv("E2E_CONSOLE_URL"), items: user.items },
  );
}

export function productRequest(
  product: "sandrun" | "ownsand",
  accessToken: string,
  method: string,
  body: object,
) {
  return fetch(`${requiredEnv("E2E_API_URL")}/delino.${product}.v1.${method}`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "Connect-Protocol-Version": "1",
      Authorization: `Bearer ${accessToken}`,
    },
    body: JSON.stringify(body),
  });
}

export async function expectUnregisteredProductMethod(
  product: "sandrun" | "ownsand",
  accessToken: string,
  method: string,
) {
  const response = await productRequest(product, accessToken, method, {});
  // A registered RPC can also return 404, but its Connect error is JSON.
  expect(response.status).toBe(404);
  expect(response.headers.get("content-type")?.split(";")[0]).toBe(
    "text/plain",
  );
}
