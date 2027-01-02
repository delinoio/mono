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
import { LanguageProvider, loadInitialLanguage } from "./language";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.restoreAllMocks();
});

const korean: Record<string, string> =
  await import("../i18n/messages/ko.json").then((module) => module.default);

const guard = {
  Rules: [{ ID: "r1", Pattern: "secret-[0-9]+", Action: "mask" }],
  AllowNames: null,
  DenyNames: null,
  AllowTypes: null,
  DenyTypes: null,
};

function record(extra: Values = {}): Values {
  return {
    Key: "",
    Customer: "",
    Access: {
      Providers: null,
      Models: ["model-a"],
      Regions: ["eu"],
      CIDRs: ["192.0.2.0/24"],
      MaxRetentionDays: 7,
      LocalOnly: true,
    },
    Limits: {
      RPM: 120,
      TPM: 9000,
      Concurrency: 8,
      Requests: 0,
      Tokens: 0,
      Budget: 5000000,
      Windows: null,
    },
    Guard: guard,
    Priorities: ["fast"],
    TrustedCustomer: true,
    ...extra,
  };
}

/** Serves `policy.get` from the stored records and records each `policy.set`. */
async function openForm(stored: {
  workspace: Values;
  workspaceJson?: string;
  keys?: Values;
  replacementError?: Response;
  failedReads?: Set<string>;
}) {
  const sent: Values[] = [];
  const rawSent: string[] = [];
  const reads: string[] = [];
  let heldRead: Promise<void> | undefined;
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["manage_keys", "manage", "view"] },
    },
    "key.list": [],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson || "{}") as Values;
    let result = results[action] ?? null;
    // The gateway returns the policy that it stored.
    if (action === "policy.set") {
      rawSent.push(inputJson);
      sent.push(input);
      if (stored.replacementError) return stored.replacementError;
      result = input;
    }
    if (action === "policy.get") {
      const key = String(input.Key ?? "");
      reads.push(key);
      if (stored.failedReads?.has(key)) {
        return Response.json({ code: "permission_denied" }, { status: 403 });
      }
      const hold = heldRead;
      heldRead = undefined;
      if (hold) await hold;
      const direct = key ? (stored.keys?.[key] as Values | undefined) : {};
      if (!direct) {
        return Response.json({ code: "permission_denied" }, { status: 403 });
      }
      if (!key && stored.workspaceJson !== undefined) {
        return Response.json({ resultJson: stored.workspaceJson });
      }
      result = { Direct: direct, Inherited: [stored.workspace], Effective: {} };
    }
    return Response.json({ resultJson: JSON.stringify(result) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/policies");
  render(
    <LanguageProvider initial={await loadInitialLanguage(["en"])}>
      <Console />
    </LanguageProvider>,
  );
  await screen.findByText("Effective limits");
  fireEvent.click(screen.getByRole("button", { name: "Replace policy" }));
  const dialog = within(screen.getByRole("dialog"));
  await dialog.findByLabelText("Content and tool rules (JSON)");

  const field = (label: string) =>
    dialog.getByLabelText(label) as HTMLInputElement;
  return {
    dialog,
    sent,
    rawSent,
    reads,
    field,
    type(label: string, value: string) {
      fireEvent.change(field(label), { target: { value } });
    },
    mode(name: "Guided" | "Advanced JSON") {
      fireEvent.click(dialog.getByRole("button", { name }));
    },
    alert: () => dialog.queryByRole("alert")?.textContent,
    holdNextRead(promise: Promise<void>) {
      heldRead = promise;
    },
    async enterKey(key: string) {
      const input = field(
        "Virtual key ID (optional — blank for workspace policy)",
      );
      fireEvent.change(input, { target: { value: key } });
      fireEvent.focusOut(input);
    },
    async submit() {
      fireEvent.click(field("Replace the selected policy"));
      fireEvent.click(dialog.getByRole("button", { name: "Replace policy" }));
      await waitFor(() => expect(sent.length).toBe(1));
      return sent[0];
    },
  };
}

test("a replacement keeps an exact 64-bit stored limit when editing another field", async () => {
  const stored = record();
  const inherited = JSON.stringify(stored).replace(
    '"Tokens":0',
    '"Tokens":9007199254740993',
  );
  const limits = JSON.stringify(stored.Limits).replace(
    '"Tokens":0',
    '"Tokens":9007199254740993',
  );
  expect(inherited).toContain('"Tokens":9007199254740993');
  expect(limits).toContain('"Tokens":9007199254740993');
  const workspaceJson = `{"Direct":{},"Inherited":[${inherited}],"Effective":{},"Limits":[${limits}]}`;
  const form = await openForm({
    workspace: stored,
    workspaceJson,
    replacementError: Response.json(
      { code: "unavailable", requestId: "exact-limit-1" },
      { status: 500 },
    ),
  });
  expect(screen.getByText("Token cap").nextElementSibling!.textContent).toBe(
    "9,007,199,254,740,993 tokens",
  );
  expect(form.field("Token cap (optional)").value).toBe("9007199254740993");
  form.type("Requests / min (RPM)", "90");
  await form.submit();
  expect(form.reads.length).toBeGreaterThanOrEqual(3);
  expect(form.rawSent[0]).toContain('"Tokens":9007199254740993');
  expect(form.rawSent[0]).toContain('"RPM":90');
  expect(form.rawSent[0]).not.toContain("9007199254740992");
  expect((await form.dialog.findByRole("alert")).textContent).toContain(
    "Request ID exact-limit-1",
  );
});

test("a changed limit keeps every other stored field of a key policy", async () => {
  const stored = record({ Key: "key-a" });
  const form = await openForm({
    workspace: record(),
    keys: { "key-a": stored },
  });
  await form.enterKey("key-a");
  await waitFor(() =>
    expect(form.field("Requests / min (RPM)").value).toBe("120"),
  );
  expect(form.field("Budget (micro-USD)").value).toBe("5000000");
  expect(form.field("Token cap (optional)").value).toBe("");
  // The stored patterns can contain the text that they match.
  expect(screen.getByRole("dialog").textContent).not.toContain("secret-");
  expect(form.field("Content and tool rules (JSON)").value).toBe("");

  form.type("Requests / min (RPM)", "90");
  expect(await form.submit()).toEqual({
    ...stored,
    Limits: { ...(stored.Limits as Values), RPM: 90 },
  });
});

test("a blank key changes only the edited field of the workspace policy", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.type("Concurrency", "3");
  const { Key, Customer, ...rest } = stored;
  expect(await form.submit()).toEqual({
    ...rest,
    Limits: { ...(stored.Limits as Values), Concurrency: 3 },
  });
});

