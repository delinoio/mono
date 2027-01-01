// SPDX-License-Identifier: Apache-2.0
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatCompactTokens,
  formatPerMillionUSD,
} from "../format";
import { attemptOrder, candidateWeight } from "../alias-route-order";
import { canOperate, execute, friendly, type Values } from "../operations";
import { plural, t } from "../i18n";
import { ResultContent } from "../result";
import {
  Badge,
  EmptyState,
  RawJsonDetails,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
import type { PageContext } from "./types";

/**
 * The text of an alias strategy badge: the stored strategy, the default
 * priority failover for an alias without one, or the local-only state that
 * replaces the badge.
 */
function strategyLabel(row: Values): string {
  if (row.LocalOnly) return t("aliases.localOnly");
  return row.Strategy ? String(row.Strategy) : t("aliases.priorityFailover");
}

/* ==========================================================================
   Aliases Page (Redesigned)
   ========================================================================== */

export function AliasesPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  initialOptions,
  open,
}: PageContext) {
  const aliasNamePrefix = useId();
  const previewHeadingId = useId();
  const [filter, setFilter] = useState("");

  // Inline simulator & estimator state
  const sampleInput = t("aliases.sampleInput");
  const [simKey, setSimKey] = useState(initialOptions?.keyId ?? "");
  const [simModel, setSimModel] = useState(initialOptions?.alias ?? "");
  const [simTask, setSimTask] = useState("");
  const [simMaxTokens, setSimMaxTokens] = useState("");
  // An untouched input follows the selected language. Once the operator edits
  // it, the draft stays as entered across language changes.
  const [simDraft, setSimDraft] = useState<string | null>(null);
  const simText = simDraft ?? sampleInput;
  const [simPending, setSimPending] = useState<"simulate" | "estimate" | null>(
    null,
  );
  const [simError, setSimError] = useState("");
  const [simResult, setSimResult] = useState<{
    method: "simulate" | "estimate";
    data: unknown;
    id?: string;
  } | null>(null);
  // The decision belongs to the key, alias, task, output token cap and input of
  // its request. Each edit of them starts a new generation, so a reply of an
  // earlier one is dropped.
  const simGeneration = useRef(0);
  const shownSample = useRef(sampleInput);
  const previewRef = useRef<HTMLElement>(null);

  // Disabling the submitted action drops keyboard focus to the document body
  // in a browser. Move focus to the decision preview so the pending state and
  // the completed outcome reach assistive technology from the simulator panel.
  useLayoutEffect(() => {
    if (!simPending) return;
    previewRef.current?.focus({ preventScroll: true });
  }, [simPending]);

  useEffect(() => {
    if (shownSample.current === sampleInput) return;
    shownSample.current = sampleInput;
    if (simDraft !== null) return;
    // The untouched input of an earlier request is now another text.
    simGeneration.current += 1;
    setSimResult(null);
  }, [sampleInput, simDraft]);

  function editSimulator(change: () => void) {
    simGeneration.current += 1;
    setSimResult(null);
    setSimError("");
    change();
  }

  const rows = asArray<Values>(data);
  const canManage = canOperate("alias.set", permissions);
  const canUse = canOperate("simulate", permissions);

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    if (!query) return true;
    const routeText = asArray<Values>(row.Routes)
      .map(
        (r) => `${r.Provider || r.Pool || ""} ${r.Model ?? ""} ${r.Key ?? ""}`,
      )
      .join(" ");
    return `${row.Name ?? ""} ${strategyLabel(row)} ${routeText}`
      .toLowerCase()
      .includes(query);
  });

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "aliases", label: t("aliases.aliases", { count: rows.length }) },
    ...(canUse
      ? [
          {
            id: "simulator" as const,
            label: t("aliases.simulatorAndCostEstimator"),
          },
        ]
      : []),
  ]);

  async function runSimulator(method: "simulate" | "estimate") {
    // An earlier decision never stays beside a request that failed or did not
    // start.
    setSimResult(null);
    if (!simKey.trim() || !simModel.trim() || !simText.trim()) {
      setSimError(t("aliases.enterAVirtualKeyId"));
      return;
    }
    let maxTokens: number | undefined;
    if (simMaxTokens.trim()) {
      const value = Number(simMaxTokens.trim());
      if (!Number.isSafeInteger(value) || value < 0) {
        setSimError(
          t("form.enterAWholeNumberFor", {
            label: t("field.outputTokenCap"),
          }),
        );
        return;
      }
      maxTokens = value;
    }
    const input: Values = {
      Key: simKey.trim(),
      Model: simModel.trim(),
      Text: simText,
    };
    if (simTask.trim()) input.Task = simTask.trim();
    if (maxTokens !== undefined) input.MaxTokens = maxTokens;
    const generation = ++simGeneration.current;
    setSimPending(method);
    setSimError("");
    try {
      const res = await execute(session, method, input);
      if (generation === simGeneration.current)
        setSimResult({ method, data: res.data, id: res.id });
    } catch (error) {
      if (generation === simGeneration.current) setSimError(friendly(error));
    } finally {
      setSimPending(null);
    }
  }

  const simStatus = simPending
    ? t(simPending === "estimate" ? "aliases.estimating" : "aliases.running")
    : simResult
      ? String(asRecord(simResult.data).Denial ?? "") === "no_eligible_route"
        ? t("aliases.noEligibleRoute")
        : simResult.method === "estimate"
          ? t("aliases.costEstimateReady")
          : t("aliases.routingDecisionReady")
      : "";

  function openEditAlias(row: Values) {
    open({
      action: "alias.set",
      initial: { Name: String(row.Name ?? ""), Alias: JSON.stringify(row) },
    });
  }

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("aliases.aliasesValue")}
          </h1>
          <p id="description">{t("aliases.mapClientModelNamesTo")}</p>
        </div>
        {canManage && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "alias.set" })}
            >
              {t("common.bindAlias")}
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label={t("aliases.aliasesViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "aliases" ? (
          rows.length === 0 ? (
            <EmptyState
              title={t("common.noRecordsYet")}
              description={
                canManage
                  ? t("aliases.selectBindAliasAboveTo")
                  : t("aliases.refreshAfterAWorkspaceAdministrator")
              }
            />
          ) : (
            <>
              <div className="toolbar-strip">
                <SearchInput
                  id="filter-aliases"
                  label={t("aliases.filterAliases")}
                  placeholder={t("aliases.filterAliasesPlaceholder")}
                  value={filter}
                  onChange={setFilter}
                />
                <Badge>{plural("aliases.aliasesCount", matches.length)}</Badge>
              </div>

              <div className="section-stack">
                {matches.map((row) => {
                  const name = String(row.Name ?? "");
                  const routes = asArray<Values>(row.Routes);
                  const strategy = strategyLabel(row);
                  const localOnly = Boolean(row.LocalOnly);
                  const headingId = `${aliasNamePrefix}-${encodeURIComponent(name)}`;

                  return (
                    <article
                      className="entity-card"
                      key={name}
                      aria-labelledby={headingId}
                    >
                      <div className="entity-card-head">
                        <div className="row">
                          <h2 id={headingId} className="entity-name mono">
                            {name}
                          </h2>
                          {localOnly ? (
                            <Badge tone={BadgeTone.Success}>{strategy}</Badge>
                          ) : (
                            <Badge tone={BadgeTone.Accent}>{strategy}</Badge>
                          )}
                          <Badge>
                            {plural("aliases.routesCount", routes.length)}
                          </Badge>
                        </div>
                        <div className="row">
                          {canUse && (
                            <>
                              <button
                                type="button"
                                className="small"
                                aria-label={t("aliases.simulateAlias", {
                                  name,
                                })}
                                onClick={() => {
                                  editSimulator(() => setSimModel(name));
                                  setTab("simulator");
                                }}
                              >
                                {t("aliases.simulate")}
                              </button>
                              <button
                                type="button"
                                className="small"
                                aria-label={t("aliases.estimateAlias", {
                                  name,
                                })}
                                onClick={() =>
                                  open({
                                    action: "estimate",
                                    initial: { Model: name },
                                  })
                                }
                              >
                                {t("aliases.estimate")}
                              </button>
                            </>
                          )}
                          {canManage && (
                            <button
                              type="button"
                              className="small"
                              aria-label={t("aliases.editAlias", { name })}
                              onClick={() => openEditAlias(row)}
                            >
                              {t("common.edit")}
                            </button>
                          )}
                          <button
                            type="button"
                            className="small"
                            aria-label={t("aliases.inspect", { name })}
                            onClick={() => open({ row, page: "Aliases" })}
                          >
                            {t("common.inspect")}
                          </button>
                          {canOperate("alias.delete", permissions) && (
                            <button
                              type="button"
                              className="danger-subtle small"
                              aria-label={t("aliases.deleteAlias", { name })}
                              onClick={() =>
                                open({
                                  action: "alias.delete",
                                  initial: { Name: name },
                                })
                              }
                            >
                              {t("aliases.delete")}
                            </button>
                          )}
                        </div>
                      </div>

                      <div
                        className="route-chain"
                        role="list"
                        aria-label={t("aliases.routesFor", { name })}
                      >
                        {attemptOrder(routes).map((route, idx) => {
                          const candidate = candidateWeight(route, routes);
                          const weight =
                            candidate !== null
                              ? t("aliases.weight", { weight: candidate })
                              : idx === 0
                                ? t("common.n1Primary")
                                : t("aliases.fallback", { number: idx + 1 });
                          const meta = [
                            route.Pool
                              ? t("aliases.accountPool")
                              : route.Key
                                ? t("aliases.key", { key: String(route.Key) })
                                : t("aliases.noUpstreamKey"),
                            route.Context
                              ? t("aliases.ctx", {
                                  context: formatCompactTokens(route.Context),
                                })
                              : null,
                            route.Free
                              ? t("aliases.free")
                              : route.InputUSD || route.OutputUSD
                                ? t("aliases.per1m", {
                                    inputUSD: formatPerMillionUSD(
                                      route.InputUSD,
                                    ),
                                    outputUSD: formatPerMillionUSD(
                                      route.OutputUSD,
                                    ),
                                  })
                                : null,
                          ].filter(Boolean);

                          return (
                            <div
                              className="route-step-wrap"
                              key={idx}
                              role="listitem"
                            >
                              {idx > 0 && (
                                <span
                                  className="route-arrow"
                                  aria-hidden="true"
                                >
                                  →
                                </span>
                              )}
                              <div className="route-step-box">
                                <Badge
                                  tone={
                                    candidate === null && idx === 0
                                      ? BadgeTone.Accent
                                      : BadgeTone.Neutral
                                  }
                                >
                                  {weight}
                                </Badge>
                                <div className="cell-stack">
                                  <span className="cell-strong cell-mono">
                                    {String(route.Provider || route.Pool || "")}{" "}
                                    / {String(route.Model ?? "")}
                                  </span>
                                  <span className="caption">
                                    {meta.join(" · ")}
                                  </span>
                                </div>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    </article>
                  );
                })}
              </div>
            </>
          )
        ) : (
          <div className="split-2">
            <article className="surface-card">
              <h2>{t("aliases.simulateRoutingAndEstimateCost")}</h2>
              <p className="card-subtitle">
                {t("aliases.inspectRouteSelectionAndEstimated")}
              </p>
              <div className="section-stack mt-md">
                <label>
                  <span>{t("aliases.virtualKeyId")}</span>
                  <input
                    spellCheck={false}
                    placeholder="vk_019b…"
                    value={simKey}
                    onChange={(e) =>
                      editSimulator(() => setSimKey(e.target.value))
                    }
                  />
                </label>
                <label>
                  <span>{t("aliases.modelAlias")}</span>
                  <input
                    list="alias-options"
                    spellCheck={false}
                    placeholder="coding-primary"
                    value={simModel}
                    onChange={(e) =>
                      editSimulator(() => setSimModel(e.target.value))
                    }
                  />
                  <datalist id="alias-options">
                    {rows.map((r) => (
                      <option key={String(r.Name)} value={String(r.Name)} />
                    ))}
                  </datalist>
                </label>
                <label>
                  <span>{t("common.input")}</span>
                  <textarea
                    value={simText}
                    onChange={(e) =>
                      editSimulator(() => setSimDraft(e.target.value))
                    }
                  />
                </label>
                <label>
                  <span>{t("field.task")}</span>
                  <input
                    spellCheck={false}
                    value={simTask}
                    onChange={(e) =>
                      editSimulator(() => setSimTask(e.target.value))
                    }
                  />
                </label>
                <label>
                  <span>{t("field.outputTokenCap")}</span>
                  <input
                    type="number"
                    min={0}
                    step={1}
                    inputMode="numeric"
                    value={simMaxTokens}
                    onChange={(e) =>
                      editSimulator(() => setSimMaxTokens(e.target.value))
                    }
                  />
                </label>
                {simError && (
                  <p className="notice" role="alert">
                    {simError}
                  </p>
                )}
                <div className="row">
                  <button
                    type="button"
                    className="primary"
                    disabled={simPending !== null}
                    onClick={() => void runSimulator("simulate")}
                  >
                    {simPending === "simulate"
                      ? t("aliases.running")
                      : t("aliases.simulateRouting")}
                  </button>
                  <button
                    type="button"
                    className="secondary"
                    disabled={simPending !== null}
                    onClick={() => void runSimulator("estimate")}
                  >
                    {simPending === "estimate"
                      ? t("aliases.estimating")
                      : t("common.estimateCost")}
                  </button>
                </div>
              </div>
            </article>

            {/* The status region stays outside the busy preview article so
                assistive technologies do not defer pending updates. */}
            <p className="visually-hidden" role="status">
              {simStatus}
            </p>
            <article
              ref={previewRef}
              className="surface-card"
              aria-labelledby={previewHeadingId}
              aria-busy={simPending !== null}
              tabIndex={-1}
            >
              <div className="card-header">
                <h2 id={previewHeadingId}>{t("aliases.decisionPreview")}</h2>
                {simResult?.id && (
                  <Badge mono>
                    {t("aliases.requestId", { id: simResult.id })}
                  </Badge>
                )}
              </div>
              {simPending ? (
                <EmptyState
                  title={t(
                    simPending === "estimate"
                      ? "aliases.estimating"
                      : "aliases.running",
                  )}
                  description={t("aliases.waitingForTheResult")}
                />
              ) : simResult ? (
                <ResultContent
                  method={simResult.method}
                  data={simResult.data}
                  oneTime={false}
                />
              ) : (
                <EmptyState
                  title={t("aliases.readyToSimulate")}
                  description={t("aliases.chooseAVirtualKeyAnd")}
                />
              )}
              {simResult && <RawJsonDetails value={simResult.data} />}
            </article>
          </div>
        )}
      </SubTabs>
    </>
  );
}
