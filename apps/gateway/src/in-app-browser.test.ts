// SPDX-License-Identifier: Apache-2.0
import { expect, rs, test } from "@rstest/core";
import { screen } from "@testing-library/dom";

test("preserves the self-hosted console hash route", async () => {
  const root = document.createElement("div");
  root.id = "root";
  document.body.append(root);
  window.history.replaceState(null, "", "/#!/requests/playground");
  using agent = rs
    .spyOn(navigator, "userAgent", "get")
    .mockReturnValue("Android NAVER(inapp; search)");
  using launch = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});

  await import("./main.tsx");
  const link = await screen.findByRole("link", { name: "Open in browser" });

  expect(agent).toHaveBeenCalled();
  expect(launch).toHaveBeenCalledWith(
    `intent://${window.location.host}/#!/requests/playground#Intent;scheme=http;package=com.android.chrome;end`,
  );
  expect(link.getAttribute("href")).toBe(launch.mock.calls[0][0]);
  expect(root.childElementCount).toBe(0);
});
