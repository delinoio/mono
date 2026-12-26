// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ConnectionNotifications } from "../notifications/model.ts";
import { anyDashHref } from "../tools.ts";
import {
  connection,
  FakeBackend,
  fresh,
  stale,
} from "../testing/fake-backend.ts";
import { renderApp } from "../testing/render.tsx";
import { Access, type Connection, ServiceId, SignInMethod } from "../types.ts";

/** Keeps the notifications as the Rust shell does. */
function backendFor(
  target: Connection,
  existing: Partial<ConnectionNotifications> | null,
) {
  const make = (fields: object) =>
    ({
      connectionId: target.id,
      serviceId: target.serviceId,
      eventSource: "webhook",
      state: "active",
      registrations: [],
      createdAtMs: 0,
      ...fields,
    }) as ConnectionNotifications;
  let list = existing ? [make(existing)] : [];
  return new FakeBackend([target], {
    notifications_list: () => list,
    notifications_enable: ({ eventSource }) => {
      list = [make({ ...list[0], eventSource, state: "active" })];
      return list[0];
    },
    notifications_disable: () => {
      list = [make({ ...list[0], state: "off" })];
      return list[0];
    },
    notifications_delete: () => {
      list = [];
      return { remaining: [] };
    },
  });
}

const screenOf = (target: Connection, ...rest: string[]) =>
  anyDashHref("c", target.id, "notifications", ...rest);

const registration = {
  id: "g1",
  kind: "service-hook",
  name: "Storefront",
  createdAtMs: 0,
};

