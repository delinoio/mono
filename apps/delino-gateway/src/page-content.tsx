// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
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

const setupSteps: { page: Page; hint: string }[] = [
  { page: "Providers", hint: "Register model endpoints" },
  { page: "Provider keys", hint: "Add upstream credentials" },
  { page: "Aliases", hint: "Map model names" },
  { page: "Policies", hint: "Set routing limits" },
  { page: "Virtual keys", hint: "Issue client tokens" },
  { page: "Requests", hint: "Inspect live traffic" },
];

const totals: { key: string; label: string; icon: string }[] = [
  {
    key: "Requests",
    label: "Requests",
    icon: "M2 12h4l3-7 4 14 3-7h6",
  },
  {
    key: "Tokens",
    label: "Tokens",
    icon: "M12 3 3 7.5 12 12l9-4.5zM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5",
  },
  {
    key: "MicroUSD",
    label: "Spend in USD",
    icon: "M12 3v18M16.5 7.5c0-1.7-2-3-4.5-3s-4.5 1.3-4.5 3 2 3 4.5 3 4.5 1.3 4.5 3-2 3-4.5 3-4.5-1.3-4.5-3",
  },
];

const numericColumns = new Set([
  "MicroUSD",
  "Tokens",
  "Context",
  "InputUSD",
  "OutputUSD",
  "Routes",
]);

const monoColumns = new Set([
  "ID",
  "BaseURL",
  "Model",
  "ParentID",
  "KeyID",
  "Alias",
  "Owner",
]);

const strongColumns = new Set(["Name", "Provider"]);

function renderCell(col: string, value: unknown) {
  const text = format(col, value);
  if (typeof value === "boolean") {
    const tone =
      col === "Mock"
        ? value
          ? "badge badge-accent"
          : "badge"
        : col === "Local"
          ? value
            ? "badge badge-success"
            : "badge"
          : col === "Stale"
            ? value
              ? "badge badge-warning"
              : "badge badge-success"
            : value
              ? "badge badge-accent"
              : "badge";
    return <span className={tone}>{text}</span>;
  }
  if (col === "Status" && text !== "—") {
    const lower = text.toLowerCase();
    const tone =
      lower === "active" ||
      lower === "ok" ||
      lower === "healthy" ||
      lower.startsWith("2")
        ? "badge badge-success"
        : lower.includes("revok") ||
            lower.includes("error") ||
            lower.includes("fail") ||
            lower.startsWith("4") ||
            lower.startsWith("5")
          ? "badge badge-danger"
          : lower.includes("pend") || lower.includes("degrad")
            ? "badge badge-warning"
            : "badge";
    return <span className={tone}>{text}</span>;
  }
  return text;
}

function cellClass(col: string) {
  if (numericColumns.has(col)) return "cell-numeric";
  if (monoColumns.has(col)) return "cell-mono";
  if (strongColumns.has(col)) return "cell-strong";
  return undefined;
}

function Overview({
  data,
  navigate,
}: {
  data: Values;
  navigate: (page: Page) => void;
}) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<number | undefined>(undefined);
  const endpoint = location.origin + "/v1";

  useEffect(() => {
    return () => {
      if (timer.current !== undefined) window.clearTimeout(timer.current);
    };
  }, []);

  async function copyEndpoint() {
    try {
      await navigator.clipboard?.writeText(endpoint);
      setCopied(true);
      if (timer.current !== undefined) window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  }

  return (
    <>
      <div className="kpi-grid">
        {totals.map(({ key, label, icon }) => {
          const n = data[key];
          const amount =
            typeof n !== "number"
              ? "Unknown"
              : key === "MicroUSD"
                ? format(key, n)
                : n.toLocaleString("en-US");
          return (
            <article className="kpi-card" key={key}>
              <div className="kpi-head">
                <span className="kpi-label">{label}</span>
                <span className="kpi-icon" aria-hidden="true">
                  <svg className="icon" viewBox="0 0 24 24">
                    <path d={icon} />
                  </svg>
                </span>
              </div>
              <strong className="value">{amount}</strong>
            </article>
          );
        })}
      </div>
      <div className="overview-grid">
        <article className="surface-card">
          <h2>Connect an application</h2>
          <p className="card-subtitle">
            Choose a mock provider for a local test. For a real provider,
            register its credentials before binding an alias.
          </p>
          <ol className="setup-grid">
            {setupSteps.map((step, index) => (
              <li key={step.page}>
                <button
                  type="button"
                  className="setup-tile"
                  onClick={() => navigate(step.page)}
                >
                  <span className="setup-tile-main">
                    <span className="setup-step-num" aria-hidden="true">
                      {index + 1}
                    </span>
                    <span className="setup-tile-copy">
                      <span className="setup-tile-title">{step.page}</span>
                      <span className="setup-tile-hint">{step.hint}</span>
                    </span>
                  </span>
                  <svg
                    className="icon setup-chevron"
                    viewBox="0 0 24 24"
                    aria-hidden="true"
                  >
                    <path d="m9 6 6 6-6 6" />
                  </svg>
                </button>
              </li>
            ))}
          </ol>
        </article>
        <article className="surface-card">
          <h2>OpenAI-compatible endpoint</h2>
          <p className="card-subtitle">
            Point your OpenAI SDK at this base URL. Set the virtual key in your
            environment and use the alias as the model.
          </p>
          <div className="endpoint-row">
            <pre className="endpoint-box">{endpoint}</pre>
            <button type="button" className="small" onClick={copyEndpoint}>
              {copied ? "Copied" : "Copy"}
            </button>
          </div>
          <pre className="code-block">
            {`OPENAI_BASE_URL=${endpoint}\nOPENAI_API_KEY=<your-virtual-key>\n# Use a configured model alias as the model`}
          </pre>
        </article>
      </div>
    </>
  );
}

