// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { mountedPath, mountedRoute, RouteId } from "./router.tsx";

const mount = { organizationPath: "/orgs/studio", organizationId: "team-id" };

test("uses the current organization for deep links and rejects other product roots", () => {
  const path = "/orgs/studio/sandrun/profiles";
  expect(mountedPath("/orgs/team-id/profiles?filter=active", mount)).toBe(
    path + "?filter=active",
  );
  expect(mountedRoute(path, mount)).toMatchObject({
    organizationId: "team-id",
    id: RouteId.Profiles,
  });
  expect(mountedRoute("/orgs/studio/sandrun", mount)).toMatchObject({
    organizationId: "team-id",
    id: RouteId.Overview,
  });
  expect(mountedRoute("/orgs/studio/sandrun/members", mount).id).toBe(
    RouteId.NotFound,
  );
  expect(mountedRoute("/orgs/other/sandrun/profiles", mount).id).toBe(
    RouteId.NotFound,
  );
  expect(mountedPath("/orgs/other/profiles", mount)).toBe("/orgs/studio/");
});