test("an empty stored list stays empty and a cleared input removes a restriction", async () => {
  const access = { ...(record().Access as Values), Models: [] };
  const stored = record({ Access: { ...access, Providers: ["p1"] } });
  const form = await openForm({ workspace: stored });
  expect(
    form.field("Allowed models, comma-separated (optional)").placeholder,
  ).toBe("Grants nothing");

  form.type("Allowed providers, comma-separated (optional)", "  ");
  form.type("Budget (micro-USD)", "");
  const params = await form.submit();
  // An omitted field adds no restriction, and an empty list denies all.
  const { Providers, ...kept } = { ...access, Providers: null };
  expect(params.Access).toEqual(kept);
  const { Budget, ...limits } = stored.Limits as Values;
  expect(params.Limits).toEqual(limits);
});

test.each([
  { field: "Allowed providers" as const, key: "Providers" as const },
  { field: "Allowed models" as const, key: "Models" as const },
])(
  "a comma in $field requires Advanced JSON instead of splitting entries",
  async ({ field, key }) => {
    const stored = record({
      Access: { ...(record().Access as Values), [key]: ["acme,west"] },
    });
    const form = await openForm({ workspace: stored });
    const error = `The ${field} list cannot be displayed in Guided mode. Use Advanced JSON to edit it.`;
    // Guided cannot show a comma entry as one entry, so the form opens in JSON.
    expect(form.alert()).toBe(error);
    expect(
      form.dialog
        .getByRole("button", { name: "Advanced JSON" })
        .getAttribute("aria-pressed"),
    ).toBe("true");
    expect(
      form.dialog.queryByLabelText(`${field}, comma-separated (optional)`),
    ).toBeNull();

    form.mode("Guided");
    expect(form.alert()).toBe(error);
    expect(
      form.dialog
        .getByRole("button", { name: "Guided" })
        .getAttribute("aria-pressed"),
    ).toBe("false");
    const access = JSON.parse(
      form.field("Access rules (JSON)").value,
    ) as Values;
    expect(access[key]).toEqual(["acme,west"]);

    // Adding another entry in Advanced JSON keeps the comma name as one entry.
    access[key] = [...(access[key] as string[]), "other"];
    form.type("Access rules (JSON)", JSON.stringify(access));
    const params = await form.submit();
    expect((params.Access as Values)[key]).toEqual(["acme,west", "other"]);
  },
);