describe("a connection without notifications", () => {
  test("opens the Firebase setup guide in the relay source tree", async () => {
    const apps = connection(ServiceId.Firebase, "Apps");
    const backend = backendFor(apps, null).on("link_open", () => null);
    renderApp(backend, screenOf(apps));
    fireEvent.click(
      await screen.findByRole("button", { name: /Add the webhook yourself/ }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Open the guide" }),
    );
    expect(backend.argsOf("link_open")).toEqual([
      {
        url: "https://github.com/delinoio/mono/blob/main/oss-servers/delidev/firebase/README.md",
      },
    ]);
  });

  test("creates the endpoint only after a choice, and hides the URL", async () => {
    const lab = connection(ServiceId.Grafana, "Lab");
    const backend = backendFor(lab, null).on("notification_url_read", () => ({
      url: "https://relay.test/secret",
    }));
    renderApp(backend, screenOf(lab));
    const manual = await screen.findByRole("button", {
      name: /Add the webhook yourself/,
    });
    expect(await screen.findByText("relay.test")).toBeTruthy();
    expect(backend.argsOf("notifications_enable")).toEqual([]);

    fireEvent.click(manual);
    const show = await screen.findByRole("button", { name: "Show the URL" });
    expect(backend.argsOf("notifications_enable")).toEqual([
      { connectionId: lab.id, eventSource: "webhook" },
    ]);
    expect(backend.argsOf("notification_url_read")).toEqual([]);
    fireEvent.click(show);
    expect(await screen.findByText("https://relay.test/secret")).toBeTruthy();
  });

  test("offers checks, with their limits, for a service without events", async () => {
    const search = connection(ServiceId.SearchConsole, "Search");
    const backend = backendFor(search, null);
    renderApp(backend, screenOf(search));
    const checks = await screen.findByRole("button", {
      name: /Turn on regular checks/,
    });
    expect(
      screen.queryByRole("button", { name: /Set up automatically/ }),
    ).toBeNull();
    expect(screen.getByText(/iOS runs no checks/)).toBeTruthy();
    fireEvent.click(checks);
    expect(await screen.findByRole("switch")).toBeTruthy();
    expect(screen.getByText(/iOS runs no checks/)).toBeTruthy();
    expect(backend.argsOf("notifications_enable")).toEqual([
      { connectionId: search.id, eventSource: "check-request" },
    ]);
  });
});

describe("the automatic setup", () => {
  test("registers the selected project after a confirmation", async () => {
    const tracker = connection(ServiceId.Glitchtip, "Tracker");
    const backend = backendFor(tracker, {})
      .on("issue_organizations_list", () =>
        fresh({
          organizations: [{ slug: "acme", name: "Acme" }],
          nextCursor: null,
        }),
      )
      .on("issue_projects_list", () =>
        fresh({
          projects: [{ id: "7", slug: "web", name: "Storefront" }],
          nextCursor: null,
        }),
      )
      .on("notification_register", () => ({
        eventSource: "webhook",
        registrations: [registration],
      }));
    renderApp(backend, screenOf(tracker, "automatic"));
    fireEvent.click(await screen.findByRole("radio", { name: "Storefront" }));
    fireEvent.click(screen.getByRole("button", { name: "Add webhook" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Add a webhook to Storefront?",
    });
    expect(backend.argsOf("notification_register")).toEqual([]);
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Add webhook" }),
    );
    await waitFor(() =>
      expect(backend.argsOf("notification_register")).toEqual([
        {
          connectionId: tracker.id,
          target: {
            type: "issue-project",
            organization: "acme",
            project: "web",
          },
          resourceName: "Storefront",
        },
      ]),
    );
  });

  test("asks Sentry for the access only now and keeps the other access", async () => {
    const sentry = connection(ServiceId.Sentry, "Shop", {
      signInMethod: SignInMethod.DeviceAuthorization,
      access: Access.ReadWrite,
      notificationAccess: false,
    });
    const backend = backendFor(sentry, {}).on("sign_in_start", () => ({
      id: "s",
      method: "device-authorization",
      userCode: "CODE",
      expiresAtMs: 0,
    }));
    renderApp(backend, screenOf(sentry, "automatic"));
    fireEvent.click(
      await screen.findByRole("button", { name: "Allow changes" }),
    );
    expect(await screen.findByText("CODE")).toBeTruthy();
    expect(backend.argsOf("sign_in_start")).toEqual([
      {
        input: {
          connectionId: sentry.id,
          access: "read-write",
          notifications: true,
        },
      },
    ]);
  });

  test("needs a value for each required Cloudflare filter", async () => {
    const sites = connection(ServiceId.Cloudflare, "Sites");
    const backend = backendFor(sites, {})
      .on("cloudflare_accounts_list", () =>
        fresh({ items: [{ id: "a1", name: "Acme" }], nextPage: null }),
      )
      .on("cloudflare_alert_types_list", () =>
        fresh([
          {
            id: "pages",
            name: "Project updates",
            description: null,
            category: null,
            filters: [
              {
                key: "project_id",
                isRequired: true,
                acceptsMany: true,
                values: [],
              },
              {
                key: "event",
                isRequired: true,
                acceptsMany: true,
                values: [{ id: "FAILED", description: "Failed" }],
              },
              {
                key: "optional",
                isRequired: false,
                acceptsMany: true,
                values: [],
              },
            ],
          },
        ]),
      )
      .on("notification_register", () => ({
        eventSource: "webhook",
        registrations: [],
      }));
    renderApp(backend, screenOf(sites, "automatic"));
    fireEvent.click(
      await screen.findByRole("checkbox", { name: "Project updates" }),
    );
    const add = screen.getByRole("button", { name: "Add webhook" });
    fireEvent.click(await screen.findByLabelText("Failed"));
    expect(add.hasAttribute("disabled")).toBe(true);
    fireEvent.input(screen.getByLabelText("project_id"), {
      target: { value: "p1, p2," },
    });
    await waitFor(() => expect(add.hasAttribute("disabled")).toBe(false));
    expect(screen.queryByLabelText("optional")).toBeNull();

    // A cleared type keeps its values, and the field shows them again.
    const type = screen.getByRole("checkbox", { name: "Project updates" });
    fireEvent.click(type);
    fireEvent.click(type);
    expect(
      (await screen.findByLabelText<HTMLInputElement>("project_id")).value,
    ).toBe("p1, p2");

    fireEvent.click(add);
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Add webhook" }),
    );
    await waitFor(() =>
      expect(backend.argsOf("notification_register")[0]?.target).toEqual({
        type: "cloudflare-account",
        accountId: "a1",
        alertTypes: [
          {
            type: "pages",
            filters: { event: ["FAILED"], project_id: ["p1", "p2"] },
          },
        ],
      }),
    );
  });
});

