// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import source from "../i18n/messages/en.json";
import { App } from "./App.tsx";
import { I18nProvider } from "./i18n.ts";
import { anyDashHref } from "./tools.ts";
import {
  allServices,
  connection,
  FakeBackend,
} from "./testing/fake-backend.ts";
import { go, renderApp } from "./testing/render.tsx";
import { ServiceId, SignInMethod } from "./types.ts";

const main = () => within(screen.getByRole("main"));
const fill = (label: string, value: string) =>
  fireEvent.input(screen.getByLabelText(label), { target: { value } });

test("a plain browser shows a notice and runs no command", () => {
  render(
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <App />
    </I18nProvider>,
  );
  expect(screen.getByText(/runs in the desktop and mobile apps/)).toBeTruthy();
});

test("the home screen lists the tools and reads no service", async () => {
  const backend = new FakeBackend([connection(ServiceId.Grafana, "Home lab")]);
  renderApp(backend);
  const list = await screen.findByRole("list", { name: "Tools" });
  const links = within(list).getAllByRole("link");
  expect(links.map((link) => link.getAttribute("href"))).toEqual([
    anyDashHref(),
  ]);
  await waitFor(() =>
    expect(backend.argsOf("connections_list").length).toBe(1),
  );
  expect(screen.queryByText("Home lab")).toBeNull();
  expect(backend.argsOf("grafana_alerts_list")).toEqual([]);
});

test("the navigation has the tools and no connections", async () => {
  const lab = connection(ServiceId.Grafana, "Home lab");
  renderApp(new FakeBackend([lab]), anyDashHref("c", lab.id));
  await screen.findByRole("heading", { name: "Home lab" });
  const navigation = within(screen.getByRole("navigation"));
  expect(
    navigation.getAllByRole("link").map((link) => link.textContent),
  ).toEqual(["Home", "AnyDash", "Settings"]);
  expect(
    navigation
      .getByRole("link", { name: "AnyDash" })
      .getAttribute("aria-current"),
  ).toBe("page");
  expect(main().getByRole("link", { name: "Back" }).getAttribute("href")).toBe(
    anyDashHref(),
  );
});

test("AnyDash offers the first connection", async () => {
  renderApp(new FakeBackend(), anyDashHref());
  expect(await screen.findByText("Connect your first service")).toBeTruthy();
});

test("AnyDash puts a missing access first", async () => {
  const broken = connection(ServiceId.Supabase, "Side project", {
    credentialState: "missing",
  });
  renderApp(
    new FakeBackend([connection(ServiceId.Grafana, "Home lab"), broken]),
    anyDashHref(),
  );
  const list = await screen.findByRole("list", { name: "Needs attention" });
  const link = within(list).getByRole("link");
  expect(link.textContent).toContain("Side project");
  expect(link.getAttribute("href")).toBe(anyDashHref("c", broken.id, "edit"));
});

