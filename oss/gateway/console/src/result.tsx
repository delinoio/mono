// SPDX-License-Identifier: Apache-2.0
import { CopyState, useCopyState } from "./clipboard";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDuration,
  formatMicroUSD,
  formatNumber,
  formatPerMillionUSD,
  isZeroTime,
  redactValue,
} from "./format";
import { display, type Values } from "./operations";
import { Badge, RawJsonDetails } from "./ui";

export interface RunRecord {
  ID: string;
  ParentID?: string;
  KeyID?: string;
  Runtime?: string;
  StartedAt?: string;
  ConfirmedAt?: string;
  StoppedAt?: string;
}

export interface RunTimelineItem {
  Kind: string;
  At: string;
  DurationMS: number;
  RequestID?: string;
}

export interface RunToolCall {
  RunID: string;
  RequestID: string;
  CallID: string;
  Name: string;
  Rule?: string;
  Outcome: "success" | "failed" | "blocked";
  DurationMS: number;
  At: string;
}

export interface RunTrace {
  Runs: RunRecord[];
  Timeline?: RunTimelineItem[];
  Tools?: RunToolCall[] | null;
  Usage?: unknown;
}

export function runState(run: RunRecord): { label: string; tone: BadgeTone } {
  const confirmed = !isZeroTime(run.ConfirmedAt);
  const blocked = !isZeroTime(run.StoppedAt);
  if (confirmed)
    return { label: "Termination confirmed", tone: BadgeTone.Success };
  if (blocked) return { label: "Gateway blocked", tone: BadgeTone.Danger };
  return { label: "Running", tone: BadgeTone.Accent };
}

export function RunTree({ runs }: { runs: RunRecord[] }) {
  const children = new Map<string, RunRecord[]>();
  const roots: RunRecord[] = [];
  for (const run of runs) {
    const parent = run.ParentID || "";
    (children.get(parent) ?? roots).push(run);
    children.set(run.ID, []);
  }
  function branch(items: RunRecord[]): React.ReactNode {
    if (!items.length) return null;
    return (
      <ul className="run-tree">
        {items.map((run) => {
          const { label, tone } = runState(run);
          return (
            <li key={run.ID}>
              <div className="run-node">
                <span className="cell-mono">{run.ID}</span>
                <Badge tone={tone}>{label}</Badge>
              </div>
              {branch(children.get(run.ID) ?? [])}
            </li>
          );
        })}
      </ul>
    );
  }
  return branch(roots);
}

function extractOneTimeToken(data: unknown): string | null {
  if (!data || typeof data !== "object") return null;
  for (const [key, value] of Object.entries(data as Values)) {
    if (/token$/i.test(key) && typeof value === "string" && value.length > 0) {
      return value;
    }
  }
  return null;
}

function CompareCards({ method, items }: { method: string; items: Values[] }) {
  return (
    <div className="compare-grid">
      {items.map((raw, index) => {
        const item = redactValue(raw);
        const heading = String(
          item.Model ||
            item.Alias ||
            (item.Provider
              ? `${item.Provider} / ${item.ID}`
              : `Item ${index + 1}`),
        );
        const text =
          typeof item.Output === "string"
            ? item.Output
            : typeof item.Text === "string"
              ? item.Text
              : typeof item.Response === "string"
                ? item.Response
                : null;
        // A failed Playground alias is a normal row with a non-200 Status.
        const failed = typeof item.Status === "number" && item.Status !== 200;
        return (
          <article className="compare-card" key={index}>
            <div className="compare-card-head">
              <h3>{heading}</h3>
              {item.Provider != null && (
                <Badge tone={BadgeTone.Neutral}>{String(item.Provider)}</Badge>
              )}
            </div>
            {method === "model.compare" ? (
              <dl className="kv-compact">
                {item.Context != null && (
                  <div className="kv-row">
                    <dt>Context</dt>
                    <dd className="cell-numeric">
                      {formatNumber(item.Context)}
                    </dd>
                  </div>
                )}
                {item.InputUSD != null && (
                  <div className="kv-row">
                    <dt>Input / 1M</dt>
                    <dd className="cell-numeric">
                      {formatPerMillionUSD(item.InputUSD)}
                    </dd>
                  </div>
                )}
                {item.OutputUSD != null && (
                  <div className="kv-row">
                    <dt>Output / 1M</dt>
                    <dd className="cell-numeric">
                      {formatPerMillionUSD(item.OutputUSD)}
                    </dd>
                  </div>
                )}
                {Array.isArray(item.Features) && item.Features.length > 0 && (
                  <div className="kv-row">
                    <dt>Features</dt>
                    <dd className="pill-list">
                      {(item.Features as unknown[]).map((f, i) => (
                        <Badge key={i}>{String(f)}</Badge>
                      ))}
                    </dd>
                  </div>
                )}
                {item.Stale !== undefined && (
                  <div className="kv-row">
                    <dt>Freshness</dt>
                    <dd>
                      <Badge
                        tone={
                          item.Stale ? BadgeTone.Warning : BadgeTone.Success
                        }
                      >
                        {item.Stale ? "Stale" : "Fresh"}
                      </Badge>
                    </dd>
                  </div>
                )}
              </dl>
            ) : (
              <>
                <div className="row">
                  {failed && (
                    <Badge tone={BadgeTone.Danger}>
                      {["Failed", item.Status, item.Code]
                        .filter(Boolean)
                        .join(" · ")}
                    </Badge>
                  )}
                  {typeof item.DurationMS === "number" && (
                    <Badge mono>{formatDuration(item.DurationMS)}</Badge>
                  )}
                  {typeof item.Tokens === "number" && (
                    <Badge mono>{formatNumber(item.Tokens)} tok</Badge>
                  )}
                  {typeof item.MicroUSD === "number" && (
                    <Badge tone={BadgeTone.Accent} mono>
                      {formatMicroUSD(item.MicroUSD)}
                    </Badge>
                  )}
                </div>
                {text && <p className="compare-output">{text}</p>}
              </>
            )}
            <RawJsonDetails value={raw} />
          </article>
        );
      })}
    </div>
  );
}

