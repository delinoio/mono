// SPDX-License-Identifier: FSL-1.1-ALv2
import { base64url } from "./drafts.js";

const flowKey = "lino.share.flow";
const resource = "https://lino.api.delino.io";
const redirectURI = () => location.origin + "/share/";
const random = () => base64url(crypto.getRandomValues(new Uint8Array(32)));

export class RateLimitError extends Error {}

export function forgetFlow() {
  sessionStorage.removeItem(flowKey);
}

export async function authorizationURL({ logtoEndpoint, appId }, handle) {
  const verifier = random();
  const state = random();
  const challenge = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(verifier),
  );
  const url = new URL("/oidc/auth", logtoEndpoint);
  url.search = new URLSearchParams({
    response_type: "code",
    client_id: appId,
    redirect_uri: redirectURI(),
    resource,
    scope: "openid lino:share",
    state,
    code_challenge_method: "S256",
    code_challenge: base64url(new Uint8Array(challenge)),
  });
  sessionStorage.setItem(
    flowKey,
    JSON.stringify({
      state,
      verifier,
      handle,
      logtoEndpoint,
      appId,
      expires: Date.now() + 600000,
    }),
  );
  return url;
}

function request(url, options) {
  return fetch(url, {
    ...options,
    credentials: "omit",
    redirect: "error",
    cache: "no-store",
    referrerPolicy: "no-referrer",
    signal: AbortSignal.timeout(90000),
  });
}

export async function json(url, options) {
  const response = await request(url, options);
  if (!response.ok) throw new Error("Request failed");
  return response.json();
}

async function call(token, procedure, message) {
  const response = await request("/delino.lino.v1.LinoService/" + procedure, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "Connect-Protocol-Version": "1",
      Authorization: "Bearer " + token,
    },
    body: JSON.stringify(message),
  });
  if (response.ok) return response.json();
  if (response.status === 429) {
    const error = await response.json().catch(() => null);
    if (
      error?.code === "resource_exhausted" &&
      Array.isArray(error.details) &&
      error.details.some(
        (detail) => detail?.type === "delino.lino.v1.RateLimitDetail",
      )
    )
      throw new RateLimitError();
  }
  throw new Error("Request failed");
}

export async function signIn({ logtoEndpoint, appId }, handle, query) {
  const flow = JSON.parse(sessionStorage.getItem(flowKey));
  forgetFlow();
  const code = query.get("code");
  if (
    !flow ||
    !code ||
    query.has("error") ||
    flow.state !== query.get("state") ||
    flow.handle !== handle ||
    flow.expires <= Date.now() ||
    flow.logtoEndpoint !== logtoEndpoint ||
    flow.appId !== appId
  )
    throw new Error("Invalid callback");
  const response = await json(new URL("/oidc/token", logtoEndpoint), {
    method: "POST",
    body: new URLSearchParams({
      grant_type: "authorization_code",
      client_id: appId,
      redirect_uri: redirectURI(),
      resource,
      code,
      code_verifier: flow.verifier,
    }),
  });
  const token = response.access_token;
  if (!token) throw new Error("Sign-in failed");
  const { userId } = await call(token, "GetHome", {});
  if (!userId) throw new Error("Unknown account");
  return {
    userId,
    save: async (draft) => {
      if (userId !== draft.owner) throw new Error("Wrong account");
      for (const { file, ...request } of draft.items) {
        if (file) {
          const bytes = new Uint8Array(await file.arrayBuffer());
          // A multiple of three avoids padding in the middle of the encoded file.
          const parts = [];
          for (let i = 0; i < bytes.length; i += 24576) {
            parts.push(
              btoa(String.fromCharCode(...bytes.subarray(i, i + 24576))),
            );
          }
          request.content = parts.join("");
        }
        if (Date.now() >= draft.expires) throw new Error("Expired draft");
        const result = await call(token, "SaveMemory", request);
        if (!result.memory?.memoryId) throw new Error("Save failed");
      }
    },
  };
}
