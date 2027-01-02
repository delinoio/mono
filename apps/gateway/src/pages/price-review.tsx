// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  asArray,
  BadgeTone,
  exactPerMillion,
  formatExactUSD,
  formatNumber,
  formatPerMillionUSD,
  formatRelativeTime,
} from "../format";
import { t } from "../i18n";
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

interface PendingDecision {
  Provider: string;
  Model: string;
  Proposal: string;
  choice: Decision;
}

const PriceReviewDecisions = createContext<{
  pending: ReadonlyMap<string, PendingDecision>;
  setPending: (
    workspace: string,
    decision: PendingDecision | undefined,
  ) => void;
} | null>(null);

/** Keeps pending decisions across navigation within the signed-in console. */
export function PriceReviewDecisionProvider({
  children,
}: {
  children: ReactNode;
}) {
  const [pending, setPendingDecisions] = useState<
    ReadonlyMap<string, PendingDecision>
  >(() => new Map());

  function setPending(
    workspace: string,
    decision: PendingDecision | undefined,
  ) {
    setPendingDecisions((current) => {
      const next = new Map(current);
      if (decision) next.set(workspace, decision);
      else next.delete(workspace);
      return next;
    });
  }

  return (
    <PriceReviewDecisions value={{ pending, setPending }}>
      {children}
    </PriceReviewDecisions>
  );
}

function pair({ InputUSD, OutputUSD }: CacheRates) {
  return `${formatPerMillionUSD(InputUSD)} / ${formatPerMillionUSD(OutputUSD)}`;
}

function comparableRate(rate = "") {
  const amount = exactPerMillion(rate);
  return amount ? `${amount.whole}.${amount.fraction}` : rate;
}

function exactPrice(amount: string) {
  const match = /^(\d+)\.(\d*)$/.exec(amount);
  return match ? formatExactUSD(match[1], match[2]) : amount || "—";
}

/** The rates beyond input and output, one line for each. */
function furtherRates(rates: Rates) {
  const lines = new Map<string, string[]>();
  function cache(label: string, item: CacheRates) {
    if (item.CachedUSD)
      lines.set(label + t("priceReview.cached"), [
        comparableRate(item.CachedUSD),
      ]);
    if (item.CacheWriteUSD)
      lines.set(label + t("priceReview.cacheWrite"), [
        comparableRate(item.CacheWriteUSD),
      ]);
  }
  cache("", rates);
  for (const tier of rates.Tiers ?? []) {
    const label = t("priceReview.tier", {
      tokens: formatNumber(tier.AboveInput),
    });
    lines.set(label, [
      comparableRate(tier.InputUSD),
      comparableRate(tier.OutputUSD),
    ]);
    cache(`${label} · `, tier);
  }
  return lines;
}

