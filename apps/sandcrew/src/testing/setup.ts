// SPDX-License-Identifier: Apache-2.0
import { afterEach } from "@rstest/core";
import { cleanup, configure } from "@testing-library/react";
import { toast } from "delino-ui/toast";

const announcer = "[data-ui-sdk-announcer]";

configure({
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