test("a comma entry typed in JSON keeps Guided closed until it is representable", async () => {
  const form = await openForm({ workspace: record() });
  form.mode("Advanced JSON");
  const access = { Models: ["acme,west"], Providers: null };
  form.type("Access rules (JSON)", JSON.stringify(access));
  form.mode("Guided");
  expect(form.alert()).toBe(
    "The Allowed models list cannot be displayed in Guided mode. Use Advanced JSON to edit it.",
  );
  expect(
    form.dialog
      .getByRole("button", { name: "Guided" })
      .getAttribute("aria-pressed"),
  ).toBe("false");
  expect(form.field("Access rules (JSON)").value).toBe(JSON.stringify(access));

  form.type("Access rules (JSON)", JSON.stringify({ Models: ["acme"] }));
  form.mode("Guided");
  expect(form.alert()).toBeUndefined();
  expect(form.field("Allowed models, comma-separated (optional)").value).toBe(
    "acme",
  );
});

test("advanced JSON and new guard rules replace only what was edited", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  fireEvent.click(form.dialog.getByRole("button", { name: "Advanced JSON" }));
  form.type("Limits (JSON)", '{"RPM":1}');
  form.type("Content and tool rules (JSON)", "{}");
  const params = await form.submit();
  expect(params.Limits).toEqual({ RPM: 1 });
  expect(params.Guard).toEqual({});
  expect(params.Access).toEqual(stored.Access);
  expect(params.TrustedCustomer).toBe(true);
  expect(params.Priorities).toEqual(["fast"]);
});

test("a submission keeps a value that changed while the form was open", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  stored.TrustedCustomer = false;
  form.type("Requests / min (RPM)", "90");
  expect((await form.submit()).TrustedCustomer).toBe(false);
});

test("the result of a replacement never renders the kept patterns", async () => {
  const form = await openForm({ workspace: record() });
  form.type("Requests / min (RPM)", "90");
  expect((await form.submit()).Guard).toEqual(guard);
  const result = screen.getByRole("dialog");
  await waitFor(() => expect(result.textContent).toContain('"RPM": 90'));
  expect(result.textContent).toContain('"Pattern": "••••••"');
  expect(document.body.textContent).not.toContain("secret-[0-9]+");
});

test("a submission needs the confirmation", async () => {
  const form = await openForm({ workspace: record() });
  form.type("Requests / min (RPM)", "90");
  const reads = form.reads.length;
  fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
  expect(
    await form.dialog.findByText("Check “Replace the selected policy”."),
  ).toBeTruthy();
  expect(form.reads.length).toBe(reads);
  expect(form.sent).toEqual([]);
});

test("a different target needs a new confirmation", async () => {
  const stored = record({ Key: "key-a" });
  const form = await openForm({
    workspace: record(),
    keys: { "key-a": stored },
  });
  fireEvent.click(form.field("Replace the selected policy"));
  expect(form.field("Replace the selected policy").checked).toBe(true);
  await form.enterKey("key-a");
  await waitFor(() =>
    expect(form.field("Replace the selected policy").checked).toBe(false),
  );
  await waitFor(() => expect(form.field("Budget (micro-USD)")).toBeTruthy());

  fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
  expect(
    await form.dialog.findByText("Check “Replace the selected policy”."),
  ).toBeTruthy();
  expect(form.sent).toEqual([]);
});

