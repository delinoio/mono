// SPDX-License-Identifier: Apache-2.0
import { afterEach } from "@rstest/core";
import { cleanup, configure } from "@testing-library/react";
import { toast } from "delino-ui/toast";

const announcer = "[data-ui-sdk-announcer]";

configure({
  // `findBy*` and `waitFor` give up after 1 s by default. Under the starved
  // nightly workflow, a page that works needs more than 1 s to show data that
  // arrives after a few event-loop turns ("returns to the picker when
  // ListRunnerProfiles reports NotFound" in src/console.test.tsx rendered the
  // shell and gave up before the notice). A passing wait still ends as soon as
  // its condition is true. Stay below `testTimeout` in `rstest.config.ts`, so
  // that a real failure still reports the DOM. Scope: every test file that
  // does not pass its own `timeout`. Remove it when the nightly workflow no
  // longer starves the test workers.
  asyncUtilTimeout: 10_000,
  // The UI SDK repeats field errors and toasts in a hidden live region after
  // 100 ms. Exclude the region and its descendants from SandCrew text queries.
  defaultIgnore: `script, style, ${announcer}, ${announcer} *`,
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  // React cleanup leaves the SDK's timer running. Remove the live regions
  // so any pending write targets a detached node. Remove this teardown
  // workaround when the SDK cancels pending announcements and cleans up
  // the regions on unmount.
  for (const region of document.body.querySelectorAll(announcer)) {
    region.remove();
  }
});
