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
  rs.restoreAllMocks();
});

type Call = { action: string; input: Values };

const defaultAliasBody = (content: string, maxTokens?: number) => ({
  messages: [{ role: "user", content }],
  ...(maxTokens === undefined ? {} : { max_tokens: maxTokens }),
});

async function openAliases() {
  const calls: Call[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use"] },
    },
    "alias.list": [{ Name: "alpha", Routes: [] }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "simulate" || action === "estimate") {
      calls.push({ action, input: JSON.parse(inputJson) });
      return Response.json({
        requestId: `${action}-${calls.length}`,
        resultJson: JSON.stringify(
          action === "estimate" ? { MicroUSD: 1234 } : { Decision: "decision" },
        ),
      });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for alpha" });
  return calls;
}

const enter = (label: string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });

test("a blank model alias previews the workspace default alias in both actions", async () => {
  const calls = await openAliases();
  fireEvent.click(
    screen.getByRole("tab", { name: "Simulator & Cost estimator" }),
  );
  enter("Virtual key ID", " vk_synthetic ");
  enter("Input", "Explain this");
  expect(
    screen.getByText("Leave blank to use the workspace default alias."),
  ).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID simulate-1")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));
  expect(await screen.findByText("Request ID estimate-2")).toBeTruthy();
  expect(calls).toEqual([
    {
      action: "simulate",
      input: {
        Key: "vk_synthetic",
        Path: "/v1/chat/completions",
        Body: defaultAliasBody("Explain this"),
      },
    },
    {
      action: "estimate",
      input: {
        Key: "vk_synthetic",
        Path: "/v1/chat/completions",
        Body: defaultAliasBody("Explain this"),
      },
    },
  ]);

  enter("Task (optional)", " quick ");
  enter("Output token cap (optional)", "64");
  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));
  expect(await screen.findByText("Request ID estimate-3")).toBeTruthy();
  expect(calls.at(-1)).toEqual({
    action: "estimate",
    input: {
      Key: "vk_synthetic",
      Path: "/v1/chat/completions",
      Body: defaultAliasBody("Explain this", 64),
      Task: "quick",
    },
  });
});

test("a named model alias still submits Model and Text in both actions", async () => {
  const calls = await openAliases();
  fireEvent.click(
    screen.getByRole("tab", { name: "Simulator & Cost estimator" }),
  );
  enter("Virtual key ID", "vk_synthetic");
  enter("Model alias", "alpha");
  enter("Input", "Explain this");
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID simulate-1")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));
  expect(await screen.findByText("Request ID estimate-2")).toBeTruthy();
  expect(calls).toEqual([
    {
      action: "simulate",
      input: { Key: "vk_synthetic", Model: "alpha", Text: "Explain this" },
    },
    {
      action: "estimate",
      input: { Key: "vk_synthetic", Model: "alpha", Text: "Explain this" },
    },
  ]);
});

test("the row estimate dialog accepts a blank model alias for the default alias", async () => {
  const calls = await openAliases();
  fireEvent.click(screen.getByRole("button", { name: "Estimate alpha" }));
  const dialog = within(screen.getByRole("dialog"));
  const model = dialog.getByLabelText(
    "Model alias (optional)",
  ) as HTMLInputElement;
  expect(model.value).toBe("alpha");
  expect(model.required).toBe(false);
  fireEvent.change(model, { target: { value: "" } });
  expect(model.required).toBe(false);
  expect(model.validity.valid).toBe(true);
  expect(
    screen.getByText(
      "Estimate request cost without sending an inference request. Leave Model alias blank to use the workspace default alias.",
    ),
  ).toBeTruthy();
  fireEvent.change(dialog.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  fireEvent.change(dialog.getByLabelText("Input"), {
    target: { value: "Explain this" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Estimate cost" }));
  await waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0]).toEqual({
    action: "estimate",
    input: {
      Key: "vk_1",
      Path: "/v1/chat/completions",
      Body: defaultAliasBody("Explain this"),
    },
  });
});

test("the row estimate dialog passes task and output token cap in a native default-alias body", async () => {
  const calls = await openAliases();
  fireEvent.click(screen.getByRole("button", { name: "Estimate alpha" }));
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.change(dialog.getByLabelText("Model alias (optional)"), {
    target: { value: "" },
  });
  fireEvent.change(dialog.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  fireEvent.change(dialog.getByLabelText("Input"), {
    target: { value: "Explain this" },
  });
  fireEvent.change(dialog.getByLabelText("Task (optional)"), {
    target: { value: "quick" },
  });
  fireEvent.change(dialog.getByLabelText("Output token cap (optional)"), {
    target: { value: "128" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Estimate cost" }));
  await waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0]).toEqual({
    action: "estimate",
    input: {
      Key: "vk_1",
      Path: "/v1/chat/completions",
      Body: defaultAliasBody("Explain this", 128),
      Task: "quick",
    },
  });
});

test("the row estimate dialog keeps the named alias payload", async () => {
  const calls = await openAliases();
  fireEvent.click(screen.getByRole("button", { name: "Estimate alpha" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(
    dialog.getByLabelText("Model alias (optional)") as HTMLInputElement,
  ).toHaveProperty("value", "alpha");
  fireEvent.change(dialog.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  fireEvent.change(dialog.getByLabelText("Input"), {
    target: { value: "Explain this" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Estimate cost" }));
  await waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0]).toEqual({
    action: "estimate",
    input: { Key: "vk_1", Model: "alpha", Text: "Explain this" },
  });
});