test.each(["blur", "submit"])(
  "changing the policy target on %s clears the previous replacement error",
  async (event) => {
    const workspace = record();
    const form = await openForm({
      workspace,
      keys: {
        "key-a": record({
          Key: "key-a",
          Limits: { ...(workspace.Limits as Values), Budget: 1000000 },
        }),
      },
      replacementError: Response.json(
        { code: "unavailable", requestId: "workspace-replacement-1" },
        { status: 503 },
      ),
    });
    form.type("Requests / min (RPM)", "90");
    await form.submit();
    const error = (await form.dialog.findByRole("alert")).textContent;
    expect(error).toContain("Request ID workspace-replacement-1");

    await form.enterKey(" ");
    expect(form.alert()).toBe(error);

    if (event === "blur") {
      await form.enterKey("key-a");
    } else {
      form.type(
        "Virtual key ID (optional — blank for workspace policy)",
        "key-a",
      );
      fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
    }
    await waitFor(() =>
      expect(form.field("Budget (micro-USD)").value).toBe("1000000"),
    );
    expect(form.alert()).toBeUndefined();
    expect(form.sent).toHaveLength(1);
  },
);

test("a policy that cannot be read cannot be replaced", async () => {
  const form = await openForm({ workspace: record(), keys: {} });
  await form.enterKey("unknown");
  expect((await form.dialog.findByRole("alert")).textContent).toContain(
    "Access denied",
  );
  expect(form.dialog.queryByLabelText("Requests / min (RPM)")).toBeNull();
  const button = form.dialog.getByRole("button", { name: "Replace policy" });
  expect((button as HTMLButtonElement).disabled).toBe(true);
  fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
  expect(form.sent).toEqual([]);
});

test("a failed target lookup keeps the workspace draft when returning", async () => {
  const failedReads = new Set<string>();
  const form = await openForm({ workspace: record(), keys: {}, failedReads });
  form.type("Budget (micro-USD)", "128900");

  await form.enterKey("unknown");
  expect((await form.dialog.findByRole("alert")).textContent).toContain(
    "Access denied",
  );

  failedReads.add("");
  await form.enterKey(" ");
  expect((await form.dialog.findByRole("alert")).textContent).toContain(
    "Access denied",
  );
  expect(form.dialog.queryByLabelText("Budget (micro-USD)")).toBeNull();
  expect(
    (
      form.dialog.getByRole("button", {
        name: "Replace policy",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
  expect(form.sent).toEqual([]);

  failedReads.delete("");
  await form.enterKey("unknown");
  await form.enterKey(" ");
  await waitFor(() =>
    expect(form.field("Budget (micro-USD)").value).toBe("128900"),
  );
  expect(form.sent).toEqual([]);
});

test("an unavailable target cannot switch an invalid retained draft to JSON", async () => {
  const form = await openForm({ workspace: record(), keys: {} });
  const models = "Allowed models, comma-separated (optional)";
  form.type(models, "model-a,");

  await form.enterKey("unknown");
  await form.dialog.findByRole("alert");
  const advanced = form.dialog.getByRole("button", { name: "Advanced JSON" });
  expect((advanced as HTMLButtonElement).disabled).toBe(true);
  form.mode("Advanced JSON");

  await form.enterKey(" ");
  await waitFor(() => expect(form.field(models).value).toBe("model-a,"));
  expect(
    form.dialog
      .getByRole("button", { name: "Guided" })
      .getAttribute("aria-pressed"),
  ).toBe("true");
  expect(form.sent).toEqual([]);
});

test("guided edits show in the advanced mode and reach a submission there", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.type("Requests / min (RPM)", "90");
  form.type("Budget (micro-USD)", "");
  form.type("Allowed models, comma-separated (optional)", "model-b, model-c");
  form.mode("Advanced JSON");
  const limits = JSON.parse(form.field("Limits (JSON)").value) as Values;
  expect(limits.RPM).toBe(90);
  expect("Budget" in limits).toBe(false);
  expect(JSON.parse(form.field("Access rules (JSON)").value).Models).toEqual([
    "model-b",
    "model-c",
  ]);
  // A guided edit does not become a replacement of the whole object.
  stored.Limits = { ...(stored.Limits as Values), TPM: 1 };
  const params = await form.submit();
  const { Budget, ...kept } = stored.Limits as Values;
  expect(params.Limits).toEqual({ ...kept, RPM: 90 });
  expect(params.Access).toEqual({
    ...(stored.Access as Values),
    Models: ["model-b", "model-c"],
  });
});

test("JSON edits show in the guided mode and reach a submission there", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.mode("Advanced JSON");
  form.type("Limits (JSON)", '{"RPM":5,"TPM":7}');
  form.type("Access rules (JSON)", '{"Models":[],"Regions":["us"]}');
  form.mode("Guided");
  expect(form.field("Requests / min (RPM)").value).toBe("5");
  expect(form.field("Budget (micro-USD)").value).toBe("");
  const models = form.field("Allowed models, comma-separated (optional)");
  expect(models.value).toBe("");
  expect(models.placeholder).toBe("Grants nothing");
  const params = await form.submit();
  expect(params.Limits).toEqual({ RPM: 5, TPM: 7 });
  expect(params.Access).toEqual({ Models: [], Regions: ["us"] });
});

test("the later edit of a value wins across the editor modes", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.type("Requests / min (RPM)", "90");
  form.mode("Advanced JSON");
  form.type("Limits (JSON)", '{"RPM":60,"TPM":7}');
  form.mode("Guided");
  expect(form.field("Requests / min (RPM)").value).toBe("60");
  form.type("Concurrency", "2");
  form.mode("Advanced JSON");
  expect(JSON.parse(form.field("Limits (JSON)").value)).toEqual({
    RPM: 60,
    TPM: 7,
    Concurrency: 2,
  });
  const params = await form.submit();
  expect(params.Limits).toEqual({ RPM: 60, TPM: 7, Concurrency: 2 });
  expect(params.Access).toEqual(stored.Access);
});

test("an edit that was taken back keeps the values that others stored", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.type("Concurrency", "3");
  form.mode("Advanced JSON");
  const shown = form.field("Limits (JSON)").value;
  form.type("Limits (JSON)", "{}");
  form.type("Limits (JSON)", shown);
  form.mode("Guided");
  form.type("Requests / min (RPM)", "90");
  form.type("Requests / min (RPM)", "120");
  stored.Limits = { ...(stored.Limits as Values), RPM: 30 };
  const params = await form.submit();
  expect(params.Limits).toEqual({
    ...(stored.Limits as Values),
    Concurrency: 3,
  });
});

