// SPDX-License-Identifier: Apache-2.0
import { configure } from "@testing-library/react";

configure({
  // The UI SDK writes delayed announcements into a hidden live region after
  // Testing Library cleanup. Ignore it in this suite's text queries. Remove
  // this setting when the UI SDK clears or cancels announcements at teardown.
  defaultIgnore:
    "script, style, [data-ui-sdk-announcer], [data-ui-sdk-announcer] *",
  // Workaround: wait up to 5 s instead of 1 s in findBy* and waitFor. Many
  // tests render 200-row lists in happy-dom, and on a busy CI runner the
  // first rows or a notice after them appeared after more than 1 s. Scope:
  // every test file of Delino Accounts; a passing wait still ends as soon as
  // its condition is true, and testTimeout in rstest.config.ts stays the
  // limit of a whole test. A wait that is expected to fail takes the full
  // 5 s ("a failed setup restores the browser stubs and propagates the
  // failure" in src/billing-paging.test.tsx). Remove it when the list tests render
  // fewer rows or finish their waits within 1 s in CI.
  asyncUtilTimeout: 5_000,
});
