// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { sandflowResource } from "./config.ts";

export function blocksProduct(audience: string, error: unknown) {
  if (!(error instanceof ConnectError)) return false;
  if (error.code === Code.PermissionDenied) return true;
  if (error.code !== Code.Unavailable) return false;
  // SandFlow distinguishes directory failures from lost delivery responses.
  // Keep the start form and its request ID alive for a transport retry.
  return (
    audience !== sandflowResource ||
    error.rawMessage === "organization directory unavailable"
  );
}
