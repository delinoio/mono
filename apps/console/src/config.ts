// SPDX-License-Identifier: Apache-2.0

export const resource = "https://accounts.api.delino.io";
export const ownsandResource = "https://ownsand.api.delino.io";
export const sandrunResource = "https://sandrun.api.delino.io";
export const sandflowResource = "https://sandflow.api.delino.io";
export const sandcrewResource = "https://sandcrew.api.delino.io";
export const gatewayResource = "https://gateway.api.delino.io";

export function origin(value: string) {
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
            resources: [
              resource,
              ownsandResource,
              sandrunResource,
              sandflowResource,
              gatewayResource,
              sandcrewResource,
            ],
            scopes: [
              "accounts:organizations",
              "ownsand:use",
              "sandrun:use",
              "sandflow:use",
              "sandcrew:use",
              "gateway:manage",
            ],
          }
        : undefined,
  };
}

export type Config = ReturnType<typeof readConfig>;
