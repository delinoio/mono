// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { gatewayResource, sandflowResource } from "./config.ts";

export function blocksProduct(
  audience: string,
  procedure: string,
  error: unknown,
) {
  if (!(error instanceof ConnectError)) return false;
  if (error.code === Code.PermissionDenied) return true;
  if (error.code !== Code.Unavailable) return false;
  if (error.rawMessage === "organization directory unavailable") return true;
  // Keep the SandFlow request ID and the Gateway policy draft available for
  // an explicit retry when their operation loses its response.
  return (
    audience !== sandflowResource &&
    !(
      audience === gatewayResource &&
      procedure === "delino.gateway.v1.CloudService/PublishPolicy"
    )
  );
}