test("an edit that the other mode cannot show keeps the mode open", async () => {
  const form = await openForm({ workspace: record() });
  form.type("Requests / min (RPM)", "1.5");
  form.mode("Advanced JSON");
  expect(form.alert()).toBe("Enter a whole number for RPM.");
  expect(form.field("Requests / min (RPM)").value).toBe("1.5");

  form.type("Requests / min (RPM)", "9");
  form.mode("Advanced JSON");
  expect(form.alert()).toBeUndefined();
  for (const json of ['{"RPM": 5,}', "[1]", "null"]) {
    form.type("Limits (JSON)", json);
    form.mode("Guided");
    expect(form.alert()).toBe("Enter a valid JSON object in Limits (JSON).");
    expect(form.field("Limits (JSON)").value).toBe(json);
  }
  expect(form.sent).toEqual([]);
});

test.each([
  ['{"RPM":"a"}', "RPM"],
  ['{"RPM":"60"}', "RPM"],
  ['{"Budget":true}', "Budget"],
  ['{"Concurrency":[]}', "Concurrency"],
  ['{"Requests":{}}', "Requests"],
  ['{"Tokens":""}', "Tokens"],
])(
  "a limit that %s cannot display keeps the JSON editor open",
  async (json, field) => {
    const stored = record({
      Limits: { ...(record().Limits as Values), RPM: 300 },
    });
    const form = await openForm({ workspace: stored });
    form.mode("Advanced JSON");
    form.type("Limits (JSON)", json);
    form.mode("Guided");
    expect(form.alert()).toBe(
      `The value of ${field} cannot be displayed in Guided mode.`,
    );
    expect(
      form.dialog
        .getByRole("button", { name: "Guided" })
        .getAttribute("aria-pressed"),
    ).toBe("false");
    expect(form.field("Limits (JSON)").value).toBe(json);
    expect(form.dialog.queryByLabelText("Requests / min (RPM)")).toBeNull();
    expect(form.sent).toEqual([]);

    form.type("Limits (JSON)", '{"RPM":300}');
    form.mode("Guided");
    expect(form.alert()).toBeUndefined();
    expect(form.field("Requests / min (RPM)").value).toBe("300");
  },
);

