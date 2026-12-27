// SPDX-License-Identifier: Apache-2.0

export const resource = "https://sandflow.api.delino.io";

function origin(value: string) {
  const url = new URL(value);
  if (
    !/^https?:\/\/[^@/?#\\\s]+\/?$/i.test(value) ||
    (url.protocol !== "https:" &&
      !["127.0.0.1", "localhost", "[::1]"].includes(url.hostname))
  ) {
    throw new Error("Configure an HTTPS origin or a loopback address");
  }
  return url.origin;
}

export function readConfig(
  env: Pick<
    ImportMetaEnv,
    "PUBLIC_API_ORIGIN" | "PUBLIC_LOGTO_ENDPOINT" | "PUBLIC_LOGTO_APP_ID"
  >,
) {
  const endpoint = env.PUBLIC_LOGTO_ENDPOINT?.trim();
  const appId = env.PUBLIC_LOGTO_APP_ID?.trim();
  return {
    apiOrigin: origin(env.PUBLIC_API_ORIGIN?.trim() || resource),
    logto:
      endpoint && appId
        ? {
            endpoint: origin(endpoint),
            appId,
            resources: [resource],
            scopes: ["sandflow:use"],
          }
        : undefined,
  };
}

export type Config = ReturnType<typeof readConfig>;

export function suiteLink(product: "accounts" | "sandrun" | "sandcrew") {
  if (product !== "accounts") {
    const [slug, page] = window.location.pathname.slice(1).split("/");
    if (slug && page === "sandflow") return "/" + slug + "/" + product;
    return "/products/" + product;
  }
  return `https://${product}.delino.${window.location.hostname.endsWith(".delino.localhost") ? "localhost" : "io"}`;
}
