// SPDX-License-Identifier: Apache-2.0
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { Progress } from "delino-ui/progress";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { useEffect, useState } from "react";
import { useI18n, type MessageKey } from "./i18n.ts";
import { native } from "./ipc.ts";
import type {
  DeviceStatus,
  Limits,
  SetupError,
  SetupStep,
  useOnboarding,
} from "./onboarding/index.ts";
import { minimum } from "./onboarding/types.ts";
import {
  Confirm,
  External,
  Failure,
  Icon,
  IconName,
  StepperInput,
} from "./shared.tsx";

type Controller = ReturnType<typeof useOnboarding>;

const reasons: Record<SetupError, MessageKey> = {
  permission_denied: "setup.permission",
  install_canceled: "setup.permission",
  install_failed: "setup.installFailed",
  enrollment_failed: "setup.enrollFailed",
  image_failed: "setup.imageFailed",
  impact_changed: "setup.changed",
  unavailable: "common.failed",
  limits: "setup.limitError",
  test_failed: "setup.testFailed",
  unauthenticated: "auth.expired",
  configuration: "setup.config",
  paused: "setup.paused",
};

const stepperStages: Array<{ label: MessageKey; steps: SetupStep[] }> = [
  { label: "setup.workspace", steps: ["idle", "checking", "organization"] },
  { label: "setup.billing", steps: ["billing"] },
  {
    label: "setup.settings",
    steps: ["installing", "enrolling", "image", "limits"],
  },
  { label: "setup.testing", steps: ["testing"] },
  { label: "setup.connecting", steps: ["connecting", "vendor"] },
];

function stageIndex(step: SetupStep): number {
  const index = stepperStages.findIndex((stage) => stage.steps.includes(step));
  if (step === "ready") return stepperStages.length;
  return index;
}

function Inventory({ device }: { device: DeviceStatus }) {
  const { t, lang } = useI18n();
  return (
    <StatGrid className="lino-stat-grid lino-stat-grid-3">
      <StatCard
        label={t("setup.sandboxes")}
        value={device.sandboxes.toLocaleString(lang)}
        tone={device.sandboxes > 0 ? StatTone.Accent : StatTone.Default}
        detail={
          device.sandboxIds.length > 0 ? (
            <div className="lino-id-list">
              {device.sandboxIds.map((id) => (
                <code className="lino-mono-tag" key={id}>
                  {id}
                </code>
              ))}
            </div>
          ) : undefined
        }
      />
      <StatCard
        label={t("setup.snapshots")}
        value={device.snapshots.toLocaleString(lang)}
      />
      <StatCard
        label={t("setup.images")}
        value={device.images.toLocaleString(lang)}
        badge={
          device.linuxReady ? (
            <Badge variant={BadgeVariant.Success}>{t("setup.ready")}</Badge>
          ) : undefined
        }
      />
    </StatGrid>
  );
}

function ResourceFields({
  limits,
  disabled,
}: {
  limits: Limits;
  disabled?: boolean;
}) {
  const { t } = useI18n();
  return (
    <div className="lino-columns">
      <StepperInput
        label={t("setup.cpu")}
        name="vcpuCount"
        min={minimum.vcpuCount}
        defaultValue={limits.vcpuCount}
        disabled={disabled}
      />
      <StepperInput
        label={t("setup.ram")}
        name="memoryMib"
        min={minimum.memoryMib}
        nudgeStep={512}
        defaultValue={limits.memoryMib}
        disabled={disabled}
      />
      <StepperInput
        label={t("setup.disk")}
        name="diskGib"
        min={minimum.diskGib}
        nudgeStep={4}
        defaultValue={limits.diskGib}
        disabled={disabled}
      />
    </div>
  );
}

function readLimits(form: HTMLFormElement): Limits {
  const data = new FormData(form);
  return {
    vcpuCount: Number(data.get("vcpuCount")),
    memoryMib: Number(data.get("memoryMib")),
    diskGib: Number(data.get("diskGib")),
  };
}

