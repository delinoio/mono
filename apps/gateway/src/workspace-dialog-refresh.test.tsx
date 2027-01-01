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

test("a Models edit form stops submitting after the selected workspace disappears", async () => {
  let workspaces = [
    { ID: "alpha", Name: "Alpha" },
    { ID: "beta", Name: "Beta" },
  ];
  let releaseIdentity: (() => void) | undefined;
  let holdIdentity: Promise<void> | undefined;
  const modelSet: Values[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "identity.list") {
      await holdIdentity;
      return Response.json({
        resultJson: JSON.stringify({
          Actor: "owner",
          InstallationOwner: true,
          Workspaces: workspaces,
          Permissions: {
            alpha: ["view", "manage", "manage_keys"],
            beta: ["view", "manage", "manage_keys"],
          },
        }),
      });
    }
    if (action === "model.set") {
      modelSet.push(JSON.parse(String(inputJson)));
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({
      resultJson: JSON.stringify(
        action === "model.list"
          ? [{ Provider: "alpha", ID: "alpha", Context: "128000" }]
          : [],
      ),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(
    { delinoGatewayWorkspace: "alpha" },
    "",
    "#!/models",
  );
  render(<Console />);
  await screen.findByRole("region", { name: "Models table" });

  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  holdIdentity = new Promise<void>((resolve) => {
    releaseIdentity = resolve;
  });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  fireEvent.click(
    await screen.findByRole("button", { name: "Edit alpha from alpha" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  const context = dialog.getByLabelText<HTMLInputElement>(/Context limit/);
  fireEvent.change(context, { target: { value: "65536" } });

  workspaces = [{ ID: "beta", Name: "Beta" }];
  releaseIdentity!();
  const alert = await dialog.findByText(
    "The selected workspace is no longer available in the current directory. Close this form and open it again from a listed workspace.",
  );
  expect(alert.getAttribute("role")).toBe("alert");
  const submit = dialog.getByRole<HTMLButtonElement>("button", {
    name: "Update model",
  });
  expect(submit.disabled).toBe(true);
  fireEvent.click(submit);
  fireEvent.submit(context.closest("form")!);
  await waitFor(() => expect(screen.queryByText("Loading Models…")).toBeNull());
  expect(modelSet).toEqual([]);
});
