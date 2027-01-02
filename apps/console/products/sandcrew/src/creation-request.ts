// SPDX-License-Identifier: Apache-2.0
import { useRef } from "react";
import { uuidV7 } from "./api.ts";

/**
 * The `client_request_id` values of one session creation form (new session or
 * restart from a transcript). The same request from the same form keeps its ID,
 * so the API answers a retry with the first session instead of creating a
 * second one. A changed request is a new action, because the API rejects a
 * repeated ID with a different request. A successful creation navigates away,
 * so the next action starts with a newly mounted form and new IDs.
 */
export function useCreationRequestIds() {
  const ids = useRef(new Map<string, string>());
  return {
    /** Restore the ID of a restart that failed after this form reopened. */
    remember(request: object, id: string) {
      ids.current.set(JSON.stringify(request), id);
    },
    /** The ID to send with `request`, which holds every field but the ID. */
    idFor(request: object): string {
      const key = JSON.stringify(request);
      const id = ids.current.get(key) ?? uuidV7();
      ids.current.set(key, id);
      return id;
    },
  };
}