describe("a PostHog key for one project", () => {
  test("can register an alert of the project that the user enters", async () => {
    const product = connection(ServiceId.Posthog, "Product");
    const backend = backendFor(product, {})
      .on("posthog_organizations_list", () => stale(null, "permission-denied"))
      .on("posthog_alerts_list", () =>
        fresh({
          items: [
            { id: "al", name: "Signups", insightName: null, enabled: true },
          ],
          nextPage: null,
        }),
      );
    renderApp(backend, screenOf(product, "automatic"));
    fireEvent.input(await screen.findByLabelText("Project ID"), {
      target: { value: "42" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Open project" }));
    expect(await screen.findByRole("radio", { name: "Signups" })).toBeTruthy();
    expect(backend.argsOf("posthog_alerts_list")).toEqual([
      { connectionId: product.id, projectId: "42" },
    ]);
  });
});

describe("existing notifications", () => {
  test("turn off for this device only", async () => {
    const lab = connection(ServiceId.Grafana, "Lab");
    const backend = backendFor(lab, {});
    renderApp(backend, screenOf(lab));
    const toggle = await screen.findByRole("switch");
    fireEvent.click(toggle);
    await waitFor(() =>
      expect(backend.argsOf("notifications_disable")).toEqual([
        { connectionId: lab.id },
      ]),
    );
    await waitFor(() =>
      expect(screen.getByRole("switch").getAttribute("aria-checked")).toBe(
        "false",
      ),
    );
  });

  test("name the webhooks that the app could not remove", async () => {
    const lab = connection(ServiceId.Sentry, "Shop");
    const backend = backendFor(lab, { registrations: [registration] });
    backend.on("notifications_delete", () => {
      backend.on("notifications_list", () => []);
      return {
        remaining: [
          { ...registration, failure: { code: "permission-denied" } },
        ],
      };
    });
    renderApp(backend, screenOf(lab));
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete notifications" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("deletes the webhooks");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    expect(
      await screen.findByText("Some webhooks are still in Sentry"),
    ).toBeTruthy();
    expect(screen.getByText("Storefront")).toBeTruthy();
  });

  test("that the relay lost can only be set up again", async () => {
    const lab = connection(ServiceId.Grafana, "Lab");
    renderApp(backendFor(lab, { state: "missing" as never }), screenOf(lab));
    expect(
      await screen.findByRole("button", { name: "Set up again" }),
    ).toBeTruthy();
    expect(screen.queryByRole("switch")).toBeNull();
  });

  test("are offered for removal before the connection is deleted", async () => {
    const shop = connection(ServiceId.Sentry, "Shop");
    const backend = backendFor(shop, { registrations: [registration] });
    renderApp(backend, anyDashHref("c", shop.id));
    fireEvent.click(await screen.findByRole("button", { name: "More" }));
    fireEvent.click(
      await screen.findByRole("menuitem", { name: "Delete connection" }),
    );
    const link = await screen.findByRole("link", { name: "Remove them first" });
    expect(link.getAttribute("href")).toBe(screenOf(shop));
  });
});

test("the texts of a check are translated for the Rust shell", async () => {
  const backend = new FakeBackend();
  renderApp(backend, anyDashHref());
  await waitFor(() =>
    expect(backend.argsOf("notification_texts_set").length).toBe(1),
  );
  const [{ texts }] = backend.argsOf("notification_texts_set") as [
    { texts: Record<string, string> },
  ];
  expect(Object.keys(texts).sort()).toEqual([
    "projectFailed",
    "projectHealthy",
    "projectInactive",
    "projectRemoved",
    "projectUnhealthy",
    "sitemapErrors",
    "sitemapWarnings",
  ]);
});
