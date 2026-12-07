// SPDX-License-Identifier: Apache-2.0
import {
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  type Sandbox,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  SnapshotService,
  type Template,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { toast } from "delino-ui/toast";
import { type ReactNode, useEffect, useRef, useState } from "react";
import {
  invalidateServices,
  POLL_INTERVAL_MS,
  sandboxEnded,
  sandboxSettling,
} from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  ErrorNotice,
  isTerminalError,
  Loading,
  PageHeader,
  RefreshFailedNotice,
  SandboxStateBadge,
  showsFullError,
  ShortId,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { formatDuration, formatTime, labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { Link, RouteId, routePath } from "../router.tsx";
import { enumText } from "../text.ts";
import { LabelList, resourcesText } from "./sandboxes.tsx";

/**
 * The source of a sandbox. A template shows its name when `ListTemplates`
 * (the first page) holds it. While that request loads or fails, and when the
 * template is deleted or beyond the first page, the row shows the short ID,
 * so the row never waits for or reports the lookup.
 */
function sourceText(
  s: Sandbox,
  templates: readonly Template[],
  i18n: ReturnType<typeof useI18n>,
): ReactNode {
  const src = s.source?.source;
  switch (src?.case) {
    case "baseImage":
      return i18n.t("sandboxes.source.baseImage", {
        image: enumText(i18n, labels.baseImage, src.value),
      });
    case "snapshotId":
      return i18n.rich("sandbox.source.snapshot", {
        id: <ShortId id={src.value} />,
      });
    case "templateId": {
      const id = src.value;
      const template = templates.find((t) => t.templateId === id);
      return i18n.rich("sandbox.source.template", {
        template:
          template === undefined ? (
            <ShortId id={id} />
          ) : (
            <span title={id}>{template.name}</span>
          ),
      });
    }
    default:
      return "—";
  }
}

/** Route `sandbox`: one sandbox with pause, resume, snapshot and delete. */
export function SandboxPage({ sandboxId }: { sandboxId: string }) {
  const { organizationId } = useOrg();
  const { signInError, startAction } = useActionSignInNotice();
  const i18n = useI18n();
  const { t, lang } = i18n;
  const queryClient = useQueryClient();
  const transport = useTransport();
  const ids = { organizationId, sandboxId };
  const query = useQuery(SandboxService.method.getSandbox, ids, {
    refetchInterval: (q) => {
      // Stale settling data must not poll after a terminal error; a manual
      // retry that succeeds clears the error and restores polling.
      if (isTerminalError(q.state.error)) return false;
      const s = q.state.data?.sandbox;
      return s !== undefined && sandboxSettling(s) ? POLL_INTERVAL_MS : false;
    },
  });
  // Resolve the device by id so its position in the paged device list is
  // irrelevant. A failed read keeps the device id as the link label.
  const deviceId = query.data?.sandbox?.deviceId;
  const device = useQuery(
    DeviceService.method.getDevice,
    { organizationId, deviceId: deviceId ?? "" },
    { enabled: deviceId !== undefined && deviceId !== "" },
  );
  // Only a template source needs a name; the other sources send no request.
  const templates = useQuery(
    SnapshotService.method.listTemplates,
    { organizationId, pageSize: 200 },
    { enabled: query.data?.sandbox?.source?.source.case === "templateId" },
  );
  const refresh = () =>
    invalidateServices(queryClient, SandboxService, SnapshotService);
  const pause = useMutation(SandboxService.method.pauseSandbox, {
    onSuccess: refresh,
  });
  const resume = useMutation(SandboxService.method.resumeSandbox, {
    onSuccess: refresh,
  });
  // Deleting a sandbox frees its allocation on the device. DeleteSandbox
  // can return while the sandbox is still `DELETING`, so the effect below
  // invalidates the device queries again once the polled state settles.
  const remove = useMutation(SandboxService.method.deleteSandbox, {
    onSuccess: () => {
      void invalidateServices(queryClient, DeviceService);
      return refresh();
    },
  });
  const snapshot = useMutation(SnapshotService.method.createSnapshot, {
    onSuccess: refresh,
  });
  const [confirmDelete, setConfirmDelete] = useState(false);

  // A sandbox that leaves `CREATING` or `DELETING` changes the allocation of
  // its device, so the device queries are stale from that moment.
  const polledState = query.data?.sandbox?.state;
  const previousState = useRef(polledState);
  useEffect(() => {
    const before = previousState.current;
    previousState.current = polledState;
    if (
      before !== undefined &&
      polledState !== undefined &&
      sandboxSettling({ state: before }) &&
      !sandboxSettling({ state: polledState })
    ) {
      void invalidateServices(queryClient, DeviceService);
    }
  }, [polledState, queryClient]);

  if (query.isPending) return <Loading label={t("sandbox.loading")} />;
  const showError = query.data === undefined || showsFullError(query);
  // Full error recovery never preserves an open dialog: clear it during render
  // so a successful Retry does not reopen the Delete confirmation. A transient
  // refresh error with cached data is not a full error and keeps it.
  if (showError && confirmDelete) {
    setConfirmDelete(false);
  }
  if (showError)
    return (
      <ErrorNotice error={query.error} onRetry={() => void query.refetch()} />
    );
  const s = query.data.sandbox!;
  // A removed device is reported with an empty name, and `??` would keep it,
  // so fall back to the device id for any blank name.
  const deviceName = device.data?.device?.name;
  const ended = sandboxEnded(s);
  const act = async <T,>(
    run: () => Promise<T>,
    notify: (response: T) => void,
  ) => {
    const action = startAction();
    try {
      const response = await run();
      action.reportSuccess();
      notify(response);
    } catch (error) {
      action.reportActionError(error);
    }
  };
  async function confirmDeleteSandbox() {
    try {
      await remove.mutateAsync(ids);
    } catch (error) {
      if (ConnectError.from(error).code !== Code.DeadlineExceeded) throw error;

      // The server can commit the delete before its wait reaches the deadline.
      // Read this sandbox without reusing a request started before the deadline.
      const options = createQueryOptions(
        SandboxService.method.getSandbox,
        ids,
        {
          transport,
        },
      );
      await queryClient.cancelQueries({
        queryKey: options.queryKey,
        exact: true,
      });
      const current = await queryClient
        .fetchQuery({ ...options, staleTime: 0, retry: false })
        .then(
          (result) => result.sandbox,
          () => undefined,
        );
      if (current?.state === SandboxState.DELETING) return;
      if (current && sandboxEnded(current)) {
        // The delete took effect, so refresh what the normal success path
        // refreshes. The 10 s query staleness would otherwise keep a list that
        // the user returns to within it, showing the sandbox as running. The
        // detail of this sandbox was just read above, so it stays cached
        // instead of being read a second time.
        void invalidateServices(queryClient, DeviceService, SnapshotService);
        void queryClient.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: SandboxService.method.listSandboxes,
            cardinality: undefined,
          }),
        });
        return;
      }
      throw error;
    }
  }

  return (
    <>
      {query.error ? <RefreshFailedNotice query={query} /> : null}
      <PageHeader
        title={t("sandbox.title")}
        description={<ShortId id={s.sandboxId} />}
        action={
          <div className="actions">
            {s.state === SandboxState.RUNNING ? (
              <Button
                variant={ButtonVariant.Secondary}
                pendingAnnouncement={t("common.loading")}
                onClick={() =>
                  act(
                    () => pause.mutateAsync(ids),
                    ({ sandbox }) => {
                      if (sandbox?.state === SandboxState.PAUSED) {
                        toast.success(t("sandbox.paused"));
                      } else {
                        toast.info(t("sandbox.pauseRequested"));
                      }
                    },
                  )
                }
              >
                {t("sandbox.pause")}
              </Button>
            ) : null}
            {s.state === SandboxState.PAUSED ? (
              <Button
                pendingAnnouncement={t("common.loading")}
                onClick={() =>
                  act(
                    () => resume.mutateAsync(ids),
                    ({ sandbox }) => {
                      if (sandbox?.state === SandboxState.RUNNING) {
                        toast.success(t("sandbox.running"));
                      } else {
                        toast.info(t("sandbox.resumeRequested"));
                      }
                    },
                  )
                }
              >
                {t("sandbox.resume")}
              </Button>
            ) : null}
            {s.state === SandboxState.RUNNING ||
            s.state === SandboxState.PAUSED ? (
              <Button
                variant={ButtonVariant.Secondary}
                // The Promise that `onClick` returns keeps the button pending
                // until the request and the refresh settle, so repeated
                // activations send one request (see the "Take snapshot while
                // a request is pending" test). Do not drop the return value.
                pendingAnnouncement={t("common.loading")}
                onClick={() =>
                  act(
                    () => snapshot.mutateAsync(ids),
                    () => toast.success(t("sandbox.snapshotStarted")),
                  )
                }
              >
                {t("sandbox.takeSnapshot")}
              </Button>
            ) : null}
            {!ended ? (
              <Button
                variant={ButtonVariant.Danger}
                onClick={() => setConfirmDelete(true)}
              >
                {t("common.delete")}
              </Button>
            ) : null}
          </div>
        }
      />
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <dl className="details">
        <Detail term={t("sandbox.details.state")}>
          <SandboxStateBadge
            state={s.state}
            lastKnownState={s.lastKnownState}
          />
        </Detail>
        {s.endReason !== undefined ? (
          <Detail term={t("sandbox.details.endReason")}>
            {enumText(i18n, labels.endReason, s.endReason)}
          </Detail>
        ) : null}
        <Detail term={t("sandbox.details.device")}>
          <Link
            to={routePath({
              id: RouteId.Device,
              organizationId,
              deviceId: s.deviceId,
            })}
          >
            {deviceName === undefined || deviceName === ""
              ? s.deviceId
              : deviceName}
          </Link>
        </Detail>
        <Detail term={t("sandbox.details.source")}>
          {sourceText(
            s,
            templates.isError ? [] : (templates.data?.templates ?? []),
            i18n,
          )}
        </Detail>
        <Detail term={t("sandbox.details.resources")}>
          {resourcesText(s.resources, i18n, "sandbox.resourcesValue")}
        </Detail>
        <Detail term={t("sandbox.details.guest")}>
          {t("sandbox.guestValue", {
            guest: enumText(i18n, labels.guestOs, s.guestOs),
            host: enumText(i18n, labels.hostOs, s.hostOs),
            arch: enumText(i18n, labels.arch, s.arch),
          })}
        </Detail>
        <Detail term={t("sandbox.details.network")}>
          {enumText(i18n, labels.network, s.network?.mode ?? 0)}
        </Detail>
        <Detail term={t("sandbox.details.idleTtl")}>
          {formatDuration(s.idleTtl, i18n)}
        </Detail>
        <Detail term={t("sandbox.details.maxTtl")}>
          {formatDuration(s.maxTtl, i18n)}
        </Detail>
        <Detail term={t("sandbox.details.idleDeadline")}>
          {ended ? "—" : formatTime(s.idleDeadline, lang)}
        </Detail>
        <Detail term={t("sandbox.details.maxDeadline")}>
          {ended ? "—" : formatTime(s.maxDeadline, lang)}
        </Detail>
        <Detail term={t("sandbox.details.created")}>
          {formatTime(s.createTime, lang)}
        </Detail>
        <Detail term={t("sandbox.details.labels")}>
          <LabelList labels={s.labels} />
        </Detail>
      </dl>
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t("sandbox.deleteDialog.title")}
        description={t("sandbox.deleteDialog.description")}
        confirmLabel={t("sandbox.deleteDialog.confirm")}
        onConfirm={confirmDeleteSandbox}
      />
    </>
  );
}
