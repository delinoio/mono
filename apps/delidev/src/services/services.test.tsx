// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { anyDashHref } from "../tools.ts";
import {
  connection,
  FakeBackend,
  fresh,
  stale,
} from "../testing/fake-backend.ts";
import { go, renderApp } from "../testing/render.tsx";
import { Access, ServiceId, SignInMethod } from "../types.ts";
import { completeName, type DnsRecord } from "./cloudflare.tsx";
import { segmentsOf } from "../ui/chart.tsx";
import { dateRange } from "./search-console.tsx";

const page = <T,>(...items: T[]) => fresh({ items, nextPage: null });
const input = (label: string | RegExp, value: string) =>
  fireEvent.input(screen.getByLabelText(label), { target: { value } });

describe("Grafana", () => {
  const alert = {
    fingerprint: "f1",
    name: "High memory",
    labels: { alertname: "High memory", instance: "db-1" },
    annotations: { summary: "Above 92%", __dashboardUid__: "hidden" },
    startedAt: "2026-01-01T00:00:00Z",
    updatedAt: null,
    webUrl: null,
  };

  test("a silence uses all labels of the alert and shows them first", async () => {
    const lab = connection(ServiceId.Grafana, "Lab");
    const backend = new FakeBackend([lab], {
      grafana_alerts_list: () => fresh([alert]),
      grafana_silence_create: () => ({}),
    });
    renderApp(backend, anyDashHref("c", lab.id, "alerts", "f1"));
    fireEvent.click(await screen.findByRole("button", { name: "Silence" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Silence High memory?",
    });
    expect(within(dialog).getByText("instance=db-1")).toBeTruthy();
    expect(screen.queryByText("hidden")).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "Silence" }));
    await waitFor(() =>
      expect(backend.argsOf("grafana_silence_create")).toEqual([
        {
          connectionId: lab.id,
          matchers: [
            { name: "alertname", value: "High memory" },
            { name: "instance", value: "db-1" },
          ],
          durationMs: 3_600_000,
          comment: "Silenced in DeliDev",
        },
      ]),
    );
  });

  test("a silence is created one time, and an unclear failure says so", async () => {
    const lab = connection(ServiceId.Grafana, "Lab");
    const answer = Promise.withResolvers<unknown>();
    const backend = new FakeBackend([lab], {
      grafana_alerts_list: () => fresh([alert]),
      grafana_silence_create: () => answer.promise,
    });
    renderApp(backend, anyDashHref("c", lab.id, "alerts", "f1"));
    fireEvent.click(await screen.findByRole("button", { name: "Silence" }));
    const dialog = await screen.findByRole("dialog");
    const form = dialog.querySelector("form");
    if (!form) throw new Error("no form");
    fireEvent.submit(form);
    fireEvent.submit(form);
    expect(backend.argsOf("grafana_silence_create").length).toBe(1);
    answer.reject({ code: "timed-out" });
    expect(
      await within(dialog).findByText(/The change may have been made/),
    ).toBeTruthy();
    const reads = backend.argsOf("grafana_alerts_list").length;
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(backend.argsOf("grafana_alerts_list").length).toBeGreaterThan(
        reads,
      ),
    );
  });

  test("an open alert shows the age of old data", async () => {
    const lab = connection(ServiceId.Grafana, "Lab");
    renderApp(
      new FakeBackend([lab], {
        grafana_alerts_list: () => stale([alert], "unreachable"),
      }),
      anyDashHref("c", lab.id, "alerts", "f1"),
    );
    const detail = await screen.findByRole("region", { name: "Alert" });
    expect(await within(detail).findByText(/Data from/)).toBeTruthy();
  });

  test("the home screen counts the firing alerts", async () => {
    renderApp(
      new FakeBackend([connection(ServiceId.Grafana, "Lab")], {
        grafana_alerts_list: () => fresh([alert]),
      }),
      anyDashHref(),
    );
    const list = await screen.findByRole("list", { name: "Connections" });
    expect(await within(list).findByText("1 firing")).toBeTruthy();
  });
});

