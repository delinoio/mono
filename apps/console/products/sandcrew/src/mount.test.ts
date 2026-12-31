// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { mountedPath, mountedRoute, RouteId, sessionPath } from "./router.tsx";

test("links and history preserve the selected organization", () => {
  const mount = { organizationPath: "/orgs/studio", organizationId: "team" };
  const path = mountedPath(sessionPath("team", "chat"), mount);
  expect(path).toBe("/orgs/studio/sandcrew/sessions/chat");
  expect(mountedRoute(path, mount)).toEqual({
    id: RouteId.SessionChat,
    organizationId: "team",
    sessionId: "chat",
  });
  expect(mountedRoute("/orgs/studio/sandcrew", mount).id).toBe(
    RouteId.SessionList,
  );
  expect(mountedRoute("/orgs/other/sandcrew/sessions/chat", mount).id).toBe(
    RouteId.NotFound,
  );
  expect(mountedPath(sessionPath("other", "chat"), mount)).toBe(
    "/orgs/studio/",
  );
  expect(mountedPath("/?left=1#top", mount)).toBe("/orgs/studio/?left=1#top");
  expect(mountedPath("/orgs/studio/sandcrew/settings?tab=secrets", mount)).toBe(
    "/orgs/studio/sandcrew/settings?tab=secrets",
  );
});
