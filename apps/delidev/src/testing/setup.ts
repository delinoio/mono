// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach } from "@rstest/core";
import { cleanup, configure } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { setBackend } from "../ipc.ts";

configure({
  // A busy CI runner needs more than the default second.
  asyncUtilTimeout: 10_000,
  // The UI SDK writes announcements into a hidden live region. Ignore it in
  // text queries.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});

beforeEach(() => {
  window.location.hash = "";
  window.localStorage.clear();
});

afterEach(() => {
  // The messages are global, so the next test would show them again.
  toast.dismiss();
  cleanup();
  setBackend(null);
});