describe("Cloudflare", () => {
  const zone = {
    id: "z1",
    name: "example.com",
    status: "active",
    paused: false,
    account: { id: "a1", name: "Acme" },
  };
  const record: DnsRecord = {
    id: "r1",
    name: "staging.example.com",
    type: "A",
    content: "203.0.113.24",
    ttl: 120,
    proxied: true,
    proxiable: true,
    priority: null,
    comment: null,
    editable: true,
  };

  function dns(fields = {}) {
    const cloudflare = connection(ServiceId.Cloudflare, "Sites", fields);
    const backend = new FakeBackend([cloudflare], {
      cloudflare_zones_list: () => page(zone),
      cloudflare_dns_records_list: () => page(record),
      cloudflare_dns_record_create: () => record,
      cloudflare_dns_record_update: () => record,
      cloudflare_dns_record_delete: () => null,
      cloudflare_cache_purge: () => null,
    });
    return { cloudflare, backend };
  }

  test("completes the name of a record with the zone", () => {
    expect(completeName(" www ", "example.com")).toBe("www.example.com");
    expect(completeName("@", "example.com")).toBe("example.com");
    expect(completeName("example.com", "example.com")).toBe("example.com");
    expect(completeName("a.example.com.", "example.com")).toBe("a.example.com");
    expect(completeName("www.EXAMPLE.COM", "example.com")).toBe(
      "www.example.com",
    );
    expect(completeName("EXAMPLE.COM.", "example.com")).toBe("example.com");
    expect(completeName("notexample.com", "example.com")).toBe(
      "notexample.com.example.com",
    );
  });

  test("an update confirms the old record and keeps the other values", async () => {
    const { cloudflare, backend } = dns();
    renderApp(backend, anyDashHref("c", cloudflare.id, "dns", "z1", "r1"));
    await screen.findByLabelText(/Content of the A record/);
    input(/Content of the A record/, "203.0.113.99");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Change staging.example.com?",
    });
    expect(dialog.textContent).toContain("203.0.113.99");
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(backend.argsOf("cloudflare_dns_record_update")).toEqual([
        {
          connectionId: cloudflare.id,
          zoneId: "z1",
          expected: {
            id: "r1",
            name: "staging.example.com",
            type: "A",
            content: "203.0.113.24",
          },
          record: {
            type: "A",
            name: "staging.example.com",
            content: "203.0.113.99",
            ttl: 120,
            proxied: true,
          },
        },
      ]),
    );
  });

  test("a deletion names the record and its content", async () => {
    const { cloudflare, backend } = dns();
    renderApp(backend, anyDashHref("c", cloudflare.id, "dns", "z1", "r1"));
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete record" }),
    );
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete staging.example.com?",
    });
    expect(dialog.textContent).toContain("203.0.113.24");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(backend.argsOf("cloudflare_dns_record_delete").length).toBe(1),
    );
  });

  test("the records are read again after an unclear failure", async () => {
    const { cloudflare, backend } = dns();
    backend.on("cloudflare_dns_record_delete", () => {
      throw { code: "unreadable-response" };
    });
    renderApp(backend, anyDashHref("c", cloudflare.id, "dns", "z1", "r1"));
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete record" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await within(dialog).findByText(/The change may have been made/);
    const reads = backend.argsOf("cloudflare_dns_records_list").length;
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(
        backend.argsOf("cloudflare_dns_records_list").length,
      ).toBeGreaterThan(reads),
    );
  });

  test("a link uses the zone that it names, also from a later page", async () => {
    const { cloudflare, backend } = dns();
    backend.on("cloudflare_zones_list", ({ page: number }) =>
      number === 2
        ? page({ ...zone, id: "z2", name: "late.test" })
        : fresh({ items: [zone], nextPage: 2 }),
    );
    renderApp(backend, anyDashHref("c", cloudflare.id, "dns", "z2", "new"));
    expect(await screen.findByText(/Use @ for late.test/)).toBeTruthy();
    expect(
      backend
        .argsOf("cloudflare_dns_records_list")
        .every(({ zoneId }) => zoneId === "z2"),
    ).toBe(true);
  });

  test("an unknown zone offers no change in another one", async () => {
    const { cloudflare, backend } = dns();
    renderApp(backend, anyDashHref("c", cloudflare.id, "cache", "gone"));
    expect(await screen.findByText(/does not exist any more/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Clear" })).toBeNull();
  });

  test("an open record says why the list failed", async () => {
    const { cloudflare, backend } = dns();
    backend.on("cloudflare_dns_records_list", () => stale(null, "timed-out"));
    renderApp(backend, anyDashHref("c", cloudflare.id, "dns", "z1", "r1"));
    const detail = await screen.findByRole("region", { name: "DNS record" });
    expect(
      await within(detail).findByText(/did not answer in time/),
    ).toBeTruthy();
    expect(within(detail).queryByText(/does not exist/)).toBeNull();
  });

  test("read access cannot change records", async () => {
    const { cloudflare, backend } = dns({
      signInMethod: SignInMethod.Browser,
      access: Access.Read,
    });
    renderApp(backend, anyDashHref("c", cloudflare.id, "dns", "z1", "r1"));
    for (const name of ["Save", "Delete record"]) {
      const button = await screen.findByRole("button", { name });
      expect(button.hasAttribute("disabled")).toBe(true);
    }
    expect(screen.queryByRole("button", { name: "Add record" })).toBeNull();
    // A phone hides the list, so the form also offers the access.
    const detail = screen.getByRole("region", { name: "DNS record" });
    expect(
      within(detail).getByRole("button", { name: "Allow changes" }),
    ).toBeTruthy();
  });

  test("a purge lists the addresses before it clears them", async () => {
    const { cloudflare, backend } = dns();
    renderApp(backend, anyDashHref("c", cloudflare.id, "cache"));
    await screen.findByLabelText("Addresses");
    input("Addresses", "https://example.com/a\n\n https://example.com/b ");
    fireEvent.click(screen.getByRole("button", { name: "Clear" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Clear 2 addresses of example.com from the cache?",
    });
    expect(within(dialog).getAllByRole("listitem").length).toBe(2);
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear" }));
    await waitFor(() =>
      expect(backend.argsOf("cloudflare_cache_purge")).toEqual([
        {
          connectionId: cloudflare.id,
          zoneId: "z1",
          zoneName: "example.com",
          scope: {
            type: "urls",
            urls: ["https://example.com/a", "https://example.com/b"],
          },
        },
      ]),
    );
  });

  test("a failed deployment needs attention", async () => {
    const cloudflare = connection(ServiceId.Cloudflare, "Sites");
    renderApp(
      new FakeBackend([cloudflare], {
        cloudflare_accounts_list: () => page({ id: "a1", name: "Acme" }),
        cloudflare_pages_projects_list: () =>
          page(
            {
              name: "docs",
              productionBranch: "main",
              latestDeployment: { status: "failed", createdAt: null },
            },
            { name: "new", productionBranch: "main", latestDeployment: null },
          ),
      }),
      anyDashHref(),
    );
    const list = await screen.findByRole("list", { name: "Needs attention" });
    const link = await within(list).findByRole("link");
    expect(link.getAttribute("href")).toBe(
      anyDashHref("c", cloudflare.id, "deployments", "a1", "pages", "docs"),
    );
  });
});

describe("PostHog", () => {
  const insight = (result: object) => ({
    id: "i1",
    name: "Users",
    description: null,
    kind: null,
    updatedAt: null,
    webUrl: "https://posthog.test/i1",
    calculatedAt: null,
    result,
  });

  function posthog(result: object) {
    const product = connection(ServiceId.Posthog, "Product");
    const backend = new FakeBackend([product], {
      posthog_organizations_list: () => page({ id: "o", name: "Acme" }),
      posthog_projects_list: () => page({ id: "1", name: "Web" }),
      posthog_insights_list: () => page(insight(result)),
      posthog_insight_read: () => fresh(insight(result)),
    });
    return { product, backend };
  }

  test("the values of a chart are also in a table", async () => {
    const { product, backend } = posthog({
      type: "series",
      series: [
        {
          label: "Web",
          total: 3,
          points: [
            { label: "Mon", value: 1 },
            { label: "Tue", value: 1234 },
          ],
        },
      ],
    });
    renderApp(backend, anyDashHref("c", product.id, "insights", "1", "i1"));
    const chart = await screen.findByRole("img", { name: /Chart of Users/ });
    const cells = [...document.querySelectorAll("td")].map(
      (cell) => cell.textContent,
    );
    expect(cells).toEqual(["Mon", "1", "Tue", "1,234"]);

    const legend = () => document.querySelector("figcaption")?.textContent;
    expect(legend()).toContain("1,234");
    fireEvent.keyDown(chart, { key: "ArrowLeft" });
    expect(legend()).toMatch(/^Mon1 Web/);
  });

  test("a missing value is a gap and not a zero", async () => {
    expect(
      segmentsOf([
        { label: "a", value: 1 },
        { label: "b", value: null },
        { label: "c", value: 0 },
        { label: "d", value: 2 },
      ]),
    ).toEqual([
      [{ at: 0, value: 1 }],
      [
        { at: 2, value: 0 },
        { at: 3, value: 2 },
      ],
    ]);
    const { product, backend } = posthog({
      type: "series",
      series: [
        { label: "Web", total: null, points: [{ label: "Mon", value: null }] },
      ],
    });
    renderApp(backend, anyDashHref("c", product.id, "insights", "1", "i1"));
    await screen.findByRole("img", { name: /Chart of Users/ });
    expect(document.querySelector("td:last-child")?.textContent).toBe("–");
  });

  test("another project replaces the one of the route", async () => {
    const { product, backend } = posthog({ type: "unsupported" });
    backend.on("posthog_projects_list", () =>
      page({ id: "1", name: "Web" }, { id: "2", name: "Mobile" }),
    );
    renderApp(backend, anyDashHref("c", product.id, "insights", "1", "i1"));
    fireEvent.click(await screen.findByRole("combobox", { name: /Project/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Mobile" }));
    await waitFor(() =>
      expect(window.location.hash).toBe(
        anyDashHref("c", product.id, "insights", "2"),
      ),
    );
    await waitFor(() =>
      expect(backend.argsOf("posthog_insights_list").at(-1)).toMatchObject({
        projectId: "2",
      }),
    );
  });

  test("an unknown result links to PostHog", async () => {
    const { product, backend } = posthog({ type: "unsupported" });
    renderApp(backend, anyDashHref("c", product.id, "insights", "1", "i1"));
    expect(
      await screen.findByText(/cannot show this kind of insight/),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "Open in the browser" }),
    );
    expect(backend.argsOf("link_open").length).toBe(1);
  });

  test("a key for one project opens the project that the user enters", async () => {
    const { product, backend } = posthog({ type: "unsupported" });
    backend.on("posthog_organizations_list", () =>
      stale(null, "permission-denied"),
    );
    renderApp(backend, anyDashHref("c", product.id));
    await screen.findByLabelText("Project ID");
    input("Project ID", " 42 ");
    fireEvent.click(screen.getByRole("button", { name: "Open project" }));
    await waitFor(() =>
      expect(window.location.hash).toBe(
        anyDashHref("c", product.id, "insights", "42"),
      ),
    );
  });

  test("a key for one project keeps the project and stays available", async () => {
    const { product, backend } = posthog({ type: "unsupported" });
    backend.on("posthog_organizations_list", () =>
      stale(null, "permission-denied"),
    );
    window.localStorage.setItem(`delidev.choice.${product.id}.project`, "42");
    renderApp(backend, anyDashHref());
    await screen.findByRole("list", { name: "Connections" });
    await waitFor(() =>
      expect(backend.argsOf("posthog_insights_list")).toEqual([
        { connectionId: product.id, projectId: "42" },
      ]),
    );
    expect(screen.queryByText("Not available")).toBeNull();

    await go(anyDashHref("c", product.id));
    expect(await screen.findByText(/Project 42/)).toBeTruthy();
    fireEvent.click(
      screen.getByRole("link", { name: "Select another project" }),
    );
    expect(await screen.findByLabelText("Project ID")).toBeTruthy();
  });
});

describe("Supabase", () => {
  test("an open project shows the age of old data", async () => {
    const db = connection(ServiceId.Supabase, "DB");
    const paused = {
      id: "p",
      name: "shop",
      organization: null,
      region: null,
      status: "inactive",
      createdAt: null,
      webUrl: null,
    };
    renderApp(
      new FakeBackend([db], {
        supabase_projects_list: () => stale([paused], "unreachable"),
      }),
      anyDashHref("c", db.id, "project", "p"),
    );
    const detail = await screen.findByRole("region", { name: "Project" });
    expect(await within(detail).findByText(/Data from/)).toBeTruthy();
    expect(within(detail).getByRole("heading", { name: "shop" })).toBeTruthy();
  });

  test("a broken project needs attention, a paused one does not", async () => {
    const project = (id: string, status: string) => ({
      id,
      name: id,
      organization: "acme",
      region: "eu",
      status,
      createdAt: null,
      webUrl: null,
    });
    renderApp(
      new FakeBackend([connection(ServiceId.Supabase, "DB")], {
        supabase_projects_list: () =>
          fresh([
            project("shop", "unhealthy"),
            project("old", "inactive"),
            project("new", "a-future-status"),
          ]),
      }),
      anyDashHref(),
    );
    const list = await screen.findByRole("list", { name: "Needs attention" });
    const links = await within(list).findAllByRole("link");
    expect(links.map((link) => link.textContent)).toEqual([
      "shopDB, Unhealthy",
    ]);
  });
});

describe("Search Console", () => {
  test("asks for complete days in Pacific Time", () => {
    // 2026-01-10 05:00 UTC is still January 9 in California.
    expect(dateRange(7, Date.UTC(2026, 0, 10, 5))).toEqual({
      startDate: "2025-12-31",
      endDate: "2026-01-06",
    });
  });

  test("counts days and not hours when the clocks change", () => {
    // The clocks of California changed on March 8, 2026.
    expect(dateRange(28, Date.parse("2026-03-20T07:30:00Z"))).toEqual({
      startDate: "2026-02-18",
      endDate: "2026-03-17",
    });
    expect(dateRange(7, Date.parse("2026-03-11T07:30:00Z")).endDate).toBe(
      "2026-03-08",
    );
  });

  test("names the age of the chart separately", async () => {
    const search = connection(ServiceId.SearchConsole, "Search");
    const row = (key: string | null) => ({
      key,
      clicks: 1,
      impressions: 2,
      ctr: 0.5,
      position: 1,
    });
    renderApp(
      new FakeBackend([search], {
        search_console_sites_list: () =>
          fresh([{ id: "https://a.test/", permission: "owner" }]),
        search_console_performance_read: ({ input }) =>
          (input as { dimension?: string }).dimension === "date"
            ? stale([row("2026-01-01"), row("2026-01-02")], "service-failed")
            : fresh([row(null)]),
      }),
      anyDashHref("c", search.id, "performance", "https://a.test/"),
    );
    expect(await screen.findByText(/Data from/)).toBeTruthy();
    expect(screen.getByRole("img", { name: /Clicks per day/ })).toBeTruthy();
  });

  test("requests no data for a site that is not verified", async () => {
    const search = connection(ServiceId.SearchConsole, "Search");
    const backend = new FakeBackend([search], {
      search_console_sites_list: () =>
        fresh([{ id: "https://a.test/", permission: "unverified" }]),
    });
    renderApp(
      backend,
      anyDashHref("c", search.id, "performance", "https://a.test/"),
    );
    expect(await screen.findByText(/Verify this site/)).toBeTruthy();
    expect(backend.argsOf("search_console_performance_read")).toEqual([]);
  });
});

describe("Firebase", () => {
  test("an open project says why the list failed, not that it is missing", async () => {
    const apps = connection(ServiceId.Firebase, "Apps");
    renderApp(
      new FakeBackend([apps], {
        firebase_projects_list: () => stale(null, "credential-expired"),
      }),
      anyDashHref("c", apps.id, "project", "acme"),
    );
    const detail = await screen.findByRole("region", { name: "Project" });
    expect(
      await within(detail).findByRole("link", { name: "Fix the access" }),
    ).toBeTruthy();
    expect(within(detail).queryByText(/does not exist/)).toBeNull();
  });

  test("finds the project of a link on a later page", async () => {
    const apps = connection(ServiceId.Firebase, "Apps");
    const project = (id: string) => ({ id, name: id, webUrl: null });
    renderApp(
      new FakeBackend([apps], {
        firebase_projects_list: ({ pageToken }) =>
          fresh(
            pageToken === "2"
              ? { items: [project("late")], nextPageToken: null }
              : { items: [project("first")], nextPageToken: "2" },
          ),
        firebase_apps_list: () => fresh({ items: [], nextPageToken: null }),
      }),
      anyDashHref("c", apps.id, "project", "late"),
    );
    expect(await screen.findByRole("heading", { name: "late" })).toBeTruthy();
  });

  test("lists the apps of a project", async () => {
    const apps = connection(ServiceId.Firebase, "Apps");
    const backend = new FakeBackend([apps], {
      firebase_projects_list: () =>
        fresh({
          items: [{ id: "acme", name: null, webUrl: null }],
          nextPageToken: null,
        }),
      firebase_apps_list: () =>
        fresh({
          items: [
            {
              id: "1",
              name: null,
              platform: "ios",
              namespace: "com.acme.app",
            },
          ],
          nextPageToken: null,
        }),
    });
    renderApp(backend, anyDashHref("c", apps.id, "project", "acme"));
    expect(await screen.findByText("com.acme.app")).toBeTruthy();
    expect(screen.getByText("iOS")).toBeTruthy();
  });
});
