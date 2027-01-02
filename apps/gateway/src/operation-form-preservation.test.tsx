// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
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
  window.localStorage.clear();
  rs.restoreAllMocks();
});

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Permissions: { w: ["view", "use", "manage", "manage_keys"] },
};

function mockGateway(responses: Record<string, unknown>) {
  const calls: { action: string; input: Values }[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson) as Values;
    calls.push({ action, input });
    if (action === "provider.delete" || action === "model.set")
      return Response.json(
        { code: "unavailable", requestId: `${action}-1` },
        { status: 503 },
      );
    const results: Record<string, unknown> = {
      "identity.list": directory,
      ...responses,
    };
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  return calls;
}

test("provider deletion submits the selected stored name with U+FEFF", async () => {
  const name = "\uFEFFnorth";
  const calls = mockGateway({
    "provider.list": [
      { Name: "north", Mock: true, Steps: [{ Status: 200, Body: "ok" }] },
      {
        Name: name,
        Mock: true,
        Steps: [
          { Status: 200, Body: "ok" },
          { Status: 200, Body: "ok" },
        ],
      },
    ],
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/providers");
  render(<Console />);
  await waitFor(() =>
    expect(document.querySelectorAll("article.entity-card")).toHaveLength(2),
  );
  const card = Array.from(
    document.querySelectorAll<HTMLElement>("article.entity-card"),
  ).find((item) => item.querySelector("h2")?.textContent === name);
  expect(card).toBeTruthy();
  fireEvent.click(within(card!).getByRole("button", { name: "Delete" }));
  const dialog = within(await screen.findByRole("dialog"));
  const field = dialog.getByLabelText<HTMLInputElement>("Name");
  expect(field.value).toBe(name);
  expect(field.readOnly).toBe(true);
  fireEvent.click(
    dialog.getByRole("checkbox", { name: "Remove this provider" }),
  );
  fireEvent.click(dialog.getByRole("button", { name: "Delete provider" }));
  await waitFor(() =>
    expect(calls.some((call) => call.action === "provider.delete")).toBe(true),
  );
  expect(
    calls.find((call) => call.action === "provider.delete")!.input,
  ).toEqual({ Name: name });
});

test("a model edit submits the selected stored upstream ID with U+FEFF", async () => {
  const id = "\uFEFFchat";
  const calls = mockGateway({
    "model.list": [
      { Provider: "north", ID: "chat", Context: 512, Stale: false },
      { Provider: "north", ID: id, Context: 512, Stale: false },
    ],
    "model.review": [],
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  await screen.findByRole("region", { name: "Models table" });
  const row = Array.from(
    document.querySelectorAll<HTMLTableRowElement>("tbody tr"),
  ).find((item) => item.querySelector(".cell-strong")?.textContent === id);
  expect(row).toBeTruthy();
  fireEvent.click(within(row!).getByRole("button", { name: /^Edit/ }));
  const dialog = within(await screen.findByRole("dialog"));
  const field = dialog.getByLabelText<HTMLInputElement>("Upstream model ID");
  expect(field.value).toBe(id);
  expect(field.readOnly).toBe(true);
  fireEvent.change(dialog.getByLabelText(/Context limit/), {
    target: { value: "2048" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Update model" }));
  await waitFor(() =>
    expect(calls.some((call) => call.action === "model.set")).toBe(true),
  );
  expect(calls.find((call) => call.action === "model.set")!.input).toEqual({
    Provider: "north",
    ID: id,
    Context: 2048,
  });
});
