// SPDX-License-Identifier: Apache-2.0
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
    return (
      <ul>
        {items.map((run) => {
          const state =
            run.ConfirmedAt && !run.ConfirmedAt.startsWith("0001-")
              ? "Termination confirmed"
              : run.StoppedAt && !run.StoppedAt.startsWith("0001-")
                ? "Gateway blocked"
                : "Running";
          return (
            <li key={run.ID}>
              {run.ID} · {state}
              {branch(children.get(run.ID) ?? [])}
            </li>
          );
        })}
      </ul>
    );
  }
  return branch(roots);
}

interface Props {
  method: string;
  data: unknown;
  oneTime: boolean;
  inspect?: (id: string) => void;
}

export function ResultContent({ method, data, oneTime, inspect }: Props) {
  if (method === "run.get" && Array.isArray((data as Trace | null)?.Runs)) {
    const trace = data as Trace;
    return (
      <>
        <h3>Run tree</h3>
        <RunTree runs={trace.Runs} />
        <h3>Timeline</h3>
        {trace.Timeline?.map((item, index) => (
          <article key={index}>
            <h2>{item.Kind}</h2>
            <p>
              {item.At} · {item.DurationMS} ms
            </p>
            {item.RequestID && inspect && (
              <button className="link" onClick={() => inspect(item.RequestID!)}>
                {item.RequestID}
              </button>
            )}
            <pre>{display(item)}</pre>
          </article>
        ))}
        <h3>Tool calls and usage</h3>
        <pre>{display({ Tools: trace.Tools, Usage: trace.Usage })}</pre>
      </>
    );
  }
  if (["playground", "model.compare"].includes(method) && Array.isArray(data)) {
    return (
      <div className="cards">
        {data.map((item: Values, index) => (
          <article key={index}>
            <h2>
              {String(
                item.Model || item.Alias || item.Provider + " / " + item.ID,
              )}
            </h2>
            <pre>{display(item)}</pre>
          </article>
        ))}
      </div>
    );
  }
  return (
    <>
      {oneTime && (
        <p className="notice">
          Store this token securely. You cannot retrieve it after closing this
          dialog.
        </p>
      )}
      <pre>{display(data, oneTime)}</pre>
    </>
  );
}
