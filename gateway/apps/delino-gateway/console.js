// SPDX-License-Identifier: Apache-2.0
import {
  canAccess,
  display,
  execute,
  inputFor,
  operations,
} from "./operations.js";

const $ = (selector) => document.querySelector(selector);
function element(tag, text, css) {
  const el = document.createElement(tag);
  if (text != null) el.textContent = text;
  if (css) el.className = css;
  return el;
}
function button(label, fn, css) {
  const el = element("button", label, css);
  el.type = "button";
  el.onclick = fn;
  return el;
}
function article(title, description) {
  const el = element("article");
  if (title) el.append(element("h2", title));
  if (description) el.append(element("p", description));
  return el;
}

const pages = {
  Overview: [
    "usage.get",
    "Workspace totals and setup",
    "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
  ],
  Providers: [
    "provider.list",
    "Choose a mock provider for testing or connect a real endpoint.",
    "M4 4h16v6H4zM4 14h16v6H4zM7 7h1M7 17h1",
    ["mock", "provider.set", "catalog.search"],
    ["Name", "BaseURL", "Mock", "Local"],
  ],
  "Provider keys": [
    "credential.list",
    "Register upstream credentials separately from client access.",
    "M5 10h14v11H5zM8 10V7a4 4 0 018 0v3M12 14v3",
    ["credential.set"],
    ["Name", "Provider", "Status"],
  ],
  Aliases: [
    "alias.list",
    "Change models and fallbacks without changing the name clients send.",
    "M3 12h5c4 0 4-7 8-7h5m-3-3 3 3-3 3M8 12c4 0 4 7 8 7h5m-3-3 3 3-3 3",
    ["alias.set", "simulate", "estimate"],
    ["Name", "Routes"],
  ],
  Policies: [
    "policy.get",
    "Check workspace and key restrictions before granting access.",
    "M12 2 3 6v6c0 4 4 8 9 10 5-2 9-6 9-10V6zM8 12l3 3 5-6",
    ["policy.get", "policy.set"],
  ],
  "Virtual keys": [
    "key.list",
    "Only the issuing dialog shows a client token. Store it securely.",
    "M10 14a6 6 0 1 1 3 3l-4 4H4v-5zM15 8h1",
    ["key.issue", "key.derive", "key.rotate", "key.schedule", "key.revoke"],
    ["Name", "ID", "Owner", "ExpiresAt", "RevokedAt"],
  ],
  Requests: [
    "request.list",
    "Inspect the route, attempts and cost behind a request ID.",
    "M2 12h5l3-8 4 16 3-8h5",
    ["request.get", "estimate", "playground"],
    ["ID", "Alias", "Model", "Provider", "Status", "Tokens", "MicroUSD"],
  ],
  "Agent runs": [
    "run.list",
    "Trace nested work and investigate blocked calls.",
    "M9 2h6v6H9zM2 16h6v6H2zM16 16h6v6h-6zM12 8v4M5 16v-4h14v4",
    ["run.start", "run.get", "run.stop"],
    ["ID", "ParentID", "KeyID", "StartedAt", "StoppedAt"],
  ],
  Health: [
    "status.get",
    "Check provider availability, recent incidents and freshness.",
    "M3 19V5m0 14h18M7 15l5-6 4 3 5-7",
    ["monitor.get"],
  ],
  Access: [
    "identity.list",
    "Manage teams, workspaces, roles and personal sessions.",
    "M4 21v-2a6 6 0 0112 0v2M6 7a4 4 0 1 0 8 0 4 4 0 1 0-8 0M17 4a4 4 0 010 7m1 3q4 2 3 7",
    [
      "invite",
      "role.bind",
      "role.remove",
      "organization.create",
      "team.create",
      "workspace.create",
      "team.transfer",
      "service.create",
      "service.revoke",
      "recover",
      "oidc.link",
      "session.list",
      "session.revoke",
    ],
  ],
  Configuration: [
    "config.get",
    "Review revisions and encrypted recovery options.",
    "M4 6h5m5 0h6M4 18h6m5 0h5M4 12h11m4 0h1M9 4v4h4V4zM15 10v4h4v-4zM10 16v4h4v-4z",
    ["config.preview", "backup.create", "backup.restore"],
  ],
};
const dialog = $("dialog"),
  modal = $("#modal-body"),
  workspace = $("#workspace"),
  view = $("#view"),
  problem = $("#problem"),
  activity = $("#activity");
