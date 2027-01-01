// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

function openModels(responses: Values = {}) {
  const calls: { action: string; input: Values }[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage"] },
    },
    "model.list": [
      {
        Provider: "alpha",
        ID: "old-model",
        Deprecated: true,
        RetiresAt: new Date(2030, 0, 2, 15, 26, 30).toISOString(),
      },
    ],
    "model.review": [],
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, input: JSON.parse(inputJson) });
    if (action === "model.set")
      return Response.json({ code: "internal" }, { status: 500 });
    const result = await results[action];
    if (result instanceof Response) return result.clone();
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  return calls;
}

async function openCatalog(calls: { action: string; input: Values }[]) {
  await screen.findByRole("region", { name: "Models table" });
  await waitFor(() =>
    expect(calls.map(({ action }) => action)).toContain("model.review"),
  );
}

const modelSetInputs = (calls: { action: string; input: Values }[]) =>
  calls
    .filter(({ action }) => action === "model.set")
    .map(({ input }) => input);

test("both model forms expose the deprecation override", async () => {
  const calls = openModels();
  await openCatalog(calls);

  fireEvent.click(
    await screen.findByRole("button", { name: "Edit old-model from alpha" }),
  );
  const edit = screen.getByLabelText<HTMLInputElement>(/^Deprecated/);
  expect(edit.checked).toBe(true);
  expect(screen.getByLabelText<HTMLInputElement>(/^Retirement/).value).toBe(
    "2030-01-02T15:26",
  );
  fireEvent.click(edit);
  fireEvent.submit(edit.closest("form")!);
  await expect.poll(() => modelSetInputs(calls).length).toBe(1);
  expect(modelSetInputs(calls)[0]).toEqual({
    Provider: "alpha",
    ID: "old-model",
    Clear: ["Deprecated"],
  });
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  fireEvent.click(screen.getByRole("button", { name: "+ Update model" }));
  const update = screen.getByLabelText<HTMLInputElement>(/^Deprecated/);
  expect(update.checked).toBe(false);
  fireEvent.change(screen.getByLabelText(/^Provider name/), {
    target: { value: "beta" },
  });
  fireEvent.change(screen.getByLabelText(/^Upstream model ID/), {
    target: { value: "new-model" },
  });
  fireEvent.click(update);
  fireEvent.submit(update.closest("form")!);
  await expect.poll(() => modelSetInputs(calls).length).toBe(2);
  expect(modelSetInputs(calls)[1]).toEqual({
    Provider: "beta",
    ID: "new-model",
    Deprecated: true,
  });
});

test("clearing a model retirement keeps the deprecation override", async () => {
  const calls = openModels();
  await openCatalog(calls);

  fireEvent.click(
    await screen.findByRole("button", { name: "Edit old-model from alpha" }),
  );
  const retirement = screen.getByLabelText<HTMLInputElement>(/^Retirement/);
  expect(screen.getByLabelText<HTMLInputElement>(/^Deprecated/).checked).toBe(
    true,
  );
  fireEvent.change(retirement, { target: { value: "" } });
  fireEvent.submit(retirement.closest("form")!);
  await expect.poll(() => modelSetInputs(calls).length).toBe(1);
  expect(modelSetInputs(calls)[0]).toEqual({
    Provider: "alpha",
    ID: "old-model",
    Clear: ["RetiresAt"],
  });
});
