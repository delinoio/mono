// SPDX-License-Identifier: Apache-2.0
import { useState } from "react";
import type { DialogView } from "./dialog";
import {
  display,
  operations,
  type Action,
  type Page,
  type Values,
} from "./operations";

const usd = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  minimumFractionDigits: 2,
  maximumFractionDigits: 6,
});

function format(key: string, value: unknown) {
  if (value == null || value === "" || String(value).startsWith("0001-01-01T"))
    return "—";
  if (key === "MicroUSD" && typeof value === "number")
    return usd.format(value / 1000000);
  if (typeof value === "boolean") return value ? "Yes" : "No";
  if (Array.isArray(value)) return String(value.length);
  if (typeof value === "object") return display(value);
  return String(value);
}

const setup: Page[] = [
  "Providers",
  "Provider keys",
  "Aliases",
  "Policies",
  "Virtual keys",
  "Requests",
];
const totals = {
  Requests: "Requests",
  Tokens: "Tokens",
  MicroUSD: "Spend in USD",
};

function Overview({
  data,
  navigate,
}: {
  data: Values;
  navigate: (page: Page) => void;
}) {
  return (
    <>
      <div className="cards">
        {Object.entries(totals).map(([key, label]) => {
          const n = data[key];
          const amount =
            typeof n !== "number"
              ? "Unknown"
              : key === "MicroUSD"
                ? format(key, n)
                : n.toLocaleString("en-US");
          return (
            <article key={key}>
              <span className="caption">{label}</span>
              <strong className="value">{amount}</strong>
            </article>
          );
        })}
      </div>
      <article>
        <h2>Connect an application</h2>
        <p>
          Choose a mock provider for a local test. For a real provider, register
          its credentials before binding an alias.
        </p>
        <ol>
          {setup.map((name) => (
            <li key={name}>
              <button className="link" onClick={() => navigate(name)}>
                {name}
              </button>
            </li>
          ))}
        </ol>
        <p>
          Point your OpenAI SDK at this base URL. Set the virtual key in your
          environment and use the alias as the model.
        </p>
        <pre>{location.origin}/v1</pre>
      </article>
    </>
  );
}

interface Props {
  page: Page;
  data: unknown;
  columns?: string[];
  next?: Action;
  navigate: (name: Page) => void;
  open: (view: DialogView) => void;
}

export function PageContent({
  page,
  data,
  columns,
  next,
  navigate,
  open,
}: Props) {
  const [filter, setFilter] = useState("");
  if (page === "Overview")
    return <Overview data={(data ?? {}) as Values} navigate={navigate} />;
  if (!columns) {
    const entries = Object.entries(data ?? {});
    return entries.length ? (
      entries.map(([key, value]) => (
        <article key={key}>
          <h2>{key}</h2>
          <pre>{display({ [key]: value })}</pre>
        </article>
      ))
    ) : (
      <article>
        <h2>No records yet</h2>
        <p>Refresh after changing your workspace settings.</p>
      </article>
    );
  }
  const rows: Values[] = Array.isArray(data) ? data : [];
  if (!rows.length)
    return (
      <article>
        <h2>No records yet</h2>
        <p>
          {next
            ? "Select “" + operations[next].title + "” to get started."
            : "Refresh after a workspace administrator adds records."}
        </p>
      </article>
    );

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) =>
    columns.some((col) => format(col, row[col]).toLowerCase().includes(query)),
  );
  function inspect(row: Values) {
    const id = String(row.ID ?? "");
    if (page === "Requests")
      open({ action: "request.get", initial: { ID: id } });
    else if (page === "Agent runs")
      open({ action: "run.get", initial: { RunID: id } });
    else open({ row, page });
  }
  return (
    <article>
      <label>
        Filter {page.toLowerCase()}
        <input
          type="search"
          value={filter}
          onChange={(event) => setFilter(event.target.value)}
        />
      </label>
      <p className="caption" role="status">
        {matches.length} matching records
      </p>
      <div
        className="scroll"
        tabIndex={0}
        role="region"
        aria-label={page + " table"}
      >
        <table>
          <thead>
            <tr>
              {[...columns, "Details"].map((col) => (
                <th key={col}>{col === "MicroUSD" ? "Cost" : col}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {matches.map((row, index) => (
              <tr key={index}>
                {columns.map((col) => (
                  <td key={col}>{format(col, row[col])}</td>
                ))}
                <td>
                  <button
                    className="link"
                    aria-label={"Inspect " + (row.Name || row.ID || "record")}
                    onClick={() => inspect(row)}
                  >
                    Inspect
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </article>
  );
}
