// SPDX-License-Identifier: Apache-2.0
import {
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  type InfiniteData,
  type QueryClient,
  useIsMutating,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  type GetSandboxResponse,
  GetSandboxResponseSchema,
  type ListSandboxesResponse,
  type Sandbox,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  SnapshotService,
  type Template,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { toast } from "delino-ui/toast";
import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import {
  cancelUncachedSandboxLists,
  invalidateServices,
  POLL_INTERVAL_MS,
  sandboxEnded,
  sandboxSettling,
} from "../api.ts";
import {
  useOpenerRemovalFocus,
  useReplacedActionFocus,
} from "../components/focus.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  DeadlineValue,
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
import {
  deadlineTexts,
  formatDuration,
  formatTime,
  labels,
  maxTtlText,
} from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import {
  cancelUncachedDeviceList,
  useReconcileRemovedDevice,
} from "../devices.ts";
import {
  Link,
  mountedPath,
  RouteId,
  routePath,
  useRouter,
} from "../router.tsx";
import {
  ALL_SNAPSHOT_LISTS,
  cancelUncachedSnapshotLists,
} from "../snapshot-lists.ts";
import { enumText, type MessageKey } from "../text.ts";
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

/**
 * The newest cached sandbox list row of the organization that reports this
 * sandbox as deleting, when that list read is at least as recent as the
 * cached detail read. The sandbox list stops polling on navigation, so a row
 * that it already read is the newer state while the detail cache is still
 * inside its stale time.
 */
function newerDeletingListSandbox(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  sandboxId: string,
  detailUpdatedAt: number,
): Sandbox | undefined {
  const listKey = createConnectQueryKey({
    schema: SandboxService.method.listSandboxes,
    transport,
    cardinality: "infinite",
  });
  let newest: { updatedAt: number; sandbox: Sandbox } | undefined;
  for (const query of queryClient
    .getQueryCache()
    .findAll({ queryKey: listKey })) {
    if (query.state.dataUpdatedAt < detailUpdatedAt) continue;
    const data = query.state.data as
      InfiniteData<ListSandboxesResponse> | undefined;
    if (data === undefined) continue;
    const row = data.pages
      .flatMap((page) => page.sandboxes)
      .find(
        (sandbox) =>
          sandbox.organizationId === organizationId &&
          sandbox.sandboxId === sandboxId &&
          (sandbox.state === SandboxState.DELETING ||
            (sandbox.state === SandboxState.UNREACHABLE &&
              sandbox.lastKnownState === SandboxState.DELETING)),
      );
    if (row === undefined) continue;
    if (newest === undefined || query.state.dataUpdatedAt > newest.updatedAt) {
      newest = { updatedAt: query.state.dataUpdatedAt, sandbox: row };
    }
  }
  return newest?.sandbox;
}

/**
 * Route `sandbox`: one sandbox with pause, resume, snapshot and delete.
 */
export function SandboxPage({ sandboxId }: { sandboxId: string }) {
  const { organizationId } = useOrg();
  const { signInError, startAction } = useActionSignInNotice();
  const i18n = useI18n();
  const { t, lang } = i18n;
  // Feedback after an awaited action uses the language active at that time.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const { isCurrentVisit, mount } = useRouter();
  const ids = { organizationId, sandboxId };
  const actionKey = (method: string) =>
    ["sandbox-action", method, organizationId, sandboxId] as const;
  const pauseKey = actionKey(SandboxService.method.pauseSandbox.name);
  const resumeKey = actionKey(SandboxService.method.resumeSandbox.name);
  const snapshotKey = actionKey(SnapshotService.method.createSnapshot.name);
  const pausePending =
    useIsMutating({ mutationKey: pauseKey, exact: true }) > 0;
  const resumePending =
    useIsMutating({ mutationKey: resumeKey, exact: true }) > 0;
  const snapshotPending =
    useIsMutating({ mutationKey: snapshotKey, exact: true }) > 0;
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
  useReconcileRemovedDevice(organizationId, device.data?.device);
  // Only a template source needs a name; the other sources send no request.
  const templates = useQuery(
    SnapshotService.method.listTemplates,
    { organizationId, pageSize: 200 },
    { enabled: query.data?.sandbox?.source?.source.case === "templateId" },
  );
  const refresh = () =>
    invalidateServices(queryClient, SandboxService, SnapshotService);
  const cancelSandboxLists = (submittedOrganizationId: string) =>
    cancelUncachedSandboxLists(queryClient, transport, submittedOrganizationId);
  const invalidateSandboxLists = () =>
    queryClient.invalidateQueries({
      queryKey: createConnectQueryKey({
        schema: SandboxService.method.listSandboxes,
        cardinality: undefined,
      }),
    });
  const pause = useMutation(SandboxService.method.pauseSandbox, {
    mutationKey: pauseKey,
    onSuccess: (_, { organizationId: submittedOrganizationId }) =>
      submittedOrganizationId === undefined
        ? refresh()
        : cancelSandboxLists(submittedOrganizationId).then(refresh),
  });
  const resume = useMutation(SandboxService.method.resumeSandbox, {
    mutationKey: resumeKey,
    onSuccess: (_, { organizationId: submittedOrganizationId }) =>
      submittedOrganizationId === undefined
        ? refresh()
        : cancelSandboxLists(submittedOrganizationId).then(refresh),
  });
  // Deleting a sandbox frees its allocation on the device. DeleteSandbox
  // can return while the sandbox is still `DELETING`, so the effect below
  // invalidates the device queries again once the polled state settles.
  const remove = useMutation(SandboxService.method.deleteSandbox, {
    onSuccess: (_, { organizationId: submittedOrganizationId }) => {
      const cancel =
        submittedOrganizationId === undefined
          ? Promise.resolve()
          : Promise.all([
              cancelSandboxLists(submittedOrganizationId),
              cancelUncachedDeviceList(
                queryClient,
                transport,
                submittedOrganizationId,
              ),
            ]);
      return cancel.then(() => {
        void invalidateServices(queryClient, DeviceService);
        return refresh();
      });
    },
  });
  const snapshot = useMutation(SnapshotService.method.createSnapshot, {
    mutationKey: snapshotKey,
    // A snapshot list read that started before the snapshot existed, and has no
    // cached data yet, is still pending when the create succeeds. Invalidation
    // reuses that pending read, so the list would cache the older result and
    // hide the new snapshot until a reload. Cancel those uncached reads first.
    // Cached lists keep their pages.
    onSuccess: (_, { organizationId: submittedOrganizationId }) => {
      if (submittedOrganizationId === undefined) return refresh();
      return cancelUncachedSnapshotLists(
        queryClient,
        transport,
        submittedOrganizationId,
        ALL_SNAPSHOT_LISTS,
      ).then(refresh);
    },
  });
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  // The Delete button that opened the sandbox confirmation. The state poll
  // that reports the end of the deletion removes that button after the dialog
  // exit returns the focus to it, so the page heading takes the focus then.
  const [deleteOpener, setDeleteOpener] = useState<HTMLElement | null>(null);
  const openerRemovalFocus = useOpenerRemovalFocus(organizationId);
  // Pause and Resume swap when the sandbox state changes; a focused action
  // that leaves hands the focus to its replacement.
  const stateActionFocus = useReplacedActionFocus();

  // A sandbox that finishes creation or deletion changes its device
  // allocation, so refresh the device queries when it leaves a settling state.
  const polledSandbox = query.data?.sandbox;
  const previousSandbox = useRef(polledSandbox);
  useEffect(() => {
    const before = previousSandbox.current;
    previousSandbox.current = polledSandbox;
    if (
      before !== undefined &&
      polledSandbox !== undefined &&
      sandboxSettling(before) &&
      !sandboxSettling(polledSandbox)
    ) {
      void cancelUncachedDeviceList(
        queryClient,
        transport,
        organizationId,
      ).then(() => invalidateServices(queryClient, DeviceService));
    }
  }, [organizationId, polledSandbox, queryClient, transport]);

  // A cached detail read stays fresh for the console's stale time. When a
  // newer sandbox list read already reports a pending deletion, adopt that
  // row so the page hides obsolete running actions and starts the deletion
  // poll while it reads the current detail.
  useLayoutEffect(() => {
    const key = createQueryOptions(
      SandboxService.method.getSandbox,
      { organizationId, sandboxId },
      { transport },
    ).queryKey;
    const cached = queryClient.getQueryData<GetSandboxResponse>(key)?.sandbox;
    if (
      cached === undefined ||
      sandboxSettling(cached) ||
      sandboxEnded(cached)
    ) {
      return;
    }
    const pending = newerDeletingListSandbox(
      queryClient,
      transport,
      organizationId,
      sandboxId,
      queryClient.getQueryState(key)?.dataUpdatedAt ?? 0,
    );
    if (pending === undefined) return;
    queryClient.setQueryData<GetSandboxResponse>(
      key,
      create(GetSandboxResponseSchema, { sandbox: pending }),
    );
    // Cancel an older detail read that can still finish with the old state.
    void queryClient.refetchQueries({ queryKey: key, exact: true });
  }, [organizationId, sandboxId, queryClient, transport]);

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
  // so fall back to the device id for any blank name. A terminal lookup
  // failure drops a cached name, because React Query keeps the last data next
  // to the error while the device is gone or no longer visible to the caller.
  const deviceName = isTerminalError(device.error)
    ? undefined
    : device.data?.device?.name;
  const ended = sandboxEnded(s);
  const deadlines = deadlineTexts(s, i18n);
  // A sandbox that ended elsewhere has no Delete action, so an open
  // confirmation closes with it.
  if (ended && confirmDelete) {
    setConfirmDelete(false);
  }
  // Reads this sandbox once, without reusing a request that started before
  // the call. A failed read resolves to `undefined`.
  async function readSandboxFresh(): Promise<Sandbox | undefined> {
    const options = createQueryOptions(SandboxService.method.getSandbox, ids, {
      transport,
    });
    await queryClient.cancelQueries({
      queryKey: options.queryKey,
      exact: true,
    });
    return queryClient
      .fetchQuery({ ...options, staleTime: 0, retry: false })
      .then(
        (result) => result.sandbox,
        () => undefined,
      );
  }
  // Pause and Resume return `unavailable` when the agent confirmation is not
  // delivered in time, but the dispatched command can still finish. Read the
  // sandbox once to show a state change that has already been stored. The
  // original error stays reported, and no polling starts.
  async function reconcileUnconfirmed() {
    const current = await readSandboxFresh();
    if (current !== undefined && current.state !== s.state) {
      // The sandbox lists show the stale state until they are read again.
      void cancelSandboxLists(organizationId).then(invalidateSandboxLists);
    }
  }
  const act = async <T,>(
    key: readonly unknown[],
    run: () => Promise<T>,
    notify: (response: T) => void,
    onUnavailable?: () => Promise<void>,
  ) => {
    // Guard before React can disable the button, and keep the action pending
    // across a return from the sandbox list while its request and refresh run.
    if (queryClient.isMutating({ mutationKey: key, exact: true }) > 0) {
      return;
    }
    const action = startAction();
    try {
      const response = await run();
      action.reportSuccess();
      notify(response);
    } catch (error) {
      action.reportActionError(error);
      if (
        onUnavailable !== undefined &&
        ConnectError.from(error).code === Code.Unavailable
      ) {
        await onUnavailable();
      }
    }
  };
  // A page action can finish after the user leaves this sandbox page. The
  // notification then links the originating sandbox, so it cannot be mistaken
  // for a change to the sandbox currently shown.
  const notifySandboxAction = (type: "success" | "info", key: MessageKey) => {
    const message = latestT(key);
    if (isCurrentVisit()) {
      if (type === "success") toast.success(message);
      else toast.info(message);
      return;
    }
    // The toast can outlive this product mount and render in another
    // product's ToastRegion, so its content must not use this router's
    // context. The mounted path is captured now for the plain link.
    const href = mountedPath(
      routePath({ id: RouteId.Sandbox, organizationId, sandboxId }),
      mount,
    );
    const options = {
      description: (
        <a href={href}>
          {latestT("sandbox.title")} <ShortId id={sandboxId} />
        </a>
      ),
    };
    if (type === "success") toast.success(message, options);
    else toast.info(message, options);
  };
  async function confirmDeleteSandbox() {
    // A refresh can reach the cache before React renders it and closes the
    // confirmation. Deleting an ended sandbox changes nothing and is still a
    // metered request, so send none.
    const cached = queryClient.getQueryData<GetSandboxResponse>(
      createQueryOptions(SandboxService.method.getSandbox, ids, { transport })
        .queryKey,
    )?.sandbox;
    if (cached !== undefined && sandboxEnded(cached)) return;
    try {
      await remove.mutateAsync(ids);
    } catch (error) {
      if (ConnectError.from(error).code !== Code.DeadlineExceeded) throw error;

      // The server can commit the delete before its wait reaches the deadline.
      // Read this sandbox without reusing a request started before the deadline.
      const current = await readSandboxFresh();
      // An offline device reports a pending delete as `UNREACHABLE`, with
      // `DELETING` as the last known state.
      const pending =
        current?.state === SandboxState.DELETING ||
        (current?.state === SandboxState.UNREACHABLE &&
          current.lastKnownState === SandboxState.DELETING);
      const ended = current !== undefined && sandboxEnded(current);
      if (pending || ended) {
        // The delete took effect, so refresh what the normal success path
        // refreshes. The 10 s query staleness would otherwise keep a list that
        // the user returns to within it, showing the sandbox as running. The
        // detail of this sandbox was just read above, so it stays cached
        // instead of being read a second time.
        void Promise.all([
          cancelSandboxLists(organizationId),
          ...(ended
            ? [cancelUncachedDeviceList(queryClient, transport, organizationId)]
            : []),
        ]).then(() => {
          void invalidateServices(queryClient, SnapshotService);
          void invalidateSandboxLists();
          // A pending delete has not freed the device allocation yet; the
          // effect above refreshes the device queries once the polled state
          // settles.
          if (ended) void invalidateServices(queryClient, DeviceService);
        });
        return;
      }
      throw error;
    }
  }

  const copySandboxId = async () => {
    try {
      await navigator.clipboard.writeText(s.sandboxId);
      setCopyFailed(false);
      toast.success(t("secret.copied"));
    } catch {
      setCopyFailed(true);
      toast.error(t("secret.copyFailed"));
    }
  };

  return (
    <>
      {query.error ? <RefreshFailedNotice query={query} /> : null}
      <p className="breadcrumb">
        <Link
          to={routePath({ id: RouteId.Sandboxes, organizationId })}
          aria-label={t("orgShell.goToSandboxes")}
        >
          {t("nav.sandboxes")}
        </Link>
        <span className="muted" aria-hidden="true">
          /
        </span>
        <span className="muted">
          <ShortId id={s.sandboxId} />
        </span>
      </p>
      <PageHeader
        title={t("sandbox.title")}
        description={
          <span className="header-meta-row">
            <ShortId id={s.sandboxId} />
            <SandboxStateBadge
              state={s.state}
              lastKnownState={s.lastKnownState}
            />
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={copySandboxId}
            >
              {t("sandbox.copyId")}
            </Button>
          </span>
        }
        action={
          <div className="actions">
            {s.state === SandboxState.RUNNING ? (
              <Button
                ref={stateActionFocus}
                variant={ButtonVariant.Secondary}
                pendingAnnouncement={t("common.loading")}
                disabled={pausePending || undefined}
                focusableWhenDisabled
                aria-busy={pausePending || undefined}
                onClick={() =>
                  act(
                    pauseKey,
                    () => pause.mutateAsync(ids),
                    ({ sandbox }) => {
                      const paused = sandbox?.state === SandboxState.PAUSED;
                      notifySandboxAction(
                        paused ? "success" : "info",
                        paused ? "sandbox.paused" : "sandbox.pauseRequested",
                      );
                    },
                    reconcileUnconfirmed,
                  )
                }
              >
                {t("sandbox.pause")}
              </Button>
            ) : null}
            {s.state === SandboxState.PAUSED ? (
              <Button
                ref={stateActionFocus}
                pendingAnnouncement={t("common.loading")}
                disabled={resumePending || undefined}
                focusableWhenDisabled
                aria-busy={resumePending || undefined}
                onClick={() =>
                  act(
                    resumeKey,
                    () => resume.mutateAsync(ids),
                    ({ sandbox }) => {
                      const running = sandbox?.state === SandboxState.RUNNING;
                      notifySandboxAction(
                        running ? "success" : "info",
                        running ? "sandbox.running" : "sandbox.resumeRequested",
                      );
                    },
                    reconcileUnconfirmed,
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
                disabled={snapshotPending || undefined}
                focusableWhenDisabled
                aria-busy={snapshotPending || undefined}
                onClick={() =>
                  act(
                    snapshotKey,
                    () => snapshot.mutateAsync(ids),
                    () =>
                      notifySandboxAction("success", "sandbox.snapshotStarted"),
                  )
                }
              >
                {t("sandbox.takeSnapshot")}
              </Button>
            ) : null}
            {!ended ? (
              <Button
                variant={ButtonVariant.Danger}
                onClick={(event) => {
                  setDeleteOpener(event.currentTarget);
                  setConfirmDelete(true);
                }}
              >
                {t("common.delete")}
              </Button>
            ) : null}
          </div>
        }
      />
      {copyFailed ? (
        <p className="muted" role="status">
          {s.sandboxId}
        </p>
      ) : null}
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <div className="detail-cards-grid">
        <section
          className="detail-card"
          aria-labelledby="sandbox-compute-title"
        >
          <h2 id="sandbox-compute-title">{t("sandbox.section.compute")}</h2>
          <dl className="detail-kv">
            {s.endReason !== undefined ? (
              <div className="detail-kv-row">
                <dt>{t("sandbox.details.endReason")}</dt>
                <dd>{enumText(i18n, labels.endReason, s.endReason)}</dd>
              </div>
            ) : null}
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.resources")}</dt>
              <dd>
                {resourcesText(s.resources, i18n, "sandbox.resourcesValue")}
              </dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.guest")}</dt>
              <dd>
                {t("sandbox.guestValue", {
                  guest: enumText(i18n, labels.guestOs, s.guestOs),
                  host: enumText(i18n, labels.hostOs, s.hostOs),
                  arch: enumText(i18n, labels.arch, s.arch),
                })}
              </dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.network")}</dt>
              <dd>{enumText(i18n, labels.network, s.network?.mode ?? 0)}</dd>
            </div>
          </dl>
        </section>
        <section
          className="detail-card"
          aria-labelledby="sandbox-placement-title"
        >
          <h2 id="sandbox-placement-title">{t("sandbox.section.placement")}</h2>
          <dl className="detail-kv">
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.device")}</dt>
              <dd>
                {s.deviceId ? (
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
                ) : (
                  "—"
                )}
              </dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.source")}</dt>
              <dd>
                {sourceText(
                  s,
                  templates.isError ? [] : (templates.data?.templates ?? []),
                  i18n,
                )}
              </dd>
            </div>
            {s.source?.source.case !== undefined &&
            s.source.source.case !== "baseImage" &&
            s.restorePath !== 0 ? (
              <div className="detail-kv-row">
                <dt>{t("sandbox.details.restoreOutcome")}</dt>
                <dd>{enumText(i18n, labels.restorePath, s.restorePath)}</dd>
              </div>
            ) : null}
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.created")}</dt>
              <dd>{formatTime(s.createTime, lang)}</dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.idleTtl")}</dt>
              <dd>{formatDuration(s.idleTtl, i18n)}</dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.maxTtl")}</dt>
              <dd>{maxTtlText(s, i18n)}</dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.idleDeadline")}</dt>
              <dd>
                <DeadlineValue value={deadlines.idle} />
              </dd>
            </div>
            <div className="detail-kv-row">
              <dt>{t("sandbox.details.maxDeadline")}</dt>
              <dd>
                <DeadlineValue value={deadlines.max} />
              </dd>
            </div>
          </dl>
        </section>
      </div>
      <section className="detail-card" aria-labelledby="sandbox-labels-title">
        <h2 id="sandbox-labels-title">{t("sandbox.details.labels")}</h2>
        <div className="detail">
          <LabelList labels={s.labels} />
        </div>
      </section>
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t("sandbox.deleteDialog.title", { id: ids.sandboxId })}
        description={t("sandbox.deleteDialog.description")}
        confirmLabel={t("sandbox.deleteDialog.confirm")}
        onClosed={openerRemovalFocus.closed}
        onConfirm={async (opening) => {
          await confirmDeleteSandbox();
          // A request of a dismissed opening leaves the focus where the SDK
          // returned it.
          if (opening.isCurrent()) openerRemovalFocus.watch(deleteOpener);
        }}
      />
    </>
  );
}
