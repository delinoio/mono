// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

configure({
  // Workaround: wait up to 5 s instead of 1 s in findBy* and waitFor. The
  // nightly workflow tests all packages at once, and this suite then runs
  // about 20 times slower than alone. The first render of a settings page,
  // which takes about 30 ms alone, can then take more than 1 s. Scope: every
  // test file of the Console; a passing wait still ends as soon as its
  // condition is true. Keep it below `testTimeout` in `rstest.config.ts`, so
  // that a real failure still reports the DOM. Remove it when the nightly
  // workflow no longer starves the test workers.
  asyncUtilTimeout: 5_000,
  // The UI SDK repeats field errors and toasts in a hidden live region 100 ms
  // later, and the region keeps the text after the message leaves the page.
  // Without this, a text query can match the region instead of the page, and
  // the result depends on the speed of the machine. Scope: the text queries of
  // this suite. Remove it when the UI SDK clears its live regions together with
  // the message and at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
});
