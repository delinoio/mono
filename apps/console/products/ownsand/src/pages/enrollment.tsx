// SPDX-License-Identifier: Apache-2.0
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  callUnaryMethod,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { useEffect, useState, type FormEvent } from "react";
import { invalidateServices } from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import { Detail, ErrorNotice, Loading, PageHeader } from "../components/ui.tsx";
import { formatTime, labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import { enumText } from "../text.ts";

function unixAgent(
  name: string,
  guide: string,
  file: string,
  checksum: string,
) {
  return {
    name,
    guide,
    command: "sudo ownsand-agent enroll",
    install: `grep '  ${file}$' SHA256SUMS | ${checksum} -c - &&\nsudo mkdir -p /usr/local/bin &&\nsudo install -m 0755 ${file} /usr/local/bin/ownsand-agent`,
  };
}

function windowsAgent(arch: string) {
  const file = `ownsand-agent-windows-${arch}.exe`;
  return {
    name: `Windows · ${arch}`,
    guide: "windows-devices",
    command: ".\\ownsand-agent.exe enroll",
    install: `$hash = (Get-FileHash .\\${file} -Algorithm SHA256).Hash
if ((Get-Content SHA256SUMS) -contains "$hash  ${file}") {
  Rename-Item .\\${file} ownsand-agent.exe
} else { throw "SHA256SUMS" }`,
  };
}

const platforms = [
  unixAgent(
    "Linux · amd64",
    "quickstart#install-the-agent",
    "ownsand-agent-linux-amd64",
    "sha256sum",
  ),
  unixAgent(
    "Linux · arm64",
    "quickstart#install-the-agent",
    "ownsand-agent-linux-arm64",
    "sha256sum",
  ),
  unixAgent(
    "macOS · arm64",
    "macos-devices",
    "ownsand-agent-darwin-arm64",
    "shasum -a 256",
  ),
  windowsAgent("amd64"),
  windowsAgent("arm64"),
];

function Command({ command }: { command: string }) {
  const { t } = useI18n();
  async function copy() {
    try {
      await navigator.clipboard.writeText(command);
      toast.success(t("secret.copied"));
    } catch {
      toast.error(t("secret.copyFailed"));
    }
  }
  return (
    <div className="cli-box">
      <code style={{ whiteSpace: "pre-wrap" }}>{command}</code>
      <Button
        aria-label={t("secret.copy") + " " + command.split("\n")[0]}
        variant={ButtonVariant.Secondary}
        onClick={copy}
      >
        {t("secret.copy")}
      </Button>
    </div>
  );
}

export function AddDevicePage() {
  const { organizationId } = useOrg();
  const { t } = useI18n();
  const [platform, setPlatform] = useState(platforms[0]!);
  return (
    <>
      <PageHeader title={t("devices.add")} description={t("enroll.install")} />
      <section className="section form">
        <Select
          label={t("devices.table.platform")}
          value={platform.name}
          onValueChange={(value) => {
            const selected = platforms.find((item) => item.name === value);
            if (selected) setPlatform(selected);
          }}
        >
          {platforms.map((item) => (
            <SelectOption key={item.name} value={item.name}>
              {item.name}
            </SelectOption>
          ))}
        </Select>
        <p>
          <a
            href="https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true"
            target="_blank"
            rel="noreferrer"
          >
            {t("enroll.releases")}
          </a>
          {" · "}
          <a
            href={`https://docs.delino.io/guide/ownsand/${platform.guide}`}
            target="_blank"
            rel="noreferrer"
          >
            {t("enroll.guide")}
          </a>
        </p>
        <Command command={platform.install} />
        <Command command={platform.command} />
        <p>{t("enroll.open")}</p>
      </section>
      <p className="muted">
        {t("enroll.advanced")}{" "}
        <Link to={routePath({ id: RouteId.EnrollmentTokens, organizationId })}>
          {t("nav.enrollmentTokens")}
        </Link>
      </p>
    </>
  );
}

export function EnrollmentPage({ linkCode }: { linkCode: string }) {
  const { organizationId, name } = useOrg();
  const i18n = useI18n();
  const { t, lang } = i18n;
  const { navigate, isCurrentVisit } = useRouter();
  const client = useQueryClient();
  const transport = useTransport();
  const [code, setCode] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [approved, setApproved] = useState(false);
  const [error, setError] = useState<unknown>();
  const session = useQuery(
    DeviceService.method.getEnrollmentSession,
    { organizationId, linkCode },
    {
      gcTime: 0,
      retry: false,
      refetchInterval: (q) => {
        const data = q.state.data;
        if (data?.deviceId || q.state.error) return false;
        if (approved || data?.approved) return 3000;
        // Confirm expiry with the server even when the browser clock is ahead.
        if (!data?.expireTime) return false;
        return Math.max(
          3000,
          Math.min(600000, timestampMs(data.expireTime) - Date.now()),
        );
      },
    },
  );
  const info = session.data;
  const expires = info?.expireTime;
  const deviceId = info?.deviceId;
  useEffect(() => {
    if (deviceId && isCurrentVisit()) {
      void invalidateServices(client, DeviceService);
      navigate(routePath({ id: RouteId.Device, organizationId, deviceId }), {
        replace: true,
      });
    }
  }, [client, deviceId, isCurrentVisit, navigate, organizationId]);
  const normalized = code.toUpperCase().replace(/[\s-]/g, "");
  const valid = /^[A-Z2-7]{8}$/.test(normalized);
  const waiting = approved || info?.approved;
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (submitting || waiting || !valid) return;
    setSubmitting(true);
    setError(undefined);
    // Do not retain the terminal code in the shared mutation cache.
    try {
      await callUnaryMethod(transport, DeviceService.method.approveEnrollment, {
        organizationId,
        linkCode,
        verificationCode: normalized,
      });
      if (!isCurrentVisit()) return;
      setCode("");
      setApproved(true);
      await session.refetch();
    } catch (reason) {
      if (isCurrentVisit()) {
        setError(reason);
        void session.refetch();
      }
    } finally {
      if (isCurrentVisit()) setSubmitting(false);
    }
  }
  const cancel = (
    <Link to={routePath({ id: RouteId.Devices, organizationId })}>
      {t("common.cancel")}
    </Link>
  );
  if (
    session.error instanceof ConnectError &&
    session.error.code === Code.NotFound
  )
    return (
      <>
        <p role="alert">{t("enroll.closed")}</p>
        {cancel}
      </>
    );
  if (session.error)
    return (
      <ErrorNotice error={session.error} onRetry={() => void session.refetch()}>
        {cancel}
      </ErrorNotice>
    );
  if (!info) return <Loading label={t("common.loading")} />;
  const wrong =
    error instanceof ConnectError && error.code === Code.InvalidArgument;
  return (
    <>
      <PageHeader title={t("enroll.title")} description={t("enroll.warning")} />
      <dl className="details">
        <Detail term={t("devices.table.device")}>
          <bdi>{info.name}</bdi>
        </Detail>
        <Detail term={t("devices.table.platform")}>
          {t("devices.platformValue", {
            os: enumText(i18n, labels.hostOs, info.hostOs),
            arch: enumText(i18n, labels.arch, info.arch),
          })}
        </Detail>
        <Detail term={t("enroll.organization")}>{name}</Detail>
        <Detail term={t("enroll.expires")}>{formatTime(expires, lang)}</Detail>
      </dl>
      {waiting ? (
        <p role="status">{t("enroll.pending")}</p>
      ) : (
        <form className="form section" onSubmit={submit}>
          <TextField
            label={t("enroll.code")}
            value={code}
            onValueChange={(value) => {
              setCode(value);
              setError(undefined);
            }}
            autoComplete="off"
            disabled={submitting}
            error={wrong ? t("enroll.wrong") : undefined}
          />
          {error !== undefined && !wrong ? <ErrorNotice error={error} /> : null}
          <div className="empty-actions">
            <Button type="submit" disabled={submitting || !valid}>
              {t("enroll.confirm")}
            </Button>
            {cancel}
          </div>
        </form>
      )}
    </>
  );
}
