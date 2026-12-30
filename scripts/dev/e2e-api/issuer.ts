// SPDX-License-Identifier: Apache-2.0
import { generateKeyPairSync, randomUUID, sign } from "node:crypto";
import { once } from "node:events";
import { createServer } from "node:http";
import { setTimeout as delay } from "node:timers/promises";

export const consoles = ["accounts", "sandrun", "sandcrew", "ownsand"] as const;
export type ConsoleName = (typeof consoles)[number];
export const appId = "e2e-console";

export async function startIssuer(
  resources: AsyncDisposableStack,
  app: ConsoleName,
  users?: string,
  machineToken?: string,
) {
  const { privateKey, publicKey } = generateKeyPairSync("ec", {
    namedCurve: "P-256",
  });
  const kid = randomUUID();
  const jwks = {
    keys: [
      { ...publicKey.export({ format: "jwk" }), kid, alg: "ES256", use: "sig" },
    ],
  };
  const scope = app === "accounts" ? "accounts:billing" : `${app}:use`;
  const resource = `https://${app}.api.delino.io`;
  const encode = (value: unknown) =>
    Buffer.from(JSON.stringify(value)).toString("base64url");
  let nextUserAt = 0;
  async function newUser() {
    // SandCrew browser cases share a loopback address limited to two RPCs
    // per second. Pace provisioning until cases have separate addresses.
    if (app === "sandcrew") {
      const start = Math.max(Date.now(), nextUserAt);
      nextUserAt = start + 2500;
      await delay(start - Date.now());
    }
    let user: Record<string, string> = { userId: `e2e-user-${randomUUID()}` };
    if (users) {
      const response = await fetch(users, {
        method: "POST",
        signal: AbortSignal.timeout(5000),
      });
      if (!response.ok) throw new Error(`Provision user: ${response.status}`);
      user = (await response.json()) as Record<string, string>;
    }
    const now = Math.floor(Date.now() / 1000);
    const claims = {
      sub: user.userId,
      iss: `${origin}/oidc`,
      iat: now,
      exp: now + 3600,
    };
    const data = `${encode({ alg: "ES256", typ: "at+jwt", kid })}.${encode({ ...claims, aud: resource, client_id: appId, scope: `openid ${scope}` })}`;
    const signature = sign("sha256", Buffer.from(data), {
      key: privateKey,
      dsaEncoding: "ieee-p1363",
    });
    const accessToken = `${data}.${signature.toString("base64url")}`;
    const idToken = `${encode({ alg: "ES256", typ: "JWT" })}.${encode({ ...claims, aud: appId })}.fixture`;
    const items = [
      [`logto:${appId}:idToken`, idToken],
      [
        `logto:${appId}:accessToken`,
        JSON.stringify({
          [`@${resource}`]: {
            token: accessToken,
            scope,
            expiresAt: claims.exp,
          },
        }),
      ],
    ];
    return {
      ...user,
      userId: user.userId,
      billingAccountId: user.billingAccountId,
      organizationId: user.organizationId,
      accessToken,
      items,
    };
  }
  let owner: Awaited<ReturnType<typeof newUser>> | undefined;
  const server = createServer(async (request, response) => {
    response.setHeader("Content-Type", "application/json");
    try {
      switch (`${request.method} ${request.url}`) {
        case "GET /oidc/jwks":
          return response.end(JSON.stringify(jwks));
        case "POST /users":
          return response.end(JSON.stringify(await newUser()));
        case "POST /users/device-owner":
          if (owner) return response.end(JSON.stringify(owner));
          break;
        case "POST /oidc/token":
          if (machineToken)
            return response.end(
              JSON.stringify({
                access_token: machineToken,
                token_type: "Bearer",
                expires_in: 3600,
              }),
            );
          break;
      }
      response.writeHead(404).end();
    } catch {
      response.writeHead(500).end();
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  resources.use(server);
  const address = server.address();
  if (!address || typeof address === "string")
    throw new Error("No issuer address");
  const origin = `http://127.0.0.1:${address.port}`;
  return {
    origin,
    async deviceOwner() {
      owner = await newUser();
      return owner;
    },
  };
}
