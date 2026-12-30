// SPDX-License-Identifier: Apache-2.0
import { secureOrigin } from "delino-auth/origin";

export const resource = "https://sandflow.api.delino.io";

export function readConfig(
  env: Pick<
    ImportMetaEnv,
    "PUBLIC_API_ORIGIN" | "PUBLIC_LOGTO_ENDPOINT" | "PUBLIC_LOGTO_APP_ID"
  >,
) {
  const endpoint = env.PUBLIC_LOGTO_ENDPOINT?.trim();
  const appId = env.PUBLIC_LOGTO_APP_ID?.trim();
  return {
    apiOrigin: secureOrigin(env.PUBLIC_API_ORIGIN?.trim() || resource),
    logto:
      endpoint && appId
        ? {
            endpoint: secureOrigin(endpoint),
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
    const [root, slug, page] = window.location.pathname.slice(1).split("/");
    if (root === "orgs" && slug && page === "sandflow")
      return `/orgs/${slug}/${product}`;
    return "/products/" + product;
  }
  return `https://${product}.delino.${window.location.hostname.endsWith(".delino.localhost") ? "localhost" : "io"}`;
}
