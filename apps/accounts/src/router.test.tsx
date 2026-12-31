// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
});

async function click(link: HTMLElement) {
  await act(async () => {
    fireEvent.click(link);
  });
  await settle();
}

describe("router history", () => {
  test("reselecting the current sidebar page keeps Back on Home and focuses the heading", async () => {
    const api = createFakeApi();
    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });

    await click(screen.getByRole("link", { name: "Home" }));
    const homeHeading = await screen.findByRole("heading", {
      name: "Delino Accounts",
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(homeHeading));

    await click(screen.getByRole("link", { name: "Billing accounts" }));
    expect(window.location.pathname).toBe("/billing");
    const billingHeading = await screen.findByRole("heading", {
      name: "Billing accounts",
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(billingHeading));

    const activeLink = screen.getByRole("link", { name: "Billing accounts" });
    expect(activeLink.getAttribute("aria-current")).toBe("page");
    const entries = window.history.length;
    await click(activeLink);
    expect(window.history.length).toBe(entries);
    expect(window.location.pathname).toBe("/billing");
    await waitFor(() => expect(document.activeElement).toBe(billingHeading));

    await act(async () => {
      window.history.back();
    });
    await waitFor(() => expect(window.location.pathname).toBe("/"));
    const headingAfterBack = await screen.findByRole("heading", {
      name: "Delino Accounts",
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(headingAfterBack));

    await act(async () => {
      window.history.back();
    });
    await waitFor(() => expect(window.location.pathname).toBe("/billing"));
  });
});
