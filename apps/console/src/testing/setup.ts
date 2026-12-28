// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

configure({
  // The UI SDK repeats field errors and toasts in a hidden live region 100 ms
  // later, and the region keeps the text after the message leaves the page.
  // Without this, a text query can match the region instead of the page, and
  // the result depends on the speed of the machine. Scope: the text queries of
  // this suite. Remove it when the UI SDK clears its live regions together with
  // the message and at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});
