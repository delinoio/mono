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
import { plural, t } from "./i18n";
import { display, maskGuardPatterns, type Values } from "./operations";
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

export enum RunPhase {
  Running = "running",
  Blocked = "blocked",
  Confirmed = "confirmed",
}

export function runState(run: RunRecord): {
  phase: RunPhase;
  label: string;
  tone: BadgeTone;
} {
  const confirmed = !isZeroTime(run.ConfirmedAt);
  const blocked = !isZeroTime(run.StoppedAt);
  if (confirmed)
    return {
      phase: RunPhase.Confirmed,
      label: t("run.confirmed"),
      tone: BadgeTone.Success,
    };
  if (blocked)
    return {
      phase: RunPhase.Blocked,
      label: t("run.blocked"),
      tone: BadgeTone.Danger,
    };
  return {
    phase: RunPhase.Running,
    label: t("run.running"),
    tone: BadgeTone.Accent,
  };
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

function hasRate(value: unknown): boolean {
  return value != null && value !== "";
}

/** Effective rates of one tier, including rates it inherits from the base. */
function tierRates(item: Values, tier: Values) {
  const input = hasRate(tier.InputUSD) ? tier.InputUSD : item.InputUSD;
  const output = hasRate(tier.OutputUSD) ? tier.OutputUSD : item.OutputUSD;
  // A tier that names an input rate without a cache rate prices cache reads
  // at that input rate, as the gateway does for a request in this tier.
  const cached = hasRate(tier.CachedUSD)
    ? tier.CachedUSD
    : hasRate(item.CachedUSD)
      ? hasRate(tier.InputUSD)
        ? tier.InputUSD
        : item.CachedUSD
      : undefined;
  return { input, output, cached };
}

function CompareCards({ method, items }: { method: string; items: Values[] }) {
  return (
    <div className="compare-grid">
      {items.map((raw, index) => {
        const item = redactValue(raw);
        // Keep the requested alias alongside the resolved model so Playground
        // cards stay distinct when two aliases share a model.
        const alias = item.Alias ? String(item.Alias) : "";
        const model = item.Model ? String(item.Model) : "";
        const tiers = asArray<Values>(item.Tiers)
          .map((tier) => asRecord(tier))
          .filter(
            (tier) =>
              typeof tier.AboveInput === "number" &&
              Number.isFinite(tier.AboveInput) &&
              tier.AboveInput > 0,
          );
        const tiered = tiers.length > 0;
        const heading = alias
          ? model
            ? `${alias} → ${model}`
            : alias
          : model ||
            (item.Provider
              ? `${item.Provider} / ${item.ID}`
              : t("result.itemNumber", { number: index + 1 }));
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
                    <dt>{t("common.context")}</dt>
                    <dd className="cell-numeric">
                      {formatNumber(item.Context)}
                    </dd>
                  </div>
                )}
                {tiered && (
                  <div className="kv-row">
                    <dt>{t("result.pricing")}</dt>
                    <dd>
                      <Badge tone={BadgeTone.Accent}>
                        {t("result.tiered")}
                      </Badge>
                    </dd>
                  </div>
                )}
                {item.InputUSD != null && (
                  <div className="kv-row">
                    <dt>{t("common.input1m")}</dt>
                    <dd className="cell-numeric">
                      {formatPerMillionUSD(item.InputUSD)}
                    </dd>
                  </div>
                )}
                {item.OutputUSD != null && (
                  <div className="kv-row">
                    <dt>{t("common.output1m")}</dt>
                    <dd className="cell-numeric">
                      {formatPerMillionUSD(item.OutputUSD)}
                    </dd>
                  </div>
                )}
                {hasRate(item.CachedUSD) && (
                  <div className="kv-row">
                    <dt>{t("result.cached1m")}</dt>
                    <dd className="cell-numeric">
                      {formatPerMillionUSD(item.CachedUSD)}
                    </dd>
                  </div>
                )}
                {tiers.map((tier, tierIndex) => {
                  const rates = tierRates(item, tier);
                  return (
                    <div
                      className="kv-row"
                      key={`${String(tier.AboveInput)}-${tierIndex}`}
                    >
                      <dt>
                        {t("priceReview.tier", {
                          tokens: formatNumber(tier.AboveInput),
                        })}
                      </dt>
                      <dd className="tier-rates">
                        {hasRate(rates.input) && (
                          <span>
                            {t("common.input1m")}{" "}
                            {formatPerMillionUSD(rates.input)}
                          </span>
                        )}
                        {hasRate(rates.output) && (
                          <span>
                            {t("common.output1m")}{" "}
                            {formatPerMillionUSD(rates.output)}
                          </span>
                        )}
                        {hasRate(rates.cached) && (
                          <span>
                            {t("result.cached1m")}{" "}
                            {formatPerMillionUSD(rates.cached)}
                          </span>
                        )}
                      </dd>
                    </div>
                  );
                })}
                {Array.isArray(item.Features) && item.Features.length > 0 && (
                  <div className="kv-row">
                    <dt>{t("result.features")}</dt>
                    <dd className="pill-list">
                      {(item.Features as unknown[]).map((f, i) => (
                        <Badge key={i}>{String(f)}</Badge>
                      ))}
                    </dd>
                  </div>
                )}
                {item.Stale !== undefined && (
                  <div className="kv-row">
                    <dt>{t("common.freshness")}</dt>
                    <dd>
                      <Badge
                        tone={
                          item.Stale ? BadgeTone.Warning : BadgeTone.Success
                        }
                      >
                        {item.Stale ? t("common.stale") : t("common.fresh")}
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
                      {[t("common.failed"), item.Status, item.Code]
                        .filter(Boolean)
                        .join(" · ")}
                    </Badge>
                  )}
                  {typeof item.DurationMS === "number" && (
                    <Badge mono>{formatDuration(item.DurationMS)}</Badge>
                  )}
                  {typeof item.Tokens === "number" && (
                    <Badge mono>
                      {t("result.tokens", {
                        tokens: formatNumber(item.Tokens),
                      })}
                    </Badge>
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

/** Whether a route preview result has quote entries to display. */
export function hasRoutePreview(data: unknown): boolean {
  const preview = asRecord(data);
  return !preview.Denial && asArray(preview.Quotes).length > 0;
}

function RoutePreview({ data }: { data: unknown }) {
  const preview = asRecord(data);
  const quotes = asArray<Values>(preview.Quotes);
  const routes = asArray<Values>(preview.Routes);
  const selected = typeof preview.Selected === "number" ? preview.Selected : -1;
  return (
    <div className="section-stack">
      <div className="compare-grid">
        {quotes.map((quote, index) => {
          const route = asRecord(routes[index]);
          const target = [route.Provider, route.Model]
            .filter((part) => part != null && part !== "")
            .map(String)
            .join(" / ");
          // A quote with unavailable pricing is not a zero charge.
          const unpriced = quote.Known === false || Boolean(route.UnknownCost);
          return (
            <article className="compare-card" key={index}>
              <div className="compare-card-head">
                <h3>
                  {target || t("result.routeNumber", { number: index + 1 })}
                </h3>
                {index === selected && (
                  <Badge tone={BadgeTone.Success}>
                    {t("result.selectedRoute")}
                  </Badge>
                )}
              </div>
              <dl className="kv-compact">
                <div className="kv-row">
                  <dt>{t("result.expectedCost")}</dt>
                  <dd className="cell-numeric">
                    {unpriced
                      ? t("usage.unpriced")
                      : formatMicroUSD(quote.Expected)}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("result.maximumCost")}</dt>
                  <dd className="cell-numeric">
                    {unpriced
                      ? t("usage.unpriced")
                      : formatMicroUSD(quote.Maximum)}
                  </dd>
                </div>
              </dl>
            </article>
          );
        })}
      </div>
      <RawJsonDetails value={data} />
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
        <h3>{t("common.runTree")}</h3>
        <RunTree runs={trace.Runs} />
        <h3>{t("common.timeline")}</h3>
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
        <h3>{t("result.toolCallsAndUsage")}</h3>
        <pre className="code-block">
          {display({ Tools: trace.Tools, Usage: trace.Usage })}
        </pre>
      </>
    );
  }

  if (["playground", "model.compare"].includes(method) && Array.isArray(data)) {
    return <CompareCards method={method} items={asArray(data)} />;
  }

  if (
    (method === "estimate" || method === "simulate") &&
    hasRoutePreview(data)
  ) {
    return <RoutePreview data={data} />;
  }

  if (method === "config.import" && data && typeof data === "object") {
    const report = redactValue(asRecord(data));
    const warnings = asArray<unknown>(report.Warnings);
    const routes = asArray<unknown>(report.Routes);
    return (
      <div className="section-stack">
        {warnings.length > 0 && (
          <div className="notice notice-warning">
            {plural(
              "result.warningOrUnsupportedOptionsDetectedCount",
              warnings.length,
            )}
          </div>
        )}
        <dl className="kv-grid">
          <div className="kv-item">
            <dt>{t("result.proposedRoutes")}</dt>
            <dd>{routes.length}</dd>
          </div>
          <div className="kv-item">
            <dt>{t("result.warningsConflicts")}</dt>
            <dd>{warnings.length}</dd>
          </div>
        </dl>
        <pre className="code-block">{display(data)}</pre>
      </div>
    );
  }

  const token = oneTime ? extractOneTimeToken(data) : null;
  // Look up by ID and Replace policy open these results from the Policies page,
  // and both responses carry the stored guard rules.
  const shown =
    method === "policy.get" || method === "policy.set"
      ? maskGuardPatterns(data)
      : data;
  const formatted = display(shown, oneTime);
  return (
    <>
      {oneTime && (
        <p className="notice notice-warning">
          {t("result.storeThisTokenSecurelyYou")}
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
              {copyState === CopyState.Copied
                ? t("common.copied")
                : t("common.copy")}
            </button>
          </div>
          {copyState === CopyState.Failed && (
            <p className="notice" role="alert">
              {t("result.couldNotCopyAutomaticallySelect")}
            </p>
          )}
        </>
      )}
      <pre className="code-block">{formatted}</pre>
    </>
  );
}
