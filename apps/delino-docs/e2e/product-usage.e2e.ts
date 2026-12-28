// SPDX-License-Identifier: Apache-2.0
import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("shows the paid work and excludes chat transcripts from storage", async ({
  app,
  screen,
}) => {
  await app.open("/guide/accounts-billing/prices");
  for (const text of [
    "SandRun charges 5 credits",
    "SandFlow charges 1 credit",
    "Gateway Cloud charges 0.1 credit",
    "SandFlow charges 30 credits per GiB per 730 hours",
    "SandCrew chat transcripts have no storage charge",
  ]) {
    await expect(screen.getByText(text, { exact: false })).toBeVisible();
  }
});