export function Computer({
  setup,
  chat,
}: {
  setup: Controller;
  chat: () => void;
}) {
  const { t } = useI18n();
  const {
    step,
    busy,
    mode,
    device,
    limits,
    organizations,
    billingAccounts,
    organizationId,
    runnerOrganizationId,
    error,
  } = setup.state;
  const [uninstall, setUninstall] = useState(false);
  const [failed, setFailed] = useState(false);
  const [change, setChange] = useState(false);
  useEffect(() => {
    if (step !== "removal") return;
    const cancel = (e: KeyboardEvent) => {
      if (e.key === "Escape") setup.cancelRemoval();
    };
    window.addEventListener("keydown", cancel);
    return () => window.removeEventListener("keydown", cancel);
  }, [step, setup]);

  const managed =
    mode !== "chat" &&
    !!device?.deviceId &&
    !!organizationId &&
    device.organizationId === organizationId;
  const ready = step === "ready";
  const status: MessageKey =
    ready && device && managed
      ? !device.connected
        ? "setup.offline"
        : device.newWorkPaused
          ? "setup.paused"
          : device.sandboxes
            ? "setup.running"
            : "setup.ready"
      : `setup.${step}`;
  const statusBadgeVariant: BadgeVariant =
    status === "setup.ready" || status === "setup.running"
      ? BadgeVariant.Success
      : status === "setup.paused" ||
          status === "setup.organization" ||
          status === "setup.billing" ||
          status === "setup.vendor"
        ? BadgeVariant.Warning
        : status === "setup.offline" ||
            status === "setup.error" ||
            status === "setup.conflict" ||
            status === "setup.unsupported"
          ? BadgeVariant.DangerSubtle
          : BadgeVariant.AccentSubtle;
  const workspace = organizations.find((o) => o.id === organizationId);
  const activeStage = stageIndex(step);

  if (step === "removal" && device)
    return (
      <section className="lino-page">
        <Card className="lino-section-card">
          <h2>{t("setup.removal")}</h2>
          <Banner variant={BannerVariant.Danger}>{t("setup.impact")}</Banner>
          <Inventory device={device} />
          <fieldset className="lino-card-footer" disabled={busy}>
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              autoFocus
              onClick={setup.cancelRemoval}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              variant={ButtonVariant.Danger}
              onClick={setup.confirmRemoval}
            >
              {t("setup.remove")}
            </Button>
          </fieldset>
        </Card>
      </section>
    );

  return (
    <section className="lino-page">
      <Card className="lino-section-card">
        <div className="lino-card-header">
          <div className="lino-stack lino-stack-tight">
            {ready ? (
              <>
                <div className="lino-line">
                  <Badge variant={statusBadgeVariant} role="status">
                    {t(status)}
                  </Badge>
                  <Badge variant={BadgeVariant.AccentSubtle}>
                    {t(`setup.${mode}`)}
                  </Badge>
                </div>
                {workspace && (
                  <h2 className="lino-hero-title">{workspace.name}</h2>
                )}
              </>
            ) : (
              <>
                <h2 className="lino-hero-title" role="status">
                  {t(status)}
                </h2>
                {workspace && (
                  <p className="lino-muted">
                    {t("setup.workspace")} · {workspace.name}
                  </p>
                )}
              </>
            )}
          </div>
          {((managed && device) || (ready && mode !== "worker")) && (
            <div className="lino-card-tools">
              {managed && device && (
                <Button
                  type="button"
                  variant={ButtonVariant.Secondary}
                  size={ButtonSize.Small}
                  disabled={busy}
                  onClick={device.newWorkPaused ? setup.resume : setup.pause}
                >
                  {t(device.newWorkPaused ? "setup.resume" : "setup.pause")}
                </Button>
              )}
              {ready && mode !== "worker" && (
                <Button
                  type="button"
                  variant={ButtonVariant.Primary}
                  size={ButtonSize.Small}
                  disabled={busy}
                  onClick={chat}
                >
                  {t("nav.chat")}
                </Button>
              )}
            </div>
          )}
        </div>

        {error && (
          <Banner variant={BannerVariant.Danger} role="alert">
            {t(reasons[error])}
          </Banner>
        )}
        {busy && <Progress label={t(status)} value={null} />}

        {ready && mode === "worker" && (
          <p className="lino-muted">{t("setup.workerHint")}</p>
        )}
        {managed && device && (
          <div className="lino-line">
            <p className="lino-muted">{t("setup.pauseHelp")}</p>
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              disabled={busy}
              onClick={setup.refresh}
            >
              {t("common.refresh")}
            </Button>
          </div>
        )}

        <fieldset className="lino-stack" disabled={busy}>
          {step === "organization" && (
            <div className="lino-stack">
              <Banner variant={BannerVariant.Warning}>
                {t("setup.warning")}
              </Banner>
              <div className="lino-choice-list">
                {organizations.map((org) => (
                  <Button
                    key={org.id}
                    type="button"
                    variant={ButtonVariant.Secondary}
                    onClick={() => setup.chooseOrganization(org.id)}
                  >
                    {org.name}
                  </Button>
                ))}
                {!device?.organizationId && !device?.pendingOrganizationId && (
                  <Button
                    type="button"
                    variant={ButtonVariant.Primary}
                    onClick={() => setup.chooseOrganization("personal")}
                  >
                    {t("setup.personal")}
                  </Button>
                )}
              </div>
            </div>
          )}

          {step === "billing" && (
            <div className="lino-stack">
              <p className="lino-muted">{t("setup.billingHelp")}</p>
              <div className="lino-choice-list">
                {billingAccounts.map((a) => (
                  <Button
                    key={a.id}
                    type="button"
                    variant={ButtonVariant.Secondary}
                    onClick={() => setup.linkBilling(a.id)}
                  >
                    {t("setup.billing")} · {a.name}
                  </Button>
                ))}
              </div>
              <External
                url="https://accounts.delino.io"
                label={t("auth.account")}
                button
              />
            </div>
          )}

          {step === "vendor" && (
            <div className="lino-line">
              <External
                url={`https://sandcrew.delino.io/orgs/${encodeURIComponent(runnerOrganizationId)}/settings`}
                label={t("setup.openVendor")}
                button
              />
            </div>
          )}

          {["billing", "vendor", "error"].includes(step) && (
            <div>
              <Button
                type="button"
                variant={ButtonVariant.Primary}
                onClick={setup.retry}
              >
                {t(
                  error === "install_failed" ? "setup.repair" : "common.retry",
                )}
              </Button>
            </div>
          )}

          {(step === "conflict" || step === "unsupported") && (
            <div>
              <Button
                type="button"
                variant={ButtonVariant.Primary}
                onClick={() => setup.start("chat")}
              >
                {t("setup.chat")}
              </Button>
            </div>
          )}

          {!busy &&
            step !== "idle" &&
            !change &&
            step !== "conflict" &&
            step !== "unsupported" && (
              <div>
                <button
                  type="button"
                  className="lino-link"
                  onClick={() => setChange(true)}
                >
                  {t("setup.editMode")}
                </button>
              </div>
            )}
        </fieldset>
      </Card>

      {(step === "idle" || change) && (
        <Card className="lino-section-card">
          <form
            className="lino-stack"
            onSubmit={(e) => {
              e.preventDefault();
              const choice = (e.nativeEvent as SubmitEvent).submitter;
              if (!(choice instanceof HTMLButtonElement)) return;
              setChange(false);
              void setup.start(
                choice.value === "worker" ? "worker" : "both",
                device?.deviceId ? limits : readLimits(e.currentTarget),
              );
            }}
          >
            <fieldset className="lino-stack" disabled={busy}>
              <Banner variant={BannerVariant.Info}>
                <span className="lino-banner-icon-row">
                  <Icon name={IconName.Shield} size={18} />
                  <span>{t("setup.boundary")}</span>
                </span>
              </Banner>
              <div className="lino-mode-grid">
                <button
                  type="submit"
                  value="both"
                  className="lino-mode-card recommended"
                  aria-label={t("setup.both")}
                >
                  <span className="lino-mode-icon" aria-hidden="true">
                    <Icon name={IconName.Computer} size={20} />
                  </span>
                  <strong>{t("setup.both")}</strong>
                </button>
                <button
                  type="button"
                  className="lino-mode-card"
                  aria-label={t("setup.chat")}
                  onClick={() => {
                    setChange(false);
                    void setup.start("chat");
                  }}
                >
                  <span className="lino-mode-icon" aria-hidden="true">
                    <Icon name={IconName.Chat} size={20} />
                  </span>
                  <strong>{t("setup.chat")}</strong>
                </button>
                <button
                  type="submit"
                  value="worker"
                  className="lino-mode-card"
                  aria-label={t("setup.worker")}
                >
                  <span className="lino-mode-icon" aria-hidden="true">
                    <Icon name={IconName.Tasks} size={20} />
                  </span>
                  <strong>{t("setup.worker")}</strong>
                  <small>{t("setup.workerHint")}</small>
                </button>
              </div>
              {managed && <p className="lino-muted">{t("setup.notice")}</p>}
              <div className="lino-inset lino-stack">
                <div>
                  <strong>{t("setup.settings")}</strong>
                  <p className="lino-muted">{t("setup.admin")}</p>
                </div>
                {device?.deviceId ? (
                  <p className="lino-muted">{t("setup.existing")}</p>
                ) : (
                  <ResourceFields limits={limits} disabled={busy} />
                )}
              </div>
            </fieldset>
          </form>
        </Card>
      )}

      {(step === "organization" || step === "idle") && (
        <Card className="lino-section-card">
          <details className="lino-disclosure lino-disclosure-plain">
            <summary>{t("setup.accept")}</summary>
            <p className="lino-muted">{t("setup.acceptHelp")}</p>
            <form
              className="lino-stack"
              onSubmit={(e) => {
                e.preventDefault();
                const input = new FormData(e.currentTarget);
                e.currentTarget.reset();
                void setup.acceptInvitation(String(input.get("invite")));
              }}
            >
              <label className="lino-field">
                <span className="lino-field-label">{t("setup.invite")}</span>
                <input
                  className="lino-input"
                  name="invite"
                  type="url"
                  required
                  autoComplete="off"
                  autoFocus
                />
              </label>
              <div>
                <Button
                  type="submit"
                  variant={ButtonVariant.Secondary}
                  disabled={busy}
                >
                  {t("setup.accept")}
                </Button>
              </div>
            </form>
          </details>
        </Card>
      )}

      {!ready && step !== "conflict" && step !== "unsupported" && (
        <Card className="lino-stepper-card" aria-hidden="true">
          <ol className="lino-setup-steps">
            {stepperStages.map((stage, i) => {
              const state =
                activeStage > i
                  ? "done"
                  : activeStage === i
                    ? "active"
                    : "upcoming";
              return (
                <li key={stage.label} data-state={state}>
                  <span className="lino-step-num">{i + 1}</span>
                  <span>{t(stage.label)}</span>
                </li>
              );
            })}
          </ol>
        </Card>
      )}

      {managed && device && (
        <>
          <Inventory device={device} />

          <Card className="lino-section-card">
            <details
              className="lino-disclosure lino-disclosure-plain"
              open={error === "limits" || ready}
            >
              <summary>{t("setup.settings")}</summary>
              <form
                className="lino-stack"
                key={JSON.stringify(limits)}
                onSubmit={(e) => {
                  e.preventDefault();
                  void setup.setLimits(readLimits(e.currentTarget));
                }}
              >
                <ResourceFields limits={limits} disabled={busy} />
                <div>
                  <Button
                    type="submit"
                    variant={ButtonVariant.Secondary}
                    disabled={busy}
                  >
                    {t("common.save")}
                  </Button>
                </div>
              </form>
            </details>
          </Card>

          <Card className="lino-section-card">
            <details className="lino-disclosure lino-disclosure-plain">
              <summary>{t("common.details")}</summary>
              <dl className="lino-meta-grid">
                <div>
                  <dt>{t("setup.version")}</dt>
                  <dd>{device.version}</dd>
                </div>
                <div>
                  <dt>{t("setup.device")}</dt>
                  <dd>
                    <code className="lino-mono-tag">{device.deviceId}</code>
                  </dd>
                </div>
              </dl>
              <div>
                <Button
                  type="button"
                  variant={ButtonVariant.Danger}
                  size={ButtonSize.Small}
                  disabled={busy}
                  onClick={setup.inspectRemoval}
                >
                  {t("setup.remove")}
                </Button>
              </div>
            </details>
          </Card>
        </>
      )}

      <Card className="lino-section-card">
        <details className="lino-disclosure lino-disclosure-plain">
          <summary>{t("setup.uninstall")}</summary>
          <p className="lino-muted">{t("setup.keep")}</p>
          <div>
            <Button
              type="button"
              variant={ButtonVariant.Danger}
              size={ButtonSize.Small}
              disabled={busy}
              onClick={() => setUninstall(true)}
            >
              {t("setup.uninstall")}
            </Button>
          </div>
          {failed && <Failure />}
        </details>
      </Card>

      {uninstall && (
        <Confirm
          title={t("setup.keep")}
          action={t("setup.keepAction")}
          close={() => setUninstall(false)}
          confirm={() => {
            setFailed(false);
            void native.uninstall().catch(() => setFailed(true));
          }}
        />
      )}
    </section>
  );
}
