// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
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

interface Submitted {
  action: string;
  input: Values;
}

function routePreview(input: Values) {
  const quick = input.Task === "quick";
  const cap = typeof input.MaxTokens === "number" ? input.MaxTokens : 256;
  return {
    Routes: [
      { Provider: "north", Model: "small", Key: "key-north" },
      { Provider: "south", Model: "large", Key: "key-south" },
    ],
    Quotes: [
      { Expected: cap * 1000, Maximum: cap * 1000, Known: true },
      { Expected: cap * 4000, Maximum: cap * 4000, Known: true },
    ],
    Denial: "",
    Selected: quick ? 1 : 0,
  };
}

/** Opens Aliases with a two-route alias whose task rule selects its second route. */
async function openAliases() {
  const submitted: Submitted[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use"] },
    },
    "alias.list": [
      {
        Name: "coding",
        Strategy: "priority",
        Routes: [
          { Provider: "north", Model: "small", Context: 4096 },
          { Provider: "south", Model: "large", Context: 8192 },
        ],
        Rules: [{ Name: "quick", Task: "quick", Model: "large" }],
      },
    ],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "simulate" || action === "estimate") {
      const input = JSON.parse(inputJson) as Values;
      submitted.push({ action, input });
      return Response.json({
        requestId: `${action}-${submitted.length}`,
        resultJson: JSON.stringify(routePreview(input)),
      });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for coding" });
  return submitted;
}

function preview() {
  return screen
    .getByRole("heading", { name: "Decision preview" })
    .closest("article") as HTMLElement;
}

function candidate(preview: HTMLElement, label: string) {
  const list = within(preview).getByRole("list", { name: "Candidate routes" });
  return within(list)
    .getAllByRole("listitem")
    .find((item) => within(item).queryByText(label) !== null) as HTMLElement;
}

test("the inline simulator submits Task and MaxTokens separately from Input", async () => {
  const submitted = await openAliases();
  fireEvent.click(screen.getByRole("button", { name: "Simulate coding" }));
  fireEvent.change(screen.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  const input = screen.getByLabelText("Input") as HTMLTextAreaElement;
  const task = screen.getByLabelText("Task (optional)") as HTMLInputElement;
  const maxTokens = screen.getByLabelText(
    "Output token cap (optional)",
  ) as HTMLInputElement;

  // Typing "quick" in Input does not set the Task that the rule matches.
  fireEvent.change(input, { target: { value: "quick" } });
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID simulate-1")).toBeTruthy();
  expect(submitted.at(-1)).toEqual({
    action: "simulate",
    input: { Key: "vk_1", Model: "coding", Text: "quick" },
  });
  expect(
    within(candidate(preview(), "north / small")).getByText(
      "Selected for execution",
    ),
  ).toBeTruthy();

  fireEvent.change(task, { target: { value: " quick " } });
  fireEvent.change(maxTokens, { target: { value: "64" } });
  expect(screen.getByText("Ready to simulate")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID simulate-2")).toBeTruthy();
  expect(submitted.at(-1)).toEqual({
    action: "simulate",
    input: {
      Key: "vk_1",
      Model: "coding",
      Text: "quick",
      Task: "quick",
      MaxTokens: 64,
    },
  });
  expect(
    within(candidate(preview(), "south / large")).getByText(
      "Selected for execution",
    ),
  ).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));
  expect(await screen.findByText("Request ID estimate-3")).toBeTruthy();
  expect(submitted.at(-1)).toEqual({
    action: "estimate",
    input: {
      Key: "vk_1",
      Model: "coding",
      Text: "quick",
      Task: "quick",
      MaxTokens: 64,
    },
  });

  fireEvent.change(maxTokens, { target: { value: "1.5" } });
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(screen.getByRole("alert").textContent).toBe(
    "Enter a whole number for Output token cap.",
  );
  expect(submitted).toHaveLength(3);
});

test("the row estimate form exposes and submits Task and MaxTokens", async () => {
  const submitted = await openAliases();
  fireEvent.click(screen.getByRole("button", { name: "Estimate coding" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(
    (dialog.getByLabelText("Model alias (optional)") as HTMLInputElement).value,
  ).toBe("coding");
  expect(dialog.getByLabelText("Task (optional)")).toBeTruthy();
  expect(dialog.getByLabelText("Output token cap (optional)")).toBeTruthy();

  fireEvent.change(dialog.getByLabelText("Virtual key ID"), {
    target: { value: "vk_9" },
  });
  fireEvent.change(dialog.getByLabelText("Input"), {
    target: { value: "Explain routing" },
  });
  fireEvent.change(dialog.getByLabelText("Task (optional)"), {
    target: { value: "quick" },
  });
  fireEvent.change(dialog.getByLabelText("Output token cap (optional)"), {
    target: { value: "128" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Estimate cost" }));
  await screen.findByText("Selected route");
  expect(submitted).toEqual([
    {
      action: "estimate",
      input: {
        Key: "vk_9",
        Model: "coding",
        Text: "Explain routing",
        Task: "quick",
        MaxTokens: 128,
      },
    },
  ]);
});
