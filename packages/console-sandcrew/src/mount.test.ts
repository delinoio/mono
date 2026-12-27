// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { mountedPath, mountedRoute, RouteId, sessionPath } from "./router.tsx";

test("links and history preserve the selected organization", () => {
  const mount = { slug: "studio", organizationId: "team" };
  const path = mountedPath(sessionPath("team", "chat"), mount);
  expect(path).toBe("/studio/sandcrew/sessions/chat");
  expect(mountedRoute(path, mount)).toEqual({
    id: RouteId.SessionChat,
    organizationId: "team",
    sessionId: "chat",
  });
  expect(mountedRoute("/studio/sandcrew", mount).id).toBe(RouteId.SessionList);
  expect(mountedRoute("/other/sandcrew/sessions/chat", mount).id).toBe(
    RouteId.NotFound,
  );
  expect(mountedPath(sessionPath("other", "chat"), mount)).toBe("/studio/");
  expect(mountedPath("/studio/sandcrew/settings?tab=secrets", mount)).toBe(
    "/studio/sandcrew/settings?tab=secrets",
  );
});