let session = {},
  permissions = [],
  page = "Overview",
  activeRead,
  activeForm,
  freshUntil = 0;
const can = (action) =>
  permissions.includes(operations[action].permission || "manage") &&
  (action !== "backup.restore" || permissions.includes("manage"));
function friendly(err) {
  return err.code && typeof err.code === "string"
    ? err.message
    : "Could not verify the result. Check your connection and the current state before retrying.";
}
function reset(message = "") {
  activeRead?.abort();
  session = {};
  permissions = [];
  freshUntil = 0;
  dialog.close();
  workspace.replaceChildren();
  view.replaceChildren();
  $("#actions").replaceChildren();
  $("#shell").hidden = true;
  $("#entry").hidden = false;
  document.title = "Delino Gateway console";
  showLogin("login");
  $("#signin .notice").textContent = message;
}
const modes = {
  login: [
    "Sign in",
    "Use your installation account to manage your workspaces.",
    "Email address",
  ],
  accept: [
    "Accept invitation",
    "Choose a password of at least 12 characters.",
    "Invitation token",
  ],
  reset: [
    "Reset password",
    "Use the recovery token from your installation owner. Choose at least 12 characters.",
    "Recovery token",
  ],
  "oidc.login": [
    "Use OIDC",
    "Enter the ID token from your configured identity provider.",
    "ID token",
  ],
};
function showLogin(action) {
  const [label, hint, field] = modes[action];
  const form = $("#signin");
  form.reset();
  const [user, password] = form.querySelectorAll("input");
  user.parentNode.firstChild.data = field;
  user.name = action === "login" ? "Email" : "Token";
  user.type = action === "login" ? "email" : "password";
  user.autocomplete = action === "login" ? "username" : "off";
  password.parentNode.hidden = password.disabled = action === "oidc.login";
  password.autocomplete =
    action === "login" ? "current-password" : "new-password";
  password.minLength = action === "login" ? 1 : 12;
  $("#entry-title").textContent =
    action === "login" ? "Sign in to Delino Gateway" : label;
  $("#hint").textContent = hint;
  $("#signin button").textContent = label;
  $("#signin .notice").textContent = "";
  $("#access-modes").replaceChildren(
    ...Object.keys(modes)
      .filter((k) => k !== action)
      .map((k) => button(modes[k][0], () => showLogin(k))),
  );
  form.onsubmit = async (event) => {
    event.preventDefault();
    const submit = $("#signin button");
    if (submit.disabled) return;
    const fields = Object.fromEntries(new FormData(form));
    submit.disabled = true;
    $("#access-modes").hidden = true;
    $("#signin .notice").textContent = "Signing in…";
    try {
      const { data } = await execute({}, action, fields);
      if (!data?.Token) throw Error();
      session = data;
      form.reset();
      $("#entry").hidden = true;
      $("#shell").hidden = false;
      navigate("Overview");
    } catch (err) {
      $("#signin .notice").textContent = friendly(err);
      password.value = "";
      user.focus();
    } finally {
      submit.disabled = false;
      $("#access-modes").hidden = false;
    }
  };
  user.focus();
}
$("#signout").onclick = async () => {
  const previous = session;
  reset("Signing out…");
  try {
    await execute(previous, "session.revoke", { ID: previous.ID });
    if (!session.Token) $("#signin .notice").textContent = "";
  } catch (err) {
    if (!session.Token)
      $("#signin .notice").textContent =
        "Local session cleared. Server revocation failed. " + friendly(err);
  }
};
function closeForm() {
  activeForm?.abort();
  modal.replaceChildren();
}
$("#close").onclick = () => dialog.close();
dialog.onclose = () => {
  if (!dialog.open) closeForm();
};
function show(title, ...children) {
  $("#modal-title").textContent = title;
  modal.replaceChildren(...children);
  if (!dialog.open) dialog.showModal();
}
function operationButton(action, initial = {}) {
  return button(operations[action].title, () => openForm(action, initial));
}
function openForm(action, initial = {}) {
  const op = operations[action];
  const form = element("form");
  form.autocomplete = "off";
  if (op.help) form.append(element("p", op.help));
  for (const [key, title, kind = "text", preset] of op.fields) {
    const label = element(
      "label",
      title + (key.endsWith("?") ? " (optional)" : ""),
    );
    const input = element(
      Array.isArray(kind)
        ? "select"
        : ["json", "area"].includes(kind)
          ? "textarea"
          : "input",
    );
    if (input.tagName === "INPUT")
      input.type = { check: "checkbox", date: "datetime-local" }[kind] || kind;
    if (input.type === "number") input.min = "0";
    if (Array.isArray(kind))
      for (const item of kind) input.add(new Option(item, item));
    if (kind === "check") label.className = "row";
    else if (initial[key] || preset) input.value = initial[key] || preset;
    input.spellcheck = false;
    input.required = !key.endsWith("?");
    input.name = key;
    label.append(input);
    form.append(label);
  }
  const error = element("p", "", "notice");
  error.role = "alert";
  const submit = element("button", op.title, "primary");
  form.append(error, submit);
  show(op.title, form);
  form.querySelector("input,select,textarea,button").focus();
  form.onsubmit = async (event) => {
    event.preventDefault();
    let data;
    try {
      data = inputFor(op, new FormData(form));
    } catch (err) {
      error.textContent = err.message;
      return;
    }
    const request = op.action || action;
    async function perform(method, params) {
      if (activeForm && !activeForm.signal.aborted) return;
      const controller = (activeForm = new AbortController());
      error.textContent = "Waiting for a response…";
      submit.disabled = true;
      try {
        const result = await execute(
          session,
          method,
          params,
          controller.signal,
        );
        if (controller.signal.aborted) return;
        const apply =
          method === "config.preview"
            ? "config.apply"
            : method === "backup.restore" && !params.Confirmation
              ? "backup.restore"
              : null;
        renderResult(
          method,
          result,
          apply &&
            permissions.includes("manage_keys") &&
            result.data?.Confirmation
            ? () => {
                const confirm = button(
                  apply === "config.apply"
                    ? "Apply revision"
                    : "Restore backup",
                  () => {
                    confirm.disabled = true;
                    perform(apply, {
                      ...params,
                      Confirmation: result.data.Confirmation,
                    }).finally(() => (confirm.disabled = false));
                  },
                  "primary",
                );
                modal.append(confirm, error);
                error.textContent = "";
                confirm.focus();
              }
            : null,
        );
      } catch (err) {
        if (controller.signal.aborted) return;
        if (err.code === "unauthenticated") reset(friendly(err));
        else error.textContent = friendly(err);
      } finally {
        controller.abort();
        submit.disabled = false;
      }
    }
    await perform(request, data);
  };
}
function renderResult(action, { data, id }, confirm) {
  const notice = element("p", "Request ID " + (id || "unavailable"), "caption");
  const oneTime = [
    "key.issue",
    "key.derive",
    "key.rotate",
    "invite",
    "recover",
    "service.create",
  ].includes(action);
  show(
    oneTime ? "Copy your token now" : operations[action]?.title || "Result",
    notice,
  );
  if (oneTime)
    modal.append(
      element(
        "p",
        "Store this token securely. You cannot retrieve it after closing this dialog.",
        "notice",
      ),
    );
  if (action === "run.get" && data?.Runs) {
    const root = element("ul"),
      children = new Map();
    for (const run of data.Runs) {
      const row = element(
        "li",
        run.ID +
          " · " +
          (run.ConfirmedAt && !run.ConfirmedAt.startsWith("0001-")
            ? "Termination confirmed"
            : run.StoppedAt && !run.StoppedAt.startsWith("0001-")
              ? "Gateway blocked"
              : "Running"),
      );
      const group = element("ul");
      children.set(run.ID, group);
      row.append(group);
      (children.get(run.ParentID) || root).append(row);
    }
    modal.append(element("h3", "Run tree"), root, element("h3", "Timeline"));
    for (const item of data.Timeline || []) {
      const card = article(
        item.Kind,
        item.At + " · " + item.DurationMS + " ms",
      );
      if (item.RequestID && can("request.get"))
        card.append(
          button(
            item.RequestID,
            () => openForm("request.get", { ID: item.RequestID }),
            "link",
          ),
        );
      card.append(element("pre", display(item)));
      modal.append(card);
    }
    modal.append(
      element("h3", "Tool calls and usage"),
      element("pre", display({ Tools: data.Tools, Usage: data.Usage })),
    );
  } else if (action === "playground" && Array.isArray(data)) {
    const cards = element("div", null, "cards");
    for (const result of data) {
      const card = article(result.Model || result.Alias);
      card.append(element("pre", display(result)));
      cards.append(card);
    }
    modal.append(cards);
  } else modal.append(element("pre", display(data, oneTime)));
  if (confirm) confirm();
  else $("#close").focus();
  if (
    !confirm &&
    ![
      "run.get",
      "estimate",
      "simulate",
      "request.get",
      "policy.get",
      "monitor.get",
      "session.list",
      "catalog.search",
    ].includes(action)
  )
    refresh();
}