/** Shows only the further rates that the proposal changes. */
function changedRates(rates: Rates, other: Rates) {
  const mine = furtherRates(rates);
  const theirs = furtherRates(other);
  return [...new Set([...mine.keys(), ...theirs.keys()])].flatMap((label) => {
    const current = mine.get(label);
    const proposed = theirs.get(label);
    if (
      current &&
      proposed &&
      current.every((amount, index) => amount === proposed[index])
    )
      return [];
    return `${label}: ${current?.map(exactPrice).join(" / ") ?? "—"}`;
  });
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

/** Identifies the same proposal even after a reload replaces its row. */
function sameProposal(
  left: Pick<PriceReview, "Provider" | "Model" | "Proposal">,
  right: Pick<PriceReview, "Provider" | "Model" | "Proposal">,
) {
  return (
    left.Provider === right.Provider &&
    left.Model === right.Model &&
    left.Proposal === right.Proposal
  );
}

interface DecisionProblem {
  error: unknown;
  Provider: string;
  Model: string;
  /** The proposal, or undefined when the notice belongs to the row. */
  Proposal: string | undefined;
}

interface DecisionOutcome {
  choice: Decision;
  model: string;
  provider: string;
}

function describesProposal(problem: DecisionProblem, review: PriceReview) {
  return (
    problem.Provider === review.Provider &&
    problem.Model === review.Model &&
    (problem.Proposal === undefined || problem.Proposal === review.Proposal)
  );
}

function sourceLabel(source: PriceSource) {
  return source === PriceSource.Provider
    ? t("priceReview.sourceProvider")
    : source;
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
  const [lastLoad, setLastLoad] = useState<{
    data: unknown;
    revision: number;
  }>();
  const [problem, setProblem] = useState<DecisionProblem>();
  const [loadProblem, setLoadProblem] = useState<{ error: unknown }>();
  const [outcome, setOutcome] = useState<DecisionOutcome>();
  const decisions = useContext(PriceReviewDecisions);
  if (!decisions) throw new Error("Price reviews need a decision provider");
  const { pending, setPending } = decisions;
  const workspace = session.Workspace ?? "";
  const pendingDecision = pending.get(workspace);
  const deciding = pendingDecision !== undefined;
  const canDecide = canOperate("model.resolve", permissions);
  const loadingReviews =
    lastLoad?.revision !== revision || lastLoad.data !== data;
  const checkingReviews =
    supports("model.review") && loadingReviews && !deciding;
  const decisionAlert = useRef<HTMLParagraphElement>(null);
  // A decision error can be far below the page's viewport. Bring its notice
  // into view once per error, including after a replacement reload puts the
  // affected row back, without taking focus from the chosen decision button.
  const shownProblem = useRef<DecisionProblem>(undefined);
  useLayoutEffect(() => {
    if (!problem) return;
    const target = decisionAlert.current;
    if (!target || shownProblem.current === problem) return;
    shownProblem.current = problem;
    target.scrollIntoView?.({ block: "nearest" });
  }, [problem, reviews]);

  useEffect(() => {
    // A list started before a decision finishes can still contain its proposal.
    if (!supports("model.review") || !loadingReviews || deciding) return;
    const controller = new AbortController();
    execute(session, "model.review", {}, controller.signal).then(
      (result) => {
        if (controller.signal.aborted) return;
        const current = asArray<PriceReview>(result.data);
        setLoadProblem(undefined);
        setReviews(current);
        setProblem((existing) =>
          existing && current.some((item) => describesProposal(existing, item))
            ? existing
            : undefined,
        );
        setLastLoad({ data, revision });
      },
      (error) => {
        if (controller.signal.aborted) return;
        setLoadProblem({ error });
        setLastLoad({ data, revision });
      },
    );
    return () => controller.abort();
  }, [data, revision, loadingReviews, deciding]);

  async function decide(review: PriceReview, choice: Decision) {
    if (deciding || loadingReviews) return;
    setPending(workspace, {
      Provider: review.Provider,
      Model: review.Model,
      Proposal: review.Proposal,
      choice,
    });
    setProblem(undefined);
    setOutcome(undefined);
    try {
      await execute(session, "model.resolve", {
        Provider: review.Provider,
        ID: review.Model,
        Proposal: review.Proposal,
        Decision: choice,
      });
      setReviews((current) =>
        current.filter((item) => !sameProposal(item, review)),
      );
      setOutcome({ choice, model: review.Model, provider: review.Provider });
      refresh();
    } catch (error) {
      const replaced =
        error instanceof ManagementError && error.code === "already_exists";
      setProblem({
        error,
        Provider: review.Provider,
        Model: review.Model,
        // A replacement notice explains the new proposal for the same row.
        Proposal: replaced ? undefined : review.Proposal,
      });
      if (
        replaced ||
        (error instanceof ManagementError &&
          error.code === "invalid_argument" &&
          error.field === "/ID")
      ) {
        setReviews((current) =>
          current.filter((item) => !sameProposal(item, review)),
        );
        setRevision((n) => n + 1);
      }
    } finally {
      setPending(workspace, undefined);
    }
  }

  const feedback = (
    <>
      {checkingReviews && (
        <p className="notice notice-info" role="status">
          {t("priceReview.checkingForPriceChanges")}
        </p>
      )}
      {loadProblem && (
        <p className="notice" role="alert">
          {t("priceReview.loadFailed", { reason: friendly(loadProblem.error) })}
        </p>
      )}
      <p className="notice notice-info" role="status" hidden={!pendingDecision}>
        {pendingDecision &&
          t(
            pendingDecision.choice === Decision.Accept
              ? "priceReview.acceptingNewPriceOfFrom"
              : "priceReview.keepingCurrentPriceOfFrom",
            {
              model: pendingDecision.Model,
              provider: pendingDecision.Provider,
            },
          )}
      </p>
      <p className="notice notice-info" role="status" hidden={!outcome}>
        {outcome &&
          t(
            outcome.choice === Decision.Accept
              ? "priceReview.theNewPriceOfIs"
              : "priceReview.keepsItsCurrentPrice",
            { model: outcome.model, provider: outcome.provider },
          )}
      </p>
    </>
  );
  if (reviews.length === 0) return feedback;

  const sources = [...new Set(reviews.map((review) => review.Source))].map(
    (source) => ({
      label: sourceLabel(source),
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
            <h2 id="price-review">{t("priceReview.priceChangesToReview")}</h2>
            <p className="card-subtitle">
              {t("priceReview.theseChangesAreLargeOr")}
            </p>
          </div>
          <div className="row">
            {sources.map(({ label, at }) => (
              <Badge key={label}>
                {t("priceReview.sourceUpdated", {
                  source: label,
                  time: formatRelativeTime(at, true),
                })}
              </Badge>
            ))}
          </div>
        </div>
        <div
          className="scroll"
          tabIndex={0}
          role="region"
          aria-label={t("priceReview.priceChangesTable")}
          aria-busy={deciding}
        >
          <table>
            <thead>
              <tr>
                <th>{t("common.model")}</th>
                <th>{t("priceReview.currentInOutPer1m")}</th>
                <th>{t("priceReview.newInOutPer1m")}</th>
                {canDecide && (
                  <th className="cell-actions">{t("priceReview.decision")}</th>
                )}
              </tr>
            </thead>
            <tbody>
              {reviews.map((review) => {
                const { Provider, Model, Current, Proposed } = review;
                const error =
                  problem && describesProposal(problem, review)
                    ? problem
                    : undefined;
                const errorNotice = error && (
                  <p
                    ref={decisionAlert}
                    className="notice price-review-decision-error"
                    role="alert"
                    tabIndex={-1}
                  >
                    {friendly(error.error)}
                  </p>
                );
                const rowPending =
                  pendingDecision !== undefined &&
                  sameProposal(pendingDecision, review);
                const accepting =
                  rowPending && pendingDecision.choice === Decision.Accept;
                const keeping =
                  rowPending && pendingDecision.choice === Decision.Keep;
                const locked = deciding || loadingReviews;
                return (
                  <tr key={rowKey(review)} aria-busy={rowPending || undefined}>
                    <td>
                      <div className="cell-stack">
                        <span className="cell-mono cell-strong">{Model}</span>
                        <span className="caption">{Provider}</span>
                        <Badge>{sourceLabel(review.Source)}</Badge>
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
                        {!canDecide && errorNotice}
                      </div>
                    </td>
                    {canDecide && (
                      <td className="cell-actions">
                        <div className="row row-end">
                          <button
                            type="button"
                            className="small"
                            aria-label={t(
                              keeping
                                ? "priceReview.keepingCurrentPriceOfFrom"
                                : "priceReview.keepCurrentPriceOfFrom",
                              { model: Model, provider: Provider },
                            )}
                            disabled={!keeping && locked}
                            aria-disabled={keeping || undefined}
                            aria-busy={keeping || undefined}
                            onClick={() => void decide(review, Decision.Keep)}
                          >
                            {keeping
                              ? t("priceReview.keeping")
                              : t("priceReview.keepCurrent")}
                          </button>
                          <button
                            type="button"
                            className="primary small"
                            aria-label={t(
                              accepting
                                ? "priceReview.acceptingNewPriceOfFrom"
                                : "priceReview.acceptNewPriceOfFrom",
                              { model: Model, provider: Provider },
                            )}
                            disabled={!accepting && locked}
                            aria-disabled={accepting || undefined}
                            aria-busy={accepting || undefined}
                            onClick={() => void decide(review, Decision.Accept)}
                          >
                            {accepting
                              ? t("priceReview.accepting")
                              : t("priceReview.accept")}
                          </button>
                        </div>
                        {errorNotice}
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
