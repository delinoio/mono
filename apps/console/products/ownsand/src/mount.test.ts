// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { mountedPath, mountedRoute, RouteId } from "./router.tsx";

const mount = { organizationPath: "/orgs/studio", organizationId: "team-id" };

test("uses the current organization for deep links and rejects other product roots", () => {
  const path = "/orgs/studio/ownsand/devices/device-id";
  expect(
    mountedPath("/orgs/team-id/devices/device-id?filter=active", mount),
  ).toBe(path + "?filter=active");
  expect(mountedRoute(path, mount)).toMatchObject({
    organizationId: "team-id",
    id: RouteId.Device,
  });
  expect(mountedRoute("/orgs/studio/ownsand", mount)).toMatchObject({
    organizationId: "team-id",
    id: RouteId.Sandboxes,
  });
  expect(mountedRoute("/orgs/studio/ownsand/members", mount).id).toBe(
    RouteId.NotFound,
  );
  expect(mountedRoute("/orgs/other/ownsand/devices/device-id", mount).id).toBe(
    RouteId.NotFound,
  );
  expect(mountedPath("/orgs/other/devices/device-id", mount)).toBe(
    "/orgs/studio/",
  );
});