test("a stored limit that Guided cannot display opens Advanced JSON", async () => {
  const stored = record({
    Limits: { ...(record().Limits as Values), RPM: "not-a-number" },
  });
  const form = await openForm({ workspace: stored });
  expect(form.alert()).toBe(
    "The value of RPM cannot be displayed in Guided mode.",
  );
  expect(
    form.dialog
      .getByRole("button", { name: "Advanced JSON" })
      .getAttribute("aria-pressed"),
  ).toBe("true");
  expect(form.field("Limits (JSON)").value).toBe(
    JSON.stringify(stored.Limits, null, 2),
  );
  expect(form.dialog.queryByLabelText("Requests / min (RPM)")).toBeNull();

  form.mode("Guided");
  expect(form.alert()).toBe(
    "The value of RPM cannot be displayed in Guided mode.",
  );
  expect(
    form.dialog
      .getByRole("button", { name: "Guided" })
      .getAttribute("aria-pressed"),
  ).toBe("false");
  expect(form.sent).toEqual([]);

  form.type(
    "Limits (JSON)",
    JSON.stringify({ ...(stored.Limits as Values), RPM: 300 }),
  );
  form.mode("Guided");
  expect(form.alert()).toBeUndefined();
  expect(form.field("Requests / min (RPM)").value).toBe("300");
});

test("invalid typed limits and lists typed in JSON name each field", async () => {
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.mode("Advanced JSON");
  const limits = { ...(stored.Limits as Values), RPM: "not-a-number" };
  const access = { ...(stored.Access as Values), Providers: "other" };
  form.type("Limits (JSON)", JSON.stringify(limits));
  form.type("Access rules (JSON)", JSON.stringify(access));
  form.mode("Guided");
  expect(form.alert()).toBe(
    "The value of RPM cannot be displayed in Guided mode.",
  );
  expect(
    form.dialog
      .getByRole("button", { name: "Advanced JSON" })
      .getAttribute("aria-pressed"),
  ).toBe("true");
  expect(form.field("Limits (JSON)").value).toBe(JSON.stringify(limits));
  expect(form.field("Access rules (JSON)").value).toBe(JSON.stringify(access));
  expect(form.dialog.queryByLabelText("Requests / min (RPM)")).toBeNull();
  expect(form.reads).toEqual(["", ""]);

  form.type("Limits (JSON)", JSON.stringify({ ...limits, RPM: 300 }));
  form.mode("Guided");
  expect(form.alert()).toBe(
    "The Allowed providers list cannot be displayed in Guided mode. Use Advanced JSON to edit it.",
  );
  expect(form.field("Access rules (JSON)").value).toBe(JSON.stringify(access));
  expect(form.sent).toEqual([]);
});

test("invalid JSON names its field in the selected language", async () => {
  const form = await openForm({ workspace: record() });
  const confirm = () => {
    fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
  };
  fireEvent.click(form.field("Replace the selected policy"));
  const reads = form.reads.length;
  form.type("Content and tool rules (JSON)", "{bad");
  confirm();
  expect(form.alert()).toBe(
    "Enter a valid JSON object in Content and tool rules (JSON).",
  );

  form.type("Content and tool rules (JSON)", "");
  form.mode("Advanced JSON");
  for (const label of ["Limits (JSON)", "Access rules (JSON)"]) {
    const shown = form.field(label).value;
    form.type(label, '{"RPM": +5}');
    confirm();
    expect(form.alert()).toBe(`Enter a valid JSON object in ${label}.`);
    form.type(label, shown);
  }

  form.type("Limits (JSON)", "{bad");
  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "ko" },
  });
  await screen.findByLabelText(korean["policyForm.limitsJson"]!);
  confirm();
  expect(form.alert()).toBe(
    korean["policyForm.enterAJsonObjectFor"]!.replace(
      "{label}",
      korean["policyForm.limitsJson"]!,
    ),
  );
  form.type(korean["policyForm.limitsJson"]!, '{"Budget":9007199254740993}');
  confirm();
  expect(form.alert()).toBe(
    korean["policyForm.enterSafeIntegersIn"]!.replace(
      "{label}",
      korean["policyForm.limitsJson"]!,
    ).replace("{max}", "9007199254740991"),
  );
  expect(form.reads.length).toBe(reads);
  expect(form.sent).toEqual([]);
});

