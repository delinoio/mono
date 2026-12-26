// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

configure({
  // `findBy*` and `waitFor` give up after 1 s by default. A CI runner that
  // tests all packages at once runs this suite about ten times slower, so a
  // page that works can miss that limit. Keep this equal to `DEFAULT_WAIT_MS`
  // and below `testTimeout` in `rstest.config.ts`, so that a real failure
  // still reports the DOM.
  asyncUtilTimeout: 10_000,
  // The UI SDK writes delayed announcements into a hidden live region after
  // Testing Library cleanup. Ignore it in this suite's text queries. Remove
  // this setting when the UI SDK clears or cancels announcements at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});
