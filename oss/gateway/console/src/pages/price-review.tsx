// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";
import {
  asArray,
  BadgeTone,
  formatPerMillionUSD,
  formatRelativeTime,
} from "../format";
import {
  canOperate,
  execute,
  friendly,
  ManagementError,
  supports,
  type Session,
} from "../operations";
import { Badge } from "../ui";

interface CacheRates {
  InputUSD: string;
  OutputUSD: string;
  CachedUSD?: string;
  CacheWriteUSD?: string;
}

interface Rates extends CacheRates {
  Tiers?: (CacheRates & { AboveInput: number })[];
}

enum PriceSource {
  Provider = "provider",
  ModelsDev = "models.dev",
}

interface PriceReview {
  Provider: string;
  Model: string;
  Current: Rates;
  Proposed: Rates;
  Source: PriceSource;
  At: string;
  Proposal: string;
}

enum Decision {
  Accept = "accept",
  Keep = "keep",
}

function pair({ InputUSD, OutputUSD }: CacheRates) {
  return `${formatPerMillionUSD(InputUSD)} / ${formatPerMillionUSD(OutputUSD)}`;
}

/** The rates beyond input and output, one line for each. */
function furtherRates(rates: Rates) {
  const lines = new Map<string, string>();
  function cache(label: string, item: CacheRates) {
    if (item.CachedUSD)
      lines.set(`${label}Cached`, formatPerMillionUSD(item.CachedUSD));
    if (item.CacheWriteUSD)
      lines.set(`${label}Cache write`, formatPerMillionUSD(item.CacheWriteUSD));
  }
  cache("", rates);
  for (const tier of rates.Tiers ?? []) {
    const label = `Above ${tier.AboveInput.toLocaleString("en-US")} tokens`;
    lines.set(label, pair(tier));
    cache(`${label} · `, tier);
  }
  return lines;
}

/** Shows only the further rates that the proposal changes. */
function changedRates(rates: Rates, other: Rates) {
  const mine = furtherRates(rates);
  const theirs = furtherRates(other);
  return [...new Set([...mine.keys(), ...theirs.keys()])]
    .filter((label) => mine.get(label) !== theirs.get(label))
    .map((label) => `${label}: ${mine.get(label) ?? "—"}`);
}

function Price({ rates, other }: { rates: Rates; other: Rates }) {
  return changedRates(rates, other).map((line) => (
    <span className="caption tabular" key={line}>
      {line}
    </span>
  ));
}

function rowKey({ Provider, Model }: PriceReview) {
  return `${Provider}\0${Model}`;
}

/** The price changes that wait for a decision. Shows nothing without one. */
export function PriceReviewCard({
  session,
  permissions,
  data,
  refresh,
}: {
  session: Session;
  permissions: string[];
  /** The page data. A new value reloads the reviews. */
  data: unknown;
  refresh: () => void;
}) {
  const [reviews, setReviews] = useState<PriceReview[]>([]);
  const [revision, setRevision] = useState(0);
  const [busy, setBusy] = useState("");
  const [problem, setProblem] = useState("");
  const [loadProblem, setLoadProblem] = useState("");
  const [done, setDone] = useState("");
  const canDecide = canOperate("model.resolve", permissions);

  useEffect(() => {
    if (!supports("model.review")) return;
    const controller = new AbortController();
    execute(session, "model.review", {}, controller.signal).then(
      (result) => {
        if (controller.signal.aborted) return;
        setLoadProblem("");
        setReviews(asArray<PriceReview>(result.data));
      },
      (error) => {
        if (!controller.signal.aborted)
          setLoadProblem(
            "Could not check for price changes. " + friendly(error),
          );
      },
    );
    return () => controller.abort();
  }, [data, revision]);

  async function decide(review: PriceReview, choice: Decision) {
    setBusy(rowKey(review));
    setProblem("");
    setDone("");
    try {
      await execute(session, "model.resolve", {
        Provider: review.Provider,
        ID: review.Model,
        Proposal: review.Proposal,
        Decision: choice,
      });
      setReviews((current) => current.filter((item) => item !== review));
      setDone(
        choice === Decision.Accept
          ? `The new price of ${review.Model} is in use.`
          : `${review.Model} keeps its current price.`,
      );
      refresh();
    } catch (error) {
      setProblem(friendly(error));
      // Another proposal replaced the one on the page. Show it.
      if (error instanceof ManagementError && error.code === "already_exists")
        setRevision((n) => n + 1);
    } finally {
      setBusy("");
    }
  }

  const feedback = (
    <>
      {[loadProblem, problem].filter(Boolean).map((text) => (
        <p className="notice" role="alert" key={text}>
          {text}
        </p>
      ))}
      <p className="notice notice-info" role="status" hidden={!done}>
        {done}
      </p>
    </>
  );
  if (reviews.length === 0) return feedback;

  const sources = [...new Set(reviews.map((review) => review.Source))].map(
    (source) => ({
      label: source === PriceSource.Provider ? "Provider" : source,
      at: reviews
        .filter((review) => review.Source === source)
        .map((review) => review.At)
        .sort()
        .at(-1),
    }),
  );
  return (
    <>
      {feedback}
      <article className="table-card" aria-labelledby="price-review">
        <div className="table-toolbar">
          <div>
            <h2 id="price-review">Price changes to review</h2>
            <p className="card-subtitle">
              These changes are large or drop to zero. The current price stays
              until you accept.
            </p>
          </div>
          <div className="row">
            {sources.map(({ label, at }) => (
              <Badge key={label}>
                {label} · updated{" "}
                {formatRelativeTime(at).replace("Just now", "just now")}
              </Badge>
            ))}
          </div>
        </div>
        <div
          className="scroll"
          tabIndex={0}
          role="region"
          aria-label="Price changes table"
        >
          <table>
            <thead>
              <tr>
                <th>Model</th>
                <th>Current (in / out per 1M)</th>
                <th>New (in / out per 1M)</th>
                {canDecide && <th className="cell-actions">Decision</th>}
              </tr>
            </thead>
            <tbody>
              {reviews.map((review) => {
                const { Provider, Model, Current, Proposed } = review;
                return (
                  <tr key={rowKey(review)}>
                    <td>
                      <div className="cell-stack">
                        <span className="cell-mono cell-strong">{Model}</span>
                        <span className="caption">{Provider}</span>
                      </div>
                    </td>
                    <td>
                      <div className="cell-stack">
                        <span className="tabular">{pair(Current)}</span>
                        <Price rates={Current} other={Proposed} />
                      </div>
                    </td>
                    <td>
                      <div className="cell-stack">
                        <span className="tabular">
                          <Badge tone={BadgeTone.Warning}>
                            {pair(Proposed)}
                          </Badge>
                        </span>
                        <Price rates={Proposed} other={Current} />
                      </div>
                    </td>
                    {canDecide && (
                      <td className="cell-actions">
                        <div className="row row-end">
                          <button
                            type="button"
                            className="small"
                            aria-label={`Keep current price of ${Model} from ${Provider}`}
                            disabled={busy !== ""}
                            onClick={() => void decide(review, Decision.Keep)}
                          >
                            Keep current
                          </button>
                          <button
                            type="button"
                            className="primary small"
                            aria-label={`Accept new price of ${Model} from ${Provider}`}
                            disabled={busy !== ""}
                            onClick={() => void decide(review, Decision.Accept)}
                          >
                            Accept
                          </button>
                        </div>
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </article>
    </>
  );
}
