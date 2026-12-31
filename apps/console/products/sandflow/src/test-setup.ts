// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

configure({
  // `findBy*` and `waitFor` give up after 1 s by default. The nightly workflow
  // and the repeated-test jobs starve the test workers, so a page that works
  // can miss that limit. Keep this below `testTimeout` in `rstest.config.ts`,
  // so that a real failure still reports the DOM. Scope: every test file of
  // the SandFlow suite. Remove it when the workers no longer starve.
  asyncUtilTimeout: 10_000,
  // Workaround: the UI SDK writes delayed announcements into a hidden live
  // region after Testing Library cleanup. Ignore it in this suite's text
  // queries. Remove this setting when the UI SDK clears or cancels
  // announcements at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});
