// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  EnsurePersonalOrganizationResponseSchema,
  ListOrganizationsResponseSchema,
  OrganizationKind,
  OrganizationRole,
} from "@delino/accounts-protos/v1/organization_pb";
import * as logto from "@logto/react" with { rstest: "importActual" };
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ComponentProps, ReactNode } from "react";
import messages from "../i18n/messages/en.json";
import type SandRun from "../products/sandrun/src/embed.tsx";
import { App } from "./App.tsx";
import { callbackTarget } from "./catalog.ts";
import { readConfig } from "./config.ts";
import { I18nProvider } from "./i18n.ts";
import { captureInstallation } from "./installation.ts";

const config = readConfig({
  PUBLIC_LOGTO_ENDPOINT: "https://logto.test",
  PUBLIC_LOGTO_APP_ID: "console-test",
});
const signInOrThrow = rs.fn(async (_redirectUri: string) => {});
const renderSandRun = rs.fn((_props: ComponentProps<typeof SandRun>) => (
  <p>SandRun setup</p>
));
let isAuthenticated: boolean;

rs.mock("@logto/react", () => ({
  ...logto,
  LogtoProvider: ({ children }: { children: ReactNode }) => children,
  useLogto: () => ({
    isAuthenticated,
    isLoading: false,
    signInOrThrow,
    getAccessTokenOrThrow: async () => "test-access-token",
  }),
}));

rs.mock("../products/sandrun/src/embed.tsx", () => ({
  default: (props: ComponentProps<typeof SandRun>) => renderSandRun(props),
}));

beforeEach(() => {
  sessionStorage.clear();
  isAuthenticated = false;
  signInOrThrow.mockClear();
  renderSandRun.mockClear();
});

afterEach(() => {
  cleanup();
  rs.unstubAllGlobals();
});

const setupPath = "/github/setup?installation_id=3&code=code&state=state";
const guidance =
  "Sign in, then start the GitHub installation again from your organization's integrations.";
function stubAccounts() {
  isAuthenticated = true;
  rs.stubGlobal("fetch", async (url: string) => {
    const method = new URL(url).pathname.split("/").at(-1);
    const response =
      method === "EnsurePersonalOrganization"
        ? toBinary(
            EnsurePersonalOrganizationResponseSchema,
            create(EnsurePersonalOrganizationResponseSchema, { organization }),
          )
        : method === "ListOrganizations"
          ? toBinary(
              ListOrganizationsResponseSchema,
              create(ListOrganizationsResponseSchema, {
                organizations: [organization],
              }),
            )
          : undefined;
    if (!response) throw new Error(`Unexpected request: ${method}`);
    return new Response(new Uint8Array(response), {
      headers: { "Content-Type": "application/proto" },
    });
  });
}

const organization = {
  organizationId: "studio-id",
  name: "Studio",
  slug: "studio",
  kind: OrganizationKind.PERSONAL,
  membership: {
    membershipId: "owner",
    userId: "viewer",
    role: OrganizationRole.OWNER,
  },
};

function openConsole(path: string) {
  window.history.replaceState(null, "", path);
  const installation = captureInstallation();
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <App config={config} installation={installation} />
    </I18nProvider>,
  );
}

test("waits for explicit sign-in on GitHub setup and returns to the catalog", async () => {
  sessionStorage.setItem(
    "console.github.organization",
    organization.organizationId,
  );
  sessionStorage.setItem("console.return", "/github/setup");
  openConsole(setupPath);

  expect(window.location.search).toBe("");
  expect(signInOrThrow).not.toHaveBeenCalled();
  expect(screen.getByText(guidance)).toBeTruthy();

  signInOrThrow.mockRejectedValueOnce(new Error("Sign-in request failed"));
  fireEvent.click(screen.getByRole("button", { name: messages.signIn }));
  expect(signInOrThrow).toHaveBeenCalledExactlyOnceWith(
    window.location.origin + "/callback",
  );
  expect(sessionStorage.getItem("console.return")).toBeNull();
  expect(callbackTarget()).toBe("/");
  expect((await screen.findByRole("alert")).textContent).toBe(
    messages.signInFailed,
  );
  expect(screen.getByText(guidance)).toBeTruthy();
});

test("shows GitHub setup guidance when the session ends", async () => {
  isAuthenticated = true;
  const fetch = rs.fn(async () =>
    Response.json({ code: "unauthenticated" }, { status: 401 }),
  );
  rs.stubGlobal("fetch", fetch);
  sessionStorage.setItem(
    "console.github.organization",
    organization.organizationId,
  );
  sessionStorage.setItem("console.return", "/old-path");
  openConsole(setupPath);

  expect((await screen.findByRole("alert")).textContent).toBe(
    messages.sessionEnded,
  );
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(screen.getByText(guidance)).toBeTruthy();
  expect(signInOrThrow).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: messages.signIn }));
  expect(signInOrThrow).toHaveBeenCalledExactlyOnceWith(
    window.location.origin + "/callback",
  );
  expect(sessionStorage.getItem("console.return")).toBeNull();
});

test("passes the captured handoff to SandRun for the signed-in organization", async () => {
  stubAccounts();
  sessionStorage.setItem(
    "console.github.organization",
    organization.organizationId,
  );
  openConsole(setupPath);

  await screen.findByText("SandRun setup");
  expect(renderSandRun).toHaveBeenCalledWith(
    expect.objectContaining({
      organizationId: organization.organizationId,
      installation: { githubInstallationId: 3n, code: "code", state: "state" },
    }),
  );
  expect(window.location.search).toBe("");
  expect(signInOrThrow).not.toHaveBeenCalled();
});

test("hands a malformed callback to SandRun with the initiating organization", async () => {
  stubAccounts();
  sessionStorage.setItem(
    "console.github.organization",
    organization.organizationId,
  );
  openConsole("/github/setup?installation_id=0&code=code&state=state");

  await screen.findByText("SandRun setup");
  expect(renderSandRun).toHaveBeenLastCalledWith(
    expect.objectContaining({
      organizationId: organization.organizationId,
      installation: undefined,
    }),
  );
  expect(screen.queryByText(messages.accessDeniedTitle)).toBeNull();
  expect(window.location.search).toBe("");
  expect(signInOrThrow).not.toHaveBeenCalled();
});

test("automatically starts sign-in on an ordinary path and returns to it", async () => {
  const path = "/acme/sandrun";
  openConsole(path);

  await waitFor(() =>
    expect(signInOrThrow).toHaveBeenCalledExactlyOnceWith(
      window.location.origin + "/callback",
    ),
  );
  expect(sessionStorage.getItem("console.return")).toBe(path);
  expect(callbackTarget()).toBe(path);
});