function overview(data) {
  const cards = element("div", null, "cards");
  for (const [key, label] of [
    ["Requests", "Requests"],
    ["Tokens", "Tokens"],
    ["MicroUSD", "Spend in USD"],
  ]) {
    const card = article();
    const n = data?.[key];
    const amount =
      n == null
        ? "Unknown"
        : key === "MicroUSD"
          ? usd(n)
          : n.toLocaleString("en-US");
    card.append(
      element("span", label, "caption"),
      element("strong", amount, "value"),
    );
    cards.append(card);
  }
  const guide = article(
    "Connect an application",
    "Choose a mock provider for a local test. For a real provider, register its credentials before binding an alias.",
  );
  const steps = element("ol");
  for (const target of [
    "Providers",
    "Provider keys",
    "Aliases",
    "Policies",
    "Virtual keys",
    "Requests",
  ]) {
    const li = element("li");
    li.append(button(target, () => navigate(target), "link"));
    steps.append(li);
  }
  guide.append(
    steps,
    element(
      "p",
      "Point your OpenAI SDK at this base URL. Set the virtual key in your environment and use the alias as the model.",
    ),
    element("pre", location.origin + "/v1"),
  );
  view.append(cards, guide);
}
const usd = (n) =>
  (n / 1000000).toLocaleString("en-US", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: 6,
  });
