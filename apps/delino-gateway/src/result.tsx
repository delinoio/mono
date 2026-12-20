// SPDX-License-Identifier: Apache-2.0
import { CopyState, useCopyState } from "./clipboard";
import { display, type Values } from "./operations";

interface Run {
  ID: string;
  ParentID: string;
  ConfirmedAt?: string;
  StoppedAt?: string;
}

interface Trace {
  Runs: Run[];
  Timeline?: {
    Kind: string;
    At: string;
    DurationMS: number;
    RequestID?: string;
  }[];
  Tools: unknown;
  Usage: unknown;
}

function RunTree({ runs }: { runs: Run[] }) {
  const children = new Map<string, Run[]>();
  const roots: Run[] = [];
  for (const run of runs) {
    (children.get(run.ParentID) ?? roots).push(run);
    children.set(run.ID, []);
  }
  function branch(items: Run[]): React.ReactNode {
    if (!items.length) return null;
    return (
      <ul className="run-tree">
        {items.map((run) => {
          const confirmed =
            Boolean(run.ConfirmedAt) && !run.ConfirmedAt!.startsWith("0001-");
          const blocked =
            Boolean(run.StoppedAt) && !run.StoppedAt!.startsWith("0001-");
          const state = confirmed
            ? "Termination confirmed"
            : blocked
              ? "Gateway blocked"
              : "Running";
          const tone = confirmed
            ? "badge badge-success"
            : blocked
              ? "badge badge-danger"
              : "badge badge-accent";
          return (
            <li key={run.ID}>
              <div className="run-node">
                <span className="cell-mono">{run.ID}</span>
                <span className={tone}>{state}</span>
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

interface Props {
  method: string;
  data: unknown;
  oneTime: boolean;
  inspect?: (id: string) => void;
}

export function ResultContent({ method, data, oneTime, inspect }: Props) {
  const { state: copyState, copy: copyValue } = useCopyState();

  if (method === "run.get" && Array.isArray((data as Trace | null)?.Runs)) {
    const trace = data as Trace;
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
                <span className="badge mono">{item.DurationMS} ms</span>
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
              <pre className="code-block">{display(item)}</pre>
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
    return (
      <div className="compare-grid">
        {data.map((item: Values, index) => (
          <article className="compare-card" key={index}>
            <h3>
              {String(
                item.Model || item.Alias || item.Provider + " / " + item.ID,
              )}
            </h3>
            <pre className="code-block">{display(item)}</pre>
          </article>
        ))}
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
