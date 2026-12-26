// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  SandboxState,
  HostOs,
  GuestOs,
} from "@delino/ownsand-protos/v1/common_pb";
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { WorkService, type Request } from "@delino/sandrun-protos/v1/work_pb";
import { useQuery, useMutation } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { useState } from "react";
import { pages } from "../api.ts";
import { useI18n, type MessageKey } from "../i18n.ts";
import { Failure } from "../ui/failure.tsx";
import { List, Row, Section } from "../ui/screen.tsx";

const requests: MessageKey[] = [
  "enum.unknown",
  "enum.requestState.queued",
  "enum.requestState.starting",
  "enum.requestState.running",
  "enum.requestState.ended",
  "enum.requestState.canceled",
  "enum.requestState.expired",
  "enum.requestState.failed",
  "enum.requestState.pausing",
  "enum.requestState.paused",
  "enum.requestState.resumeQueued",
  "enum.requestState.resuming",
];
const kinds: MessageKey[] = [
  "enum.unknown",
  "enum.workloadKind.githubJob",
  "enum.workloadKind.agentSession",
  "enum.workloadKind.devSession",
];
const devices: MessageKey[] = [
  "enum.unknown",
  "labels.deviceState.online",
  "labels.deviceState.offline",
  "labels.deviceState.removed",
];
const sandboxes: MessageKey[] = [
  "enum.unknown",
  "labels.sandboxState.creating",
  "labels.sandboxState.running",
  "labels.sandboxState.paused",
  "labels.sandboxState.deleting",
  "labels.sandboxState.deleted",
  "labels.sandboxState.failed",
  "labels.sandboxState.unreachable",
];
// Product names, which are not translated.
const hostOsNames: Record<number, string> = {
  [HostOs.LINUX]: "Linux",
  [HostOs.MACOS]: "macOS",
  [HostOs.WINDOWS]: "Windows",
};
const guestOsNames: Record<number, string> = {
  [GuestOs.LINUX]: "Linux",
  [GuestOs.MACOS]: "macOS",
  [GuestOs.WINDOWS]: "Windows",
};

export function Runs({ organizationId }: { organizationId: string }) {
  const { t } = useI18n();
  const service = createClient(WorkService, useTransport());
  const [confirm, setConfirm] = useState<Request>();
  const runs = useQuery({
    queryKey: ["runs", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { requests: items, nextPageToken } = await service.listRequests(
          { organizationId, pageToken, includeEnded: true },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });
  const cancel = useMutation({
    mutationFn: (request: Request) =>
      service.cancelRequest({
        organizationId,
        requestId: request.requestId,
        expectedStartAttempts: request.startAttempts,
      }),
    onSettled: () => {
      setConfirm(undefined);
      void runs.refetch();
    },
  });
  if (!runs.data)
    return runs.isError ? (
      <Failure error={runs.error} retry={runs.refetch} />
    ) : (
      <p>{t("common.loading")}</p>
    );
  return (
    <>
      {runs.isError ? (
        <Failure error={runs.error} retry={runs.refetch} />
      ) : null}
      {cancel.isError ? <Failure error={cancel.error} /> : null}
      {runs.data.length ? (
        <List>
          {runs.data.map((run) => (
            <Row
              key={run.requestId}
              title={
                run.githubJob
                  ? [
                      run.githubJob.repositoryFullName,
                      run.githubJob.jobName,
                    ].join(" / ")
                  : run.sourceKey || run.requestId
              }
              detail={t(kinds[run.kind] ?? "enum.unknown")}
              end={t(requests[run.state] ?? "enum.unknown")}
            >
              {run.state === RequestState.QUEUED ? (
                confirm?.requestId === run.requestId &&
                confirm.startAttempts === run.startAttempts ? (
                  <>
                    <p>
                      {t("requests.cancelDialog.title")}{" "}
                      {t("requests.cancelDialog.description")}
                    </p>
                    <Button
                      disabled={cancel.isPending}
                      onClick={() => cancel.mutate(confirm)}
                    >
                      {t("requests.cancelDialog.confirm")}
                    </Button>
                    <Button
                      disabled={cancel.isPending}
                      onClick={() => setConfirm(undefined)}
                    >
                      {t("common.back")}
                    </Button>
                  </>
                ) : (
                  <button
                    className="text-link"
                    disabled={cancel.isPending}
                    onClick={() => setConfirm(run)}
                  >
                    {t("requests.cancelDialog.confirm")}
                  </button>
                )
              ) : null}
            </Row>
          ))}
        </List>
      ) : (
        <p>{t("requests.empty.title")}</p>
      )}
    </>
  );
}

export function Environments({ organizationId }: { organizationId: string }) {
  const { t } = useI18n();
  const transport = useTransport();
  const service = createClient(SandboxService, transport);
  const hosts = useQuery({
    queryKey: ["devices", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { devices: items, nextPageToken } = await createClient(
          DeviceService,
          transport,
        ).listDevices({ organizationId, pageToken }, { signal });
        return { items, nextPageToken };
      }),
  });
  const guests = useQuery({
    queryKey: ["sandboxes", organizationId],
    refetchInterval: 15000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sandboxes: items, nextPageToken } = await service.listSandboxes(
          { organizationId, pageToken },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });
  const change = useMutation({
    mutationFn: async ({
      sandboxId,
      pause,
    }: {
      sandboxId: string;
      pause: boolean;
    }) => {
      const input = { organizationId, sandboxId };
      if (pause) await service.pauseSandbox(input);
      else await service.resumeSandbox(input);
    },
    onSettled: () => guests.refetch(),
  });
  return (
    <>
      <Section title={t("nav.devices")}>
        {hosts.isError ? (
          <Failure error={hosts.error} retry={hosts.refetch} />
        ) : !hosts.data ? (
          <p>{t("common.loading")}</p>
        ) : hosts.data.length ? (
          <List>
            {hosts.data.map((d) => (
              <Row
                key={d.deviceId}
                title={d.name || d.deviceId}
                detail={hostOsNames[d.hostOs] ?? t("enum.unknown")}
                end={t(devices[d.state] ?? "enum.unknown")}
              />
            ))}
          </List>
        ) : (
          <p>{t("devices.empty.title")}</p>
        )}
      </Section>
      <Section title={t("nav.sandboxes")}>
        {change.isError ? <Failure error={change.error} /> : null}
        {guests.isError ? (
          <Failure error={guests.error} retry={guests.refetch} />
        ) : !guests.data ? (
          <p>{t("common.loading")}</p>
        ) : guests.data.length ? (
          <List>
            {guests.data.map((g) => (
              <Row
                key={g.sandboxId}
                title={g.sandboxId}
                detail={[
                  guestOsNames[g.guestOs] ?? t("enum.unknown"),
                  hosts.data?.find((d) => d.deviceId === g.deviceId)?.name ||
                    g.deviceId,
                ].join(" · ")}
                end={t(sandboxes[g.state] ?? "enum.unknown")}
              >
                {g.state === SandboxState.RUNNING ||
                g.state === SandboxState.PAUSED ? (
                  <button
                    className="text-link"
                    disabled={change.isPending}
                    onClick={() =>
                      change.mutate({
                        sandboxId: g.sandboxId,
                        pause: g.state === SandboxState.RUNNING,
                      })
                    }
                  >
                    {t(
                      g.state === SandboxState.RUNNING
                        ? "sandbox.pause"
                        : "sandbox.resume",
                    )}
                  </button>
                ) : null}
              </Row>
            ))}
          </List>
        ) : (
          <p>{t("sandboxes.empty.title")}</p>
        )}
      </Section>
    </>
  );
}