test.each([
  ['{"Tokens":9007199254740993}'],
  ['{"Budget":9007199254740992}'],
  ['{"Budget":9007199254740991.25}'],
  ['{"Budget":1e-400}'],
  ['{"Windows":[{"Amount":9007199254740993}]}'],
  ['{"Windows":[{"Amount":1e-400}]}'],
])("an unsafe limit in %s cannot switch modes or submit", async (json) => {
  const form = await openForm({ workspace: record() });
  form.mode("Advanced JSON");
  form.type("Limits (JSON)", json);
  const reads = form.reads.length;
  const error =
    "Use whole numbers no larger than 9007199254740991 in Limits (JSON).";

  form.mode("Guided");
  expect(form.alert()).toBe(error);
  expect(form.field("Limits (JSON)").value).toBe(json);

  fireEvent.click(form.field("Replace the selected policy"));
  fireEvent.click(form.dialog.getByRole("button", { name: "Replace policy" }));
  expect(form.alert()).toBe(error);
  expect(form.field("Limits (JSON)").value).toBe(json);
  expect(form.reads.length).toBe(reads);
  expect(form.sent).toEqual([]);
});

test("exact integer decimal and exponent limits submit without rounding", async () => {
  const form = await openForm({ workspace: record() });
  form.mode("Advanced JSON");
  const json = '{"Budget":1.0,"RPM":1e3,"Tokens":9007199254740991.0}';
  form.type("Limits (JSON)", json);
  expect((await form.submit()).Limits).toEqual({
    Budget: 1,
    RPM: 1000,
    Tokens: 9007199254740991,
  });
});

test("the largest safe limits survive mode switches and submit exactly", async () => {
  const form = await openForm({ workspace: record() });
  form.mode("Advanced JSON");
  form.type("Limits (JSON)", '{"Budget":9007199254740993}');
  form.mode("Guided");
  expect(form.alert()).toBeDefined();

  const max = Number.MAX_SAFE_INTEGER;
  const limits = {
    Tokens: max,
    Budget: max,
    Windows: [{ Period: "daily", Amount: max, Action: "block" }],
  };
  form.type("Limits (JSON)", JSON.stringify(limits));
  form.mode("Guided");
  expect(form.alert()).toBeUndefined();
  expect(form.field("Budget (micro-USD)").value).toBe(String(max));
  expect(form.field("Token cap (optional)").value).toBe(String(max));
  form.mode("Advanced JSON");
  expect(JSON.parse(form.field("Limits (JSON)").value)).toEqual(limits);
  expect((await form.submit()).Limits).toEqual(limits);
});

test.each([
  { mode: "Guided" as const, label: "Content and tool rules (JSON)" },
  { mode: "Advanced JSON" as const, label: "Limits (JSON)" },
  { mode: "Advanced JSON" as const, label: "Access rules (JSON)" },
])(
  "$label requires a JSON object before requesting a replacement",
  async ({ mode, label }) => {
    const form = await openForm({ workspace: record() });
    form.mode(mode);
    const reads = form.reads.length;
    fireEvent.click(form.field("Replace the selected policy"));
    for (const value of ["false", "null", "[]", '"text"', "1"]) {
      form.type(label, value);
      fireEvent.click(
        form.dialog.getByRole("button", { name: "Replace policy" }),
      );
      expect(form.alert()).toBe(`Enter a valid JSON object in ${label}.`);
      expect(form.field(label).value).toBe(value);
      expect(form.reads.length).toBe(reads);
      expect(form.sent).toEqual([]);
    }
  },
);

test("a blank Limits JSON editor keeps the blank draft and requests no replacement", async () => {
  const stored = record({
    Limits: { ...(record().Limits as Values), Requests: 72, Budget: 16000 },
  });
  const form = await openForm({ workspace: stored });
  form.mode("Advanced JSON");
  const reads = form.reads.length;
  const label = "Limits (JSON)";
  form.type(label, "");
  fireEvent.click(form.field("Replace the selected policy"));
  fireEvent.click(form.dialog.getByRole("button", { name: "Replace policy" }));
  expect(form.alert()).toBe("Enter a valid JSON object in Limits (JSON).");
  expect(form.field(label).value).toBe("");
  expect(form.reads.length).toBe(reads);
  expect(form.sent).toEqual([]);
});

