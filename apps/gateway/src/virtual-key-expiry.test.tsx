// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
  rs.useRealTimers();
});

test("virtual key expirations in different years remain distinguishable", async () => {
  rs.useFakeTimers({
    now: Date.parse("2027-01-01T00:00:00Z"),
    toFake: ["Date"],
  });
  const expiry = (year: number) => new Date(year, 0, 14, 4).toISOString();
  const keys: Values[] = [
    {
      ID: "key-2035",
      Name: "First key",
      Owner: "owner",
      Versions: [{ ID: "v1" }],
      ExpiresAt: expiry(2035),
    },
    {
      ID: "key-2036",
      Name: "Second key",
      Owner: "owner",
      Versions: [{ ID: "v1" }],
      ExpiresAt: expiry(2036),
    },
  ];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body)) as { action: string };
    const result =
      action === "identity.list"
        ? {
            Actor: "owner",
            InstallationOwner: true,
            Users: [{ ID: "owner", Email: "owner@example.org" }],
            Organizations: [],
            Teams: [],
            Workspaces: [{ ID: "w", Name: "Workspace one" }],
            Services: [],
            Bindings: [],
            Permissions: { w: ["view", "manage", "manage_keys"] },
          }
        : action === "key.list"
          ? keys
          : null;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/virtual-keys");
  render(<Console />);

  const expiryCell = (id: string) =>
    within(
      screen
        .getByRole("button", { name: new RegExp(`^Inspect .* \\(${id}\\)$`) })
        .closest("tr")!,
    ).getAllByRole("cell")[4].textContent;

  await waitFor(() =>
    expect(expiryCell("key-2035")).toMatch(/^Expires .*2035$/),
  );
  expect(expiryCell("key-2036")).toMatch(/^Expires .*2036$/);
});
