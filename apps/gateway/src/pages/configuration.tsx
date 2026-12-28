// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import { CopyState, useCopyState } from "../clipboard";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDateTime,
  redactSecretStrings,
  redactValue,
  toYamlPreview,
} from "../format";
import { canOperate, execute, friendly, type Values } from "../operations";
import { plural, rich, t } from "../i18n";
import { Badge, EmptyState, RawJsonDetails, pageTabs, SubTabs } from "../ui";
import type { PageContext } from "./types";

/* ==========================================================================
   Configuration Page (Completely Redesigned)
   ========================================================================== */

export function ConfigurationPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [history, setHistory] = useState<Values[] | null>(null);
  const [historyBusy, setHistoryBusy] = useState(false);
  const [historyError, setHistoryError] = useState("");
  // The page data that the revision list was last requested for.
  const historyData = useRef<unknown>(null);
  const historyRequest = useRef(0);
  const { state: copyState, copy } = useCopyState();

  const cfg = redactValue(asRecord(data));
  const health = asRecord(cfg.Health);
  const providersCount = Object.keys(asRecord(cfg.Providers)).length;
  const aliasesCount = Object.keys(asRecord(cfg.Aliases)).length;
  const keyPoliciesCount = Object.keys(asRecord(cfg.Keys)).length;
  const customerPoliciesCount = Object.keys(asRecord(cfg.Customers)).length;

  // The Gateway treats submitted YAML as the whole configuration, so render
  // every key that config.get returned.
  const yamlPreview = toYamlPreview(redactSecretStrings(asRecord(data)));

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "runtime", label: t("config.runtimeAndYaml") },
    { id: "history", label: t("config.revisionsAndRollback") },
    { id: "backups", label: t("config.importAndBackups") },
  ]);

  // A confirmed apply or rollback refreshes the page data, so load the
  // revisions again for new data. Only the latest reply may set the list.
  useEffect(() => {
    if (tab !== "history" || historyData.current === data) return;
    historyData.current = data;
    const request = ++historyRequest.current;
    setHistoryBusy(true);
    setHistoryError("");
    execute(session, "config.history", {})
      .then((res) => {
        if (request !== historyRequest.current) return;
        setHistory(asArray<Values>(res.data));
      })
      .catch((err) => {
        if (request !== historyRequest.current) return;
        // Opening the tab again retries a failed load.
        historyData.current = null;
        setHistoryError(friendly(err));
      })
      .finally(() => {
        if (request === historyRequest.current) setHistoryBusy(false);
      });
  }, [tab, data]);

  const canPreview = canOperate("config.preview", permissions);
  const canRollback = canOperate("config.rollback", permissions);
  const canImport = canOperate("config.import", permissions);
  const canBackup = canOperate("backup.create", permissions);
  const canRestore = canOperate("backup.restore", permissions);

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("config.configuration")}
          </h1>
          <p id="description">
            {t("config.inspectRuntimeSettingsPreviewDeclarative")}
          </p>
        </div>
        <div className="page-primary-action">
          {canBackup && (
            <button
              type="button"
              onClick={() => open({ action: "backup.create" })}
            >
              {t("config.createBackup")}
            </button>
          )}
          {canPreview && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "config.preview" })}
            >
              {t("config.previewYaml")}
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label={t("config.configurationViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "runtime" && (
          <>
            <div className="kpi-grid">
              <article className="surface-card">
                <h2>{t("config.routingAndCache")}</h2>
                <dl className="kv-compact mt-sm">
                  <div className="kv-row">
                    <dt>{t("config.defaultAlias")}</dt>
                    <dd>
                      <Badge mono>
                        {String(cfg.DefaultAlias || t("config.none"))}
                      </Badge>
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.shadowTraffic")}</dt>
                    <dd className="tabular">
                      {Number(cfg.ShadowPercent) > 0 && cfg.ShadowAlias
                        ? `${cfg.ShadowPercent}% → ${String(cfg.ShadowAlias)}`
                        : t("common.disabled")}
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.resultCache")}</dt>
                    <dd>
                      <Badge
                        tone={
                          cfg.StoreResults
                            ? BadgeTone.Success
                            : BadgeTone.Neutral
                        }
                      >
                        {cfg.StoreResults
                          ? t("config.sEnabled", {
                              cacheSeconds: String(cfg.CacheSeconds ?? 0),
                            })
                          : t("common.disabled")}
                      </Badge>
                    </dd>
                  </div>
                </dl>
              </article>

              <article className="surface-card">
                <h2>{t("config.timeoutsAndProbes")}</h2>
                <dl className="kv-compact mt-sm">
                  <div className="kv-row">
                    <dt>{t("config.requestFirstIdle")}</dt>
                    <dd className="tabular">
                      {t("config.sSS", {
                        timeoutSeconds: String(cfg.TimeoutSeconds ?? 0),
                        firstSeconds: String(cfg.FirstSeconds ?? 0),
                        idleSeconds: String(cfg.IdleSeconds ?? 0),
                      })}
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.healthThreshold")}</dt>
                    <dd className="tabular">
                      {t("config.failRecover", {
                        failures: String(health.Failures ?? 0),
                        recoveries: String(health.Recoveries ?? 0),
                      })}
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.keyCooldown")}</dt>
                    {/* config.get returns this duration in nanoseconds. */}
                    <dd className="tabular">
                      {t("config.s", {
                        value: Number(health.KeyCooldown ?? 0) / 1e9,
                      })}
                    </dd>
                  </div>
                </dl>
              </article>

              <article className="surface-card">
                <div className="card-header-compact">
                  <h2>{t("config.workspaceInventory")}</h2>
                  <button
                    type="button"
                    className="text-link"
                    onClick={() => setTab("history")}
                  >
                    {t("config.viewHistory")}
                  </button>
                </div>
                <div className="pill-list mt-md">
                  <Badge>{plural("config.providers", providersCount)}</Badge>
                  <Badge>{plural("config.aliases", aliasesCount)}</Badge>
                  <Badge>
                    {plural("config.keyPolicies", keyPoliciesCount)}
                  </Badge>
                  <Badge>
                    {plural("config.customerPolicies", customerPoliciesCount)}
                  </Badge>
                </div>
              </article>
            </div>

            <article className="surface-card">
              <div className="card-header">
                <div>
                  <h2>{t("config.declarativeWorkspaceYaml")}</h2>
                  <p className="card-subtitle">
                    {t("config.useSecretReferencesForCredentials")}
                  </p>
                </div>
                <div className="row">
                  <button
                    type="button"
                    className="small"
                    onClick={() => copy(yamlPreview)}
                  >
                    {copyState === CopyState.Copied
                      ? t("common.copied")
                      : t("config.copyYaml")}
                  </button>
                  {canPreview && (
                    <button
                      type="button"
                      className="primary small"
                      onClick={() =>
                        open({
                          action: "config.preview",
                          initial: { YAML: yamlPreview },
                        })
                      }
                    >
                      {t("config.previewChanges")}
                    </button>
                  )}
                </div>
              </div>
              {copyState === CopyState.Failed && (
                <p className="notice" role="alert">
                  {t("config.couldNotCopyAutomaticallySelect")}
                </p>
              )}
              <pre className="code-block">{yamlPreview}</pre>
              <p className="caption mt-md">
                {rich("config.applyPermissions", {
                  manage: <code>manage</code>,
                  manageKeys: <code>manage_keys</code>,
                })}
              </p>
              <RawJsonDetails
                value={cfg}
                summary={t("config.fullWorkspaceJson")}
              />
            </article>
          </>
        )}

        {tab === "history" && (
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>{t("config.revisionHistory")}</h2>
                <p className="card-subtitle">
                  {t("config.previewAnyPreviousRevisionBefore")}
                </p>
              </div>
              {canRollback && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "config.rollback" })}
                >
                  {t("config.previewRollbackByVersion")}
                </button>
              )}
            </div>
            {historyError && (
              <p className="notice" role="alert">
                {historyError}
              </p>
            )}
            {historyBusy && !history ? (
              <p className="caption" role="status">
                {t("config.loadingRevisionHistory")}
              </p>
            ) : history && history.length > 0 ? (
              <div className="scroll" tabIndex={0}>
                <table>
                  <thead>
                    <tr>
                      <th>{t("config.version")}</th>
                      <th>{t("config.appliedAt")}</th>
                      <th>{t("common.actor")}</th>
                      <th className="cell-actions">{t("common.actions")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {history.map((rev, idx) => {
                      const ver = String(rev.Version ?? idx);
                      return (
                        <tr key={ver}>
                          <td className="cell-mono cell-strong">
                            {t("config.v", { ver })}
                          </td>
                          <td className="tabular">
                            {formatDateTime(rev.At ?? rev.AppliedAt)}
                          </td>
                          <td className="cell-mono">
                            {String(rev.Actor ?? "—")}
                          </td>
                          <td className="cell-actions">
                            {canRollback && (
                              <button
                                type="button"
                                className="link"
                                onClick={() =>
                                  open({
                                    action: "config.rollback",
                                    initial: { Version: ver },
                                  })
                                }
                              >
                                {t("config.previewRollback")}
                              </button>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : (
              // Only a successful load can report that no revisions exist.
              history &&
              !historyError && (
                <EmptyState
                  title={t("config.noRevisionsRecordedYet")}
                  description={t("config.previewAndApplyAYaml")}
                />
              )
            )}
          </article>
        )}

        {tab === "backups" && (
          <div className="split-2">
            <article className="surface-card">
              <h2>{t("config.importFromLitellm")}</h2>
              <p className="card-subtitle">
                {t("config.removeEmbeddedSecretsFirstReview")}
              </p>
              <div className="mt-md">
                {canImport ? (
                  <button
                    type="button"
                    className="primary"
                    onClick={() => open({ action: "config.import" })}
                  >
                    {t("config.inspectLitellmImport")}
                  </button>
                ) : (
                  <p className="caption">
                    {rich("config.importPermission", {
                      manage: <code>manage</code>,
                    })}
                  </p>
                )}
              </div>
            </article>

            <article className="surface-card">
              <h2>{t("config.encryptedBackupAndRestore")}</h2>
              <p className="card-subtitle">
                {rich("config.backupDescription", {
                  manage: <code>manage</code>,
                  manageKeys: <code>manage_keys</code>,
                })}
              </p>
              <div className="row mt-md">
                {canBackup && (
                  <button
                    type="button"
                    onClick={() => open({ action: "backup.create" })}
                  >
                    {t("config.createBackup")}
                  </button>
                )}
                {canRestore && (
                  <button
                    type="button"
                    className="primary"
                    onClick={() => open({ action: "backup.restore" })}
                  >
                    {t("config.previewRestore")}
                  </button>
                )}
              </div>
            </article>
          </div>
        )}
      </SubTabs>
    </>
  );
}