test.each(["Allowed models", "Allowed providers"])(
  "%s rejects empty comma-separated entries before requesting a replacement",
  async (name) => {
    const form = await openForm({ workspace: record() });
    const label = `${name}, comma-separated (optional)`;
    const reads = form.reads.length;
    fireEvent.click(form.field("Replace the selected policy"));
    for (const value of [",,", ", first", "first,", "first, , second"]) {
      form.type(label, value);
      form.mode("Advanced JSON");
      expect(form.alert()).toBe(`Remove empty entries in ${name}.`);
      expect(form.field(label).value).toBe(value);
      fireEvent.click(
        form.dialog.getByRole("button", { name: "Replace policy" }),
      );
      expect(form.alert()).toBe(`Remove empty entries in ${name}.`);
      expect(form.reads.length).toBe(reads);
      expect(form.sent).toEqual([]);
    }
  },
);

test("policy fields stay frozen during the submit-time read", async () => {
  let release!: () => void;
  const submitRead = new Promise<void>((resolve) => {
    release = resolve;
  });
  const stored = record();
  const form = await openForm({ workspace: stored });
  form.holdNextRead(submitRead);
  const budget = form.field("Budget (micro-USD)");
  const rpm = form.field("Requests / min (RPM)");
  const rules = form.field("Content and tool rules (JSON)");
  const confirm = form.field("Replace the selected policy") as HTMLInputElement;
  const mode = form.dialog.getByRole("button", {
    name: "Advanced JSON",
  }) as HTMLButtonElement;
  form.type("Budget (micro-USD)", "2600000");
  fireEvent.click(confirm);
  const reads = form.reads.length;
  fireEvent.click(form.dialog.getByRole("button", { name: "Replace policy" }));
  await waitFor(() => expect(form.reads.length).toBe(reads + 1));

  expect(budget.readOnly).toBe(true);
  expect(rpm.readOnly).toBe(true);
  expect(rules.readOnly).toBe(true);
  expect(confirm.disabled).toBe(true);
  expect(mode.disabled).toBe(true);
  fireEvent.change(budget, { target: { value: "2710000" } });
  expect(budget.value).toBe("2600000");

  release();
  await waitFor(() => expect(form.sent.length).toBe(1));
  expect(form.sent[0]!.Limits).toEqual({
    ...(stored.Limits as Values),
    Budget: 2600000,
  });
});

test.each([
  { kind: "incomplete", value: "", badInput: true },
  { kind: "underflowing fractional", value: "1e-400", badInput: false },
  { kind: "fractional", value: "0.2", badInput: false },
])(
  "a guided $kind limit keeps Guided open with a whole-number error",
  async ({ value, badInput }) => {
    const form = await openForm({ workspace: record() });
    const budget = form.field("Budget (micro-USD)");
    // Chromium returns an empty value plus badInput for an incomplete number
    // such as 1e, while 1e-400 keeps its value without badInput.
    const validity = rs
      .spyOn(budget, "validity", "get")
      .mockReturnValue({ ...budget.validity, badInput });
    fireEvent.change(budget, { target: { value } });
    validity.mockRestore();
    form.mode("Advanced JSON");
    expect(form.alert()).toBe("Enter a whole number for Budget.");
    expect(
      form.dialog
        .getByRole("button", { name: "Guided" })
        .getAttribute("aria-pressed"),
    ).toBe("true");
    expect(form.field("Budget (micro-USD)").value).toBe(value);
    expect(form.dialog.queryByLabelText("Limits (JSON)")).toBeNull();
  },
);

test("a guided value that is not a whole number is named", async () => {
  const form = await openForm({ workspace: record() });
  form.type("Concurrency", "-1");
  fireEvent.click(form.field("Replace the selected policy"));
  fireEvent.submit(screen.getByRole("dialog").querySelector("form")!);
  expect(form.alert()).toBe("Enter a whole number for Concurrency.");
  expect(form.sent).toEqual([]);
});