describe("a new connection", () => {
  test("stores a token for a server that uses HTTP only after a consent", async () => {
    const backend = new FakeBackend();
    renderApp(backend, "#/anydash/add/grafana");
    fireEvent.input(await screen.findByLabelText("Name"), {
      target: { value: "Home lab" },
    });
    fill("Server URL", "http://192.168.0.12:3000");
    fill("Token", "glsa_secret");
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    expect(
      await screen.findByText(/Accept HTTP for this server, or use/),
    ).toBeTruthy();
    expect(backend.argsOf("connection_create")).toEqual([]);

    fireEvent.click(
      screen.getByRole("checkbox", { name: "Use HTTP for this server" }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    await waitFor(() =>
      expect(backend.argsOf("connection_create")).toEqual([
        {
          input: {
            serviceId: "grafana",
            displayName: "Home lab",
            server: {
              type: "url",
              url: "http://192.168.0.12:3000",
              acceptInsecureHttp: true,
            },
            credential: { type: "token", token: "glsa_secret" },
          },
        },
      ]),
    );
    expect(
      await main().findByRole("heading", { name: "Home lab" }),
    ).toBeTruthy();
  });

  test("asks for the consent again when the address changes", async () => {
    renderApp(new FakeBackend(), "#/anydash/add/glitchtip");
    await screen.findByLabelText("Name");
    fill("Server URL", "http://one.test");
    fireEvent.click(screen.getByRole("checkbox"));
    fill("Server URL", "http://two.test");
    expect(screen.getByRole("checkbox").getAttribute("aria-checked")).toBe(
      "false",
    );
  });

  test("names the field that the Rust shell rejects", async () => {
    renderApp(
      new FakeBackend().on("connection_create", () => {
        throw { code: "invalid-argument", field: "server" };
      }),
      "#/anydash/add/glitchtip",
    );
    await screen.findByLabelText("Name");
    fill("Server URL", "not a server");
    fill("Token", "secret");
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    await waitFor(() =>
      expect(
        screen.getByLabelText("Server URL").getAttribute("aria-invalid"),
      ).toBe("true"),
    );
    expect(screen.getByText(/Enter a complete address/)).toBeTruthy();
  });

  test("is created one time although the user submits it again", async () => {
    const created = Promise.withResolvers<unknown>();
    const backend = new FakeBackend().on(
      "connection_create",
      () => created.promise,
    );
    renderApp(backend, "#/anydash/add/supabase");
    await screen.findByLabelText("Name");
    fill("Token", "sbp_secret");
    const form = screen.getByLabelText("Name").closest("form");
    if (!form) throw new Error("no form");
    fireEvent.submit(form);
    fireEvent.submit(form);
    await screen.findByRole("button", { name: "Loading…" });
    expect(backend.argsOf("connection_create").length).toBe(1);
  });

  test("ends a sign-in that is ready after the user left", async () => {
    const start = Promise.withResolvers<unknown>();
    const backend = new FakeBackend().on("sign_in_start", () => start.promise);
    renderApp(backend, "#/anydash/add/firebase");
    fireEvent.click(
      await screen.findByRole("button", { name: "Sign in with Firebase" }),
    );
    await go("#/");
    await act(async () =>
      start.resolve({ id: "s1", method: "browser", userCode: null }),
    );
    expect(backend.argsOf("sign_in_cancel")).toEqual([{ signInId: "s1" }]);
    expect(backend.argsOf("sign_in_open")).toEqual([]);
  });

  test("links to the token page below the path of the server", async () => {
    const backend = new FakeBackend();
    renderApp(backend, "#/anydash/add/grafana");
    await screen.findByLabelText("Name");
    fill("Server URL", "https://example.test/grafana");
    fireEvent.click(
      screen.getByRole("button", { name: "Create a token in Grafana" }),
    );
    expect(backend.argsOf("link_open")).toEqual([
      { url: "https://example.test/grafana/org/serviceaccounts" },
    ]);
  });

  test("shows the code before it opens the page of the service", async () => {
    const created = connection(ServiceId.Sentry, "Storefront", {
      signInMethod: SignInMethod.DeviceAuthorization,
    });
    const wait = Promise.withResolvers<unknown>();
    const backend = new FakeBackend()
      .on("sign_in_start", () => ({
        id: "s1",
        method: "device-authorization",
        userCode: "ABCD-EFGH",
        expiresAtMs: Date.now() + 60_000,
      }))
      .on("sign_in_open", () => null)
      .on("sign_in_wait", () => wait.promise);
    renderApp(backend, "#/anydash/add/sentry");
    fireEvent.click(
      await screen.findByRole("button", { name: "Sign in with Sentry" }),
    );
    expect(await screen.findByText("ABCD-EFGH")).toBeTruthy();
    expect(backend.argsOf("sign_in_open")).toEqual([]);

    fireEvent.click(screen.getByRole("button", { name: "Open the browser" }));
    expect(await screen.findByText("Waiting for the browser…")).toBeTruthy();
    expect(backend.argsOf("sign_in_start")).toEqual([
      {
        input: {
          serviceId: "sentry",
          displayName: "Sentry",
          server: { type: "region", region: "us" },
          access: "read",
        },
      },
    ]);
    backend.connections = [created];
    await act(async () => wait.resolve(created));
    expect(
      await main().findByRole("heading", { name: "Storefront" }),
    ).toBeTruthy();
  });

  test("waits one time although the user opens the browser again", async () => {
    const opened = Promise.withResolvers<null>();
    const backend = new FakeBackend()
      .on("sign_in_start", () => ({
        id: "s1",
        method: "device-authorization",
        userCode: "ABCD-EFGH",
        expiresAtMs: 0,
      }))
      .on("sign_in_open", () => opened.promise)
      .on("sign_in_wait", () => new Promise(() => {}));
    renderApp(backend, "#/anydash/add/sentry");
    fireEvent.click(
      await screen.findByRole("button", { name: "Sign in with Sentry" }),
    );
    const open = await screen.findByRole("button", {
      name: "Open the browser",
    });
    fireEvent.click(open);
    fireEvent.click(open);
    await act(async () => opened.resolve(null));
    expect(await screen.findByText("Waiting for the browser…")).toBeTruthy();
    expect(backend.argsOf("sign_in_open").length).toBe(2);
    expect(backend.argsOf("sign_in_wait").length).toBe(1);
  });

  test("ends the sign-in when the user cancels it", async () => {
    const backend = new FakeBackend()
      .on("sign_in_start", () => ({
        id: "s1",
        method: "browser",
        userCode: null,
        expiresAtMs: 0,
      }))
      .on("sign_in_open", () => null)
      .on("sign_in_wait", () => new Promise(() => {}));
    renderApp(backend, "#/anydash/add/firebase");
    fireEvent.click(
      await screen.findByRole("button", { name: "Sign in with Firebase" }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(backend.argsOf("sign_in_cancel")).toEqual([{ signInId: "s1" }]),
    );
  });

  test("offers only the services that this build can connect", async () => {
    renderApp(
      new FakeBackend().on("services_list", () =>
        allServices.map((service) => ({
          ...service,
          signInMethods: service.signInMethods.map((entry) => ({
            ...entry,
            available: entry.method === SignInMethod.Token,
          })),
        })),
      ),
      "#/anydash/add",
    );
    const list = await screen.findByRole("list", { name: "Services" });
    expect(within(list).getAllByRole("link").length).toBe(6);
    expect(within(list).queryByText("Firebase")).toBeNull();
  });
});

describe("an existing connection", () => {
  test("changes the name without a credential", async () => {
    const lab = connection(ServiceId.Grafana, "Home lab", {
      server: {
        type: "url",
        url: "https://grafana.test/",
        acceptInsecureHttp: false,
      },
    });
    const backend = new FakeBackend([lab]);
    renderApp(backend, anyDashHref("c", lab.id, "edit"));
    fireEvent.input(await screen.findByLabelText("Name"), {
      target: { value: "Lab" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(backend.argsOf("connection_update")).toEqual([
        { connectionId: lab.id, changes: { displayName: "Lab" } },
      ]),
    );
  });

  test("needs a new token for another server", async () => {
    const lab = connection(ServiceId.Grafana, "Home lab", {
      server: {
        type: "url",
        url: "https://grafana.test/",
        acceptInsecureHttp: false,
      },
    });
    const backend = new FakeBackend([lab]);
    renderApp(backend, anyDashHref("c", lab.id, "edit"));
    await screen.findByLabelText("Name");
    fill("Server URL", "https://other.test/");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Enter a valid token.")).toBeTruthy();
    expect(backend.argsOf("connection_update")).toEqual([]);
  });

  test("is deleted only after a confirmation that names it", async () => {
    const lab = connection(ServiceId.Grafana, "Home lab");
    const backend = new FakeBackend([lab]);
    renderApp(backend, anyDashHref("c", lab.id));
    fireEvent.click(await screen.findByRole("button", { name: "More" }));
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Delete connection" }),
    );
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete Home lab?",
    });
    expect(backend.argsOf("connection_delete")).toEqual([]);
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    expect(await screen.findByText("Connect your first service")).toBeTruthy();
    expect(backend.argsOf("connection_delete")).toEqual([
      { connectionId: lab.id },
    ]);
  });
});

test("an unreadable vault can be replaced after a confirmation", async () => {
  let state = "damaged";
  const backend = new FakeBackend()
    .on("vault_status", () => state)
    .on("vault_reset", () => {
      state = "ready";
      return null;
    });
  renderApp(backend, anyDashHref());
  expect(await screen.findByText(/the file is damaged/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Start again" }));
  const dialog = await screen.findByRole("alertdialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "Start again" }));
  expect(await screen.findByText("Connect your first service")).toBeTruthy();
});

test("a vault of a newer version cannot be replaced", async () => {
  renderApp(
    new FakeBackend().on("vault_status", () => "unsupported-version"),
    anyDashHref(),
  );
  expect(await screen.findByText(/a newer version of DeliDev/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Start again" })).toBeNull();
});

test("an unusable vault blocks only AnyDash", async () => {
  renderApp(new FakeBackend().on("vault_status", () => "key-missing"));
  expect(await screen.findByRole("list", { name: "Tools" })).toBeTruthy();
  // A phone has no sidebar.
  expect(main().getByRole("link", { name: "Settings" })).toBeTruthy();
  await go(anyDashHref());
  expect(
    await main().findByRole("heading", {
      name: "Connections are not available",
    }),
  ).toBeTruthy();
});

test("the focus follows the user into a tool and back", async () => {
  renderApp(new FakeBackend());
  await screen.findByRole("list", { name: "Tools" });
  await go(anyDashHref());
  await screen.findByText("Connect your first service");
  expect(document.activeElement?.textContent).toBe("AnyDash");
  await go("#/");
  expect(document.activeElement?.getAttribute("href")).toBe(anyDashHref());
});
