// SPDX-License-Identifier: Apache-2.0
import { expect, rs, test } from "@rstest/core";
import { screen } from "@testing-library/dom";

test("offers the hosted console route before sign-in", async () => {
  const root = document.createElement("div");
  root.id = "root";
  document.body.append(root);
  window.history.replaceState(null, "", "/orgs/studio/gateway#!/installations");
  using agent = rs
    .spyOn(navigator, "userAgent", "get")
    .mockReturnValue("iPhone KAKAOTALK 25.0");
  using launch = rs
    .spyOn(window.location, "replace")
    .mockImplementation(() => {});

  await import("./index.tsx");
  const link = await screen.findByRole("link", { name: "Open in browser" });

  expect(agent).toHaveBeenCalled();
  expect(launch).toHaveBeenCalledWith(
    "kakaotalk://web/openExternal?url=" +
      encodeURIComponent(window.location.href),
  );
  expect(link.getAttribute("href")).toBe(launch.mock.calls[0][0]);
  expect(root.childElementCount).toBe(0);
});