interface Props {
  method: string;
  data: unknown;
  oneTime: boolean;
  inspect?: (id: string) => void;
}

export function ResultContent({ method, data, oneTime, inspect }: Props) {
  const { state: copyState, copy: copyValue } = useCopyState();

  if (method === "run.get" && Array.isArray((data as RunTrace | null)?.Runs)) {
    const trace = data as RunTrace;
    return (
      <>
        <h3>Run tree</h3>
        <RunTree runs={trace.Runs} />
        <h3>Timeline</h3>
        <div className="timeline-list">
          {trace.Timeline?.map((item, index) => (
            <article className="timeline-item" key={index}>
              <div className="timeline-head">
                <h3>{item.Kind}</h3>
                <Badge mono>{formatDuration(item.DurationMS)}</Badge>
              </div>
              <p className="caption">{item.At}</p>
              {item.RequestID && inspect && (
                <div>
                  <button
                    type="button"
                    className="link mono"
                    onClick={() => inspect(item.RequestID!)}
                  >
                    {item.RequestID}
                  </button>
                </div>
              )}
              <RawJsonDetails value={item} />
            </article>
          ))}
        </div>
        <h3>Tool calls and usage</h3>
        <pre className="code-block">
          {display({ Tools: trace.Tools, Usage: trace.Usage })}
        </pre>
      </>
    );
  }

  if (["playground", "model.compare"].includes(method) && Array.isArray(data)) {
    return <CompareCards method={method} items={asArray(data)} />;
  }

  if (method === "config.import" && data && typeof data === "object") {
    const report = redactValue(asRecord(data));
    const warnings = asArray<unknown>(report.Warnings ?? report.Unsupported);
    const routes = asArray<unknown>(report.Routes ?? report.Aliases);
    return (
      <div className="section-stack">
        {warnings.length > 0 && (
          <div className="notice notice-warning">
            {warnings.length} warning or unsupported option
            {warnings.length === 1 ? "" : "s"} detected. Review before applying.
          </div>
        )}
        <dl className="kv-grid">
          <div className="kv-item">
            <dt>Proposed routes</dt>
            <dd>{routes.length}</dd>
          </div>
          <div className="kv-item">
            <dt>Warnings / conflicts</dt>
            <dd>{warnings.length}</dd>
          </div>
        </dl>
        <pre className="code-block">{display(data)}</pre>
      </div>
    );
  }

  const token = oneTime ? extractOneTimeToken(data) : null;
  const formatted = display(data, oneTime);
  return (
    <>
      {oneTime && (
        <p className="notice notice-warning">
          Store this token securely. You cannot retrieve it after closing this
          dialog.
        </p>
      )}
      {token && (
        <>
          <div className="endpoint-row">
            <pre className="endpoint-box">{token}</pre>
            <button
              type="button"
              className="small"
              onClick={() => copyValue(token)}
            >
              {copyState === CopyState.Copied ? "Copied" : "Copy"}
            </button>
          </div>
          {copyState === CopyState.Failed && (
            <p className="notice" role="alert">
              Could not copy automatically. Select and copy the token manually.
            </p>
          )}
        </>
      )}
      <pre className="code-block">{formatted}</pre>
    </>
  );
}
