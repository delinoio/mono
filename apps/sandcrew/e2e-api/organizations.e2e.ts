// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { newUser, signIn } from "../../../scripts/dev/e2e-api/session.ts";

describe("organization picker", () => {
  test("lists the signed-in user's delegated SandRun membership", async ({
    app,
    browser,
    screen,
  }) => {
    const user = await newUser();
    if (!user.organizationId) throw new Error("Missing SandRun fixture");
    await signIn(browser, user);
    await app.open("/");
    await expect(screen.getByRole("link", /org Owner/)).toHaveAttribute(
      "href",
      new RegExp(user.organizationId),
    );
  });
});
