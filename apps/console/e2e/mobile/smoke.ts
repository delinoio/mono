// SPDX-License-Identifier: Apache-2.0
import { test } from "@e2e-dev/mobile";
import { expect } from "e2e";

test("opens the signed-in mobile fixture", async ({ app, screen }) => {
  await app.open();
  const text =
    process.env.QA_MOBILE_APP === "lino"
      ? "Welcome back, Alice."
      : "Acme Robotics";
  await expect(screen.getByText(text, { exact: false }).first()).toBeVisible({
    timeout: 20000,
  });
});
