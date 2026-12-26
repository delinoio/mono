// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";
import type {
  useOnboarding,
  SetupError,
  DeviceStatus,
  Limits,
} from "./onboarding/index.ts";
import { minimum } from "./onboarding/types.ts";
import { useI18n, type MessageKey } from "./i18n.ts";
import { native } from "./ipc.ts";
import { Confirm, External, Failure } from "./shared.tsx";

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

function Inventory({ device }: { device: DeviceStatus }) {
  const { t, lang } = useI18n();
  return (
    <>
      <dl>
        <dt>{t("setup.sandboxes")}</dt>
        <dd>{device.sandboxes.toLocaleString(lang)}</dd>
        <dt>{t("setup.snapshots")}</dt>
        <dd>{device.snapshots.toLocaleString(lang)}</dd>
        <dt>{t("setup.images")}</dt>
        <dd>{device.images.toLocaleString(lang)}</dd>
      </dl>
      {device.sandboxIds.map((id) => (
        <small key={id}>{id}</small>
      ))}
    </>
  );
}

function ResourceFields({ limits }: { limits: Limits }) {
  const { t } = useI18n();
  return (
    <div className="columns">
      <label>
        {t("setup.cpu")}
        <input
          type="number"
          required
          min={minimum.vcpuCount}
          defaultValue={limits.vcpuCount}
          name="vcpuCount"
        />
      </label>
      <label>
        {t("setup.ram")}
        <input
          type="number"
          required
          min={minimum.memoryMib}
          defaultValue={limits.memoryMib}
          name="memoryMib"
        />
      </label>
      <label>
        {t("setup.disk")}
        <input
          type="number"
          required
          min={minimum.diskGib}
          defaultValue={limits.diskGib}
          name="diskGib"
        />
      </label>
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
  const workspace = organizations.find((o) => o.id === organizationId);

  if (step === "removal" && device)
    return (
      <section className="page">
        <h2>{t("setup.removal")}</h2>
        <p className="notice">{t("setup.impact")}</p>
        <Inventory device={device} />
        <fieldset className="line" disabled={busy}>
          <button autoFocus onClick={setup.cancelRemoval}>
            {t("common.cancel")}
          </button>
          <button className="danger" onClick={setup.confirmRemoval}>
            {t("setup.remove")}
          </button>
        </fieldset>
      </section>
    );

  return (
    <section className="page">
      <h2 role="status">{t(status)}</h2>
      {error && <p role="alert">{t(reasons[error])}</p>}
      {workspace && (
        <p>
          {t("setup.workspace")} · {workspace.name}
        </p>
      )}
      {busy && <progress aria-label={t(status)} />}
      <fieldset className="stack" disabled={busy}>
        {step === "organization" && (
          <>
            <p className="notice">{t("setup.warning")}</p>
            {organizations.map((org) => (
              <button
                key={org.id}
                onClick={() => setup.chooseOrganization(org.id)}
              >
                {org.name}
              </button>
            ))}
            {!device?.organizationId && !device?.pendingOrganizationId && (
              <button
                className="primary"
                onClick={() => setup.chooseOrganization("personal")}
              >
                {t("setup.personal")}
              </button>
            )}
          </>
        )}
        {(step === "organization" || step === "idle") && (
          <details>
            <summary>{t("setup.accept")}</summary>
            <p>{t("setup.acceptHelp")}</p>
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault();
                const input = new FormData(e.currentTarget);
                e.currentTarget.reset();
                void setup.acceptInvitation(String(input.get("invite")));
              }}
            >
              <label>
                {t("setup.invite")}
                <input
                  name="invite"
                  type="url"
                  required
                  autoComplete="off"
                  autoFocus
                />
              </label>
              <button>{t("setup.accept")}</button>
            </form>
          </details>
        )}
        {step === "billing" && (
          <>
            <p>{t("setup.billingHelp")}</p>
            {billingAccounts.map((a) => (
              <button key={a.id} onClick={() => setup.linkBilling(a.id)}>
                {t("setup.billing")} · {a.name}
              </button>
            ))}
            <External
              url="https://accounts.delino.io"
              label={t("auth.account")}
            />
          </>
        )}
        {step === "vendor" && (
          <External
            url={`https://sandcrew.delino.io/orgs/${encodeURIComponent(runnerOrganizationId)}/settings`}
            label={t("setup.openVendor")}
          />
        )}
        {["billing", "vendor", "error"].includes(step) && (
          <button className="primary" onClick={setup.retry}>
            {t(error === "install_failed" ? "setup.repair" : "common.retry")}
          </button>
        )}
        {(step === "conflict" || step === "unsupported") && (
          <button className="primary" onClick={() => setup.start("chat")}>
            {t("setup.chat")}
          </button>
        )}
        {ready && (
          <div className="line">
            <span className="status">{t(`setup.${mode}`)}</span>
            {mode === "worker" ? (
              <span>{t("setup.workerHint")}</span>
            ) : (
              <button onClick={chat}>{t("nav.chat")}</button>
            )}
          </div>
        )}
        {managed && device && (
          <>
            <div className="line">
              <button
                onClick={device.newWorkPaused ? setup.resume : setup.pause}
              >
                {t(device.newWorkPaused ? "setup.resume" : "setup.pause")}
              </button>
              <button onClick={setup.refresh}>{t("common.refresh")}</button>
            </div>
            <p>{t("setup.pauseHelp")}</p>
            <details open={error === "limits"}>
              <summary>{t("setup.settings")}</summary>
              <form
                className="stack"
                key={JSON.stringify(limits)}
                onSubmit={(e) => {
                  e.preventDefault();
                  void setup.setLimits(readLimits(e.currentTarget));
                }}
              >
                <ResourceFields limits={limits} />
                <button type="submit">{t("common.save")}</button>
              </form>
            </details>
            <details>
              <summary>{t("common.details")}</summary>
              <dl>
                <dt>{t("setup.version")}</dt>
                <dd>{device.version}</dd>
                <dt>{t("setup.device")}</dt>
                <dd>{device.deviceId}</dd>
              </dl>
              <Inventory device={device} />
              <button className="danger" onClick={setup.inspectRemoval}>
                {t("setup.remove")}
              </button>
            </details>
          </>
        )}
        {!busy &&
          step !== "idle" &&
          !change &&
          step !== "conflict" &&
          step !== "unsupported" && (
            <button onClick={() => setChange(true)}>
              {t("setup.editMode")}
            </button>
          )}
        {(step === "idle" || change) && (
          <form
            className="stack"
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
            <p>{t("setup.boundary")}</p>
            <p>{t("setup.admin")}</p>
            {device?.deviceId ? (
              <p>{t("setup.existing")}</p>
            ) : (
              <ResourceFields limits={limits} />
            )}
            <div className="line">
              <button type="submit" value="both" className="primary">
                {t("setup.both")}
              </button>
              <button
                type="button"
                onClick={() => {
                  setChange(false);
                  void setup.start("chat");
                }}
              >
                {t("setup.chat")}
              </button>
              <button type="submit" value="worker">
                {t("setup.worker")}
              </button>
            </div>
            {managed && <p>{t("setup.notice")}</p>}
          </form>
        )}
        <details>
          <summary>{t("setup.uninstall")}</summary>
          <p>{t("setup.keep")}</p>
          <button className="danger" onClick={() => setUninstall(true)}>
            {t("setup.uninstall")}
          </button>
          {failed && <Failure />}
        </details>
      </fieldset>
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
