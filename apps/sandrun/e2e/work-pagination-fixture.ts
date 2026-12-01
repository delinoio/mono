// SPDX-License-Identifier: Apache-2.0
import { type Client, createClient } from "@connectrpc/connect";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { createMockTransport } from "../src/mock/mock-api.ts";

declare global {
  interface Window {
    sandrunWorkPagination: Client<typeof WorkService>;
  }
}

window.sandrunWorkPagination = createClient(WorkService, createMockTransport());
