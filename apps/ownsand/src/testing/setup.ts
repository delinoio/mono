// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

configure({
  // The UI SDK writes delayed announcements into a hidden live region after
  // Testing Library cleanup. Ignore it in this suite's text queries. Remove
  // this setting when the UI SDK clears or cancels announcements at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});