function StructuredSection({
  title,
  value,
}: {
  title: string;
  value: unknown;
}) {
  const redacted = (JSON.parse(display({ [title]: value })) as Values)[title];

  if (
    Array.isArray(redacted) &&
    redacted.length > 0 &&
    redacted.every(
      (item) =>
        item !== null && typeof item === "object" && !Array.isArray(item),
    )
  ) {
    const items = redacted as Values[];
    const cols = Array.from(
      new Set(items.flatMap((item) => Object.keys(item))),
    ).slice(0, 6);
    return (
      <article className="surface-card">
        <div className="card-header">
          <h2>{title}</h2>
          <span className="badge">{items.length}</span>
        </div>
        <div className="scroll" tabIndex={0} role="region" aria-label={title}>
          <table>
            <thead>
              <tr>
                {cols.map((col) => (
                  <th key={col}>{col}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {items.map((row, index) => (
                <tr key={index}>
                  {cols.map((col) => (
                    <td key={col} className={cellClass(col)}>
                      {renderCell(col, row[col])}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <details className="raw-details">
          <summary>Raw JSON</summary>
          <pre className="code-block">{display({ [title]: value })}</pre>
        </details>
      </article>
    );
  }

  if (
    redacted !== null &&
    typeof redacted === "object" &&
    !Array.isArray(redacted)
  ) {
    const pairs = Object.entries(redacted as Values);
    const scalars = pairs.filter(
      ([, v]) => v === null || typeof v !== "object",
    );
    const nested = pairs.filter(([, v]) => v !== null && typeof v === "object");
    return (
      <article className="surface-card">
        <div className="card-header">
          <h2>{title}</h2>
        </div>
        {scalars.length > 0 && (
          <dl className="kv-grid">
            {scalars.map(([k, v]) => (
              <div className="kv-item" key={k}>
                <dt>{k}</dt>
                <dd>{renderCell(k, v)}</dd>
              </div>
            ))}
          </dl>
        )}
        {nested.length > 0 && (
          <pre className="code-block">{display({ [title]: value })}</pre>
        )}
      </article>
    );
  }

  if (redacted === null || typeof redacted !== "object") {
    return (
      <article className="surface-card">
        <div className="card-header">
          <h2>{title}</h2>
          <span className="badge">{format(title, redacted)}</span>
        </div>
      </article>
    );
  }

  return (
    <article className="surface-card">
      <div className="card-header">
        <h2>{title}</h2>
        {Array.isArray(redacted) && (
          <span className="badge">{redacted.length}</span>
        )}
      </div>
      <pre className="code-block">{display({ [title]: value })}</pre>
    </article>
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
      <div className="section-stack">
        {entries.map(([key, value]) => (
          <StructuredSection key={key} title={key} value={value} />
        ))}
      </div>
    ) : (
      <article className="empty-state">
        <span className="empty-icon" aria-hidden="true">
          <svg className="icon" viewBox="0 0 24 24">
            <path d="M4 6h16M4 12h16M4 18h10" />
          </svg>
        </span>
        <h2>No records yet</h2>
        <p>Refresh after changing your workspace settings.</p>
      </article>
    );
  }
  const rows: Values[] = Array.isArray(data) ? data : [];
  if (!rows.length)
    return (
      <article className="empty-state">
        <span className="empty-icon" aria-hidden="true">
          <svg className="icon" viewBox="0 0 24 24">
            <path d="M4 6h16M4 12h16M4 18h10" />
          </svg>
        </span>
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
  const filterId = "filter-" + page.toLowerCase().replace(/\s+/g, "-");

  return (
    <article className="table-card">
      <div className="table-toolbar">
        <div className="search-field">
          <label className="search-field-label" htmlFor={filterId}>
            Filter {page.toLowerCase()}
          </label>
          <svg
            className="icon search-icon"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path d="M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16ZM21 21l-4.35-4.35" />
          </svg>
          <input
            id={filterId}
            type="search"
            placeholder={"Filter " + page.toLowerCase() + "…"}
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
          />
        </div>
        <span className="badge" role="status">
          {matches.length} matching records
        </span>
      </div>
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
                <th
                  key={col}
                  className={
                    col === "Details"
                      ? "cell-actions"
                      : numericColumns.has(col)
                        ? "cell-numeric"
                        : undefined
                  }
                >
                  {col === "MicroUSD" ? "Cost" : col}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {matches.map((row, index) => (
              <tr key={index}>
                {columns.map((col) => (
                  <td key={col} className={cellClass(col)}>
                    {renderCell(col, row[col])}
                  </td>
                ))}
                <td className="cell-actions">
                  <button
                    type="button"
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
