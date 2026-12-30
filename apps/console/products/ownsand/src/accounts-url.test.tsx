// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { accountsUrl } from "./config.ts";

const PRODUCTION = "https://accounts.delino.io";
const LOCAL = "https://accounts.delino.localhost";

describe("accountsUrl", () => {
  test.each(["ownsand.delino.localhost", "OwnSand.Delino.Localhost"])(
    "uses the local Delino Accounts on %s",
    (hostname) => {
      expect(accountsUrl(hostname)).toBe(LOCAL);
    },
  );

  test.each([
    "ownsand.delino.io",
    "127.0.0.1",
    "localhost",
    "",
    "ownsand.delino.localhost.example.org",
    "evildelino.localhost",
  ])("uses production on %j", (hostname) => {
    expect(accountsUrl(hostname)).toBe(PRODUCTION);
  });
});

describe("a console on a .delino.localhost host", () => {
  const original = window.location.href;

  beforeEach(() => {
    window.location.href = "https://ownsand.delino.localhost/";
    // `ACCOUNTS_URL` is read once when the module loads.
    rs.resetModules();
  });

  afterEach(() => {
    cleanup();
    window.location.href = original;
    rs.resetModules();
  });

  test("links the production address of a server message to the local Delino Accounts", async () => {
    const { TextWithAccountsLink } = await import("./components/ui.tsx");
    render(
      <TextWithAccountsLink
        text={`billing blocked; manage it at ${PRODUCTION}`}
      />,
    );
    const link = screen.getByRole("link", { name: LOCAL });
    expect(link.getAttribute("href")).toBe(LOCAL);
    expect(document.body.textContent).not.toContain(PRODUCTION);
  });

  test("names the local Delino Accounts host in billing links", async () => {
    const { ACCOUNTS_HOST } = await import("./components/billing.tsx");
    expect(ACCOUNTS_HOST).toBe("accounts.delino.localhost");
  });
});