function format(key, value) {
  if (value == null || value === "" || String(value).startsWith("0001-01-01T"))
    return "—";
  if (key === "MicroUSD") return usd(value);
  if (typeof value === "boolean") return value ? "Yes" : "No";
  if (Array.isArray(value)) return String(value.length);
  if (typeof value === "object") return display(value);
  return String(value);
}
function records(rows, columns) {
  if (!rows.length) {
    const next = Array.from($("#actions").children)[0]?.textContent;
    view.append(
      article(
        "No records yet",
        next
          ? "Select “" + next + "” to get started."
          : "Refresh after a workspace administrator adds records.",
      ),
    );
    return;
  }
  const card = article();
  const label = element("label", "Filter " + page.toLowerCase());
  const filter = element("input");
  filter.type = "search";
  label.append(filter);
  const scroll = element("div", null, "scroll");
  scroll.tabIndex = 0;
  scroll.role = "region";
  scroll.ariaLabel = page + " table";
  const table = element("table"),
    head = table.createTHead().insertRow(),
    body = table.createTBody();
  for (const col of [...columns, "Details"])
    head.append(element("th", col === "MicroUSD" ? "Cost" : col));
  const count = element("p", null, "caption");
  count.role = "status";
  function draw() {
    body.replaceChildren();
    const q = filter.value.trim().toLowerCase();
    const matches = rows.filter((row) =>
      columns.some((col) => format(col, row[col]).toLowerCase().includes(q)),
    );
    count.textContent = matches.length + " matching records";
    for (const row of matches) {
      const tr = body.insertRow();
      for (const col of columns)
        tr.insertCell().textContent = format(col, row[col]);
      const detail = button(
        "Inspect",
        () => {
          if (page === "Requests") openForm("request.get", { ID: row.ID });
          else if (page === "Agent runs")
            openForm("run.get", { RunID: row.ID });
          else {
            show(row.Name || row.ID || page, element("pre", display(row)));
            if (page === "Virtual keys") {
              const choices = element("div", null, "row");
              for (const action of [
                "policy.get",
                "key.rotate",
                "key.revoke",
              ].filter(can))
                choices.append(
                  operationButton(action, { KeyID: row.ID, "Key?": row.ID }),
                );
              modal.prepend(choices);
            }
          }
        },
        "link",
      );
      detail.ariaLabel = "Inspect " + (row.Name || row.ID || "record");
      tr.insertCell().append(detail);
    }
  }
  filter.oninput = draw;
  draw();
  scroll.append(table);
  card.append(label, count, scroll);
  view.append(card);
}

