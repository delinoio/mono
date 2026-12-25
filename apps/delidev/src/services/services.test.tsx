// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { hrefOf } from "../router.tsx";
import {
  connection,
  FakeBackend,
  fresh,
  stale,
} from "../testing/fake-backend.ts";
import { renderApp } from "../testing/render.tsx";
import { ServiceId } from "../types.ts";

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
    renderApp(backend, hrefOf("c", lab.id, "alerts", "f1"));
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
    renderApp(backend, hrefOf("c", lab.id, "alerts", "f1"));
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
      hrefOf("c", lab.id, "alerts", "f1"),
    );
    const detail = await screen.findByRole("region", { name: "Alert" });
    expect(await within(detail).findByText(/Data from/)).toBeTruthy();
  });

  test("the home screen counts the firing alerts", async () => {
    renderApp(
      new FakeBackend([connection(ServiceId.Grafana, "Lab")], {
        grafana_alerts_list: () => fresh([alert]),
      }),
    );
    const list = await screen.findByRole("list", { name: "Connections" });
    expect(await within(list).findByText("1 firing")).toBeTruthy();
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
      hrefOf("c", db.id, "project", "p"),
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
    );
    const list = await screen.findByRole("list", { name: "Needs attention" });
    const links = await within(list).findAllByRole("link");
    expect(links.map((link) => link.textContent)).toEqual([
      "shopDB, Unhealthy",
    ]);
  });
});

describe("Firebase", () => {
  test("an open project says why the list failed, not that it is missing", async () => {
    const apps = connection(ServiceId.Firebase, "Apps");
    renderApp(
      new FakeBackend([apps], {
        firebase_projects_list: () => stale(null, "credential-expired"),
      }),
      hrefOf("c", apps.id, "project", "acme"),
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
      hrefOf("c", apps.id, "project", "late"),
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
    renderApp(backend, hrefOf("c", apps.id, "project", "acme"));
    expect(await screen.findByText("com.acme.app")).toBeTruthy();
    expect(screen.getByText("iOS")).toBeTruthy();
  });
});
