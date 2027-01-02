// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

export const SOURCE_PICKER_REOPEN_FIXTURE = "ownsand-e2e-source-picker-reopen";

/**
 * The scenario of reopening a scrolled source picker: active billing, 42
 * online devices, 42 templates, one ready snapshot and no sandboxes.
 */
export function sourcePickerReopenTransport(): Transport {
  const base = createMockTransport({
    extraDevices: 40,
    devicePlacement: {
      [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
    },
    extraTemplates: 41,
  });
  return {
    ...base,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === "CreateSandbox") {
        const key = "ownsand-e2e-source-picker-reopen-creates";
        const count = Number(sessionStorage.getItem(key) ?? "0");
        sessionStorage.setItem(key, String(count + 1));
        throw new ConnectError("Create is not expected", Code.Aborted);
      }
      const response = await base.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (method.name === "ListSandboxes") {
        return {
          ...response,
          message: {
            ...response.message,
            sandboxes: [],
            nextPageToken: "",
          },
        };
      }
      return response;
    },
  };
}