function navigate(name) {
  page = name;
  document.title = page + " · Delino Gateway";
  $("#title").textContent = page;
  $("#title").focus();
  $("#description").textContent = pages[page][1];
  for (const item of $("nav").querySelectorAll("button"))
    item.setAttribute(
      "aria-current",
      item.textContent === page ? "page" : "false",
    );
  view.replaceChildren();
  refresh();
}

async function refresh() {
  activeRead?.abort();
  const { signal } = (activeRead = new AbortController());
  freshUntil = 0;
  activity.textContent = "Loading " + page.toLowerCase() + "…";
  problem.textContent = "";
  $("#actions").replaceChildren();
  const [method, , , actions = [], columns] = pages[page];
  try {
    const { data: directory } = await execute(
      session,
      "identity.list",
      {},
      signal,
    );
    if (signal.aborted) return;
    const options = directory.Workspaces || [];
    workspace.replaceChildren(...options.map((w) => new Option(w.Name, w.ID)));
    if (!options.some((w) => w.ID === session.Workspace)) {
      session.Workspace = options[0]?.ID || "";
      view.replaceChildren();
    }
    workspace.value = session.Workspace;
    permissions = directory.Permissions?.[session.Workspace] || [];
    if (!session.Workspace && method !== "identity.list") {
      view.replaceChildren();
      activity.textContent =
        "No workspace selected. Open Access to view your teams and available actions.";
      return;
    }
    const buttons = actions
      .filter((action) =>
        method === "identity.list" ? canAccess(action, directory) : can(action),
      )
      .map((action) => operationButton(action));
    if (buttons.length) buttons[0].className = "primary";
    $("#actions").replaceChildren(...buttons);
    const data =
      method === "identity.list"
        ? directory
        : (await execute(session, method, {}, signal)).data;
    if (signal.aborted) return;
    view.replaceChildren();
    if (page === "Overview") overview(data);
    else if (columns) records(data || [], columns);
    else if (data && Object.keys(data).length) {
      for (const [key, value] of Object.entries(data)) {
        const card = article(key);
        card.append(element("pre", display({ [key]: value })));
        view.append(card);
      }
    } else
      view.append(
        article(
          "No records yet",
          "Refresh after changing your workspace settings.",
        ),
      );
    freshUntil = Date.now() + 60000;
    activity.textContent = "Updated " + new Date().toLocaleTimeString();
  } catch (err) {
    if (signal.aborted) return;
    if (err.code === "unauthenticated") {
      reset(friendly(err));
      return;
    }
    if (err.code === "permission_denied") {
      view.replaceChildren();
      $("#actions").replaceChildren();
    }
    activity.textContent = view.hasChildNodes()
      ? "Stale data. Refresh to check for changes."
      : "";
    problem.textContent = friendly(err);
  }
}

for (const [label, [, , path]] of Object.entries(pages)) {
  const item = button(label, () => navigate(label));
  const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  icon.setAttribute("viewBox", "0 0 24 24");
  icon.setAttribute("aria-hidden", "true");
  const drawing = document.createElementNS(icon.namespaceURI, "path");
  drawing.setAttribute("d", path);
  icon.append(drawing);
  item.prepend(icon);
  $("nav").append(item);
}
workspace.onchange = () => {
  session.Workspace = workspace.value;
  navigate(page);
};
$("#refresh").onclick = refresh;
window.setInterval(() => {
  if (freshUntil && Date.now() >= freshUntil) {
    freshUntil = 0;
    activity.textContent = "Stale data. Refresh to check for changes.";
  }
}, 5000);
window.addEventListener("pagehide", () => reset());
showLogin("login");
