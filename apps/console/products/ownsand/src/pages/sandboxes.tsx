// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import {
  hashKey,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { TextField } from "delino-ui/text-field";
import { BillingPhase } from "@delino/ownsand-protos/v1/billing_pb";
import { DeviceState, SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  type Sandbox,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  invalidateServices,
  POLL_INTERVAL_MS,
  sandboxEnded,
  sandboxSettling,
} from "../api.ts";
import {
  BILLING_SECTION_TITLE_ID,
  billingBlocksCreation,
  useOrganizationBilling,
} from "../components/billing.tsx";
import { useShowMoreFocus } from "../components/focus.ts";
import { useOrg } from "../components/shell.tsx";
import {
  DeadlineValue,
  Empty,
  ErrorNotice,
  ListNoun,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  SandboxStateBadge,
  ShortId,
  TableRegion,
  isTerminalError,
  shortIdText,
} from "../components/ui.tsx";
import { cancelUncachedDeviceList, useDevices } from "../devices.ts";
import {
  deadlineTexts,
  deviceSelectLabels,
  formatMib,
  formatPlainNumber,
  labels,
} from "../format.ts";
import { useI18n } from "../i18n.ts";
import {
  markContinuationRejections,
  refetchUnlessRetryableOrRepeated,
  rejectedContinuationError,
  rejectedContinuationOf,
  repeatedContinuationError,
} from "../pagination.ts";
import {
  hasRepeatedContinuation,
  nextPageTokenUnlessRepeated,
  uniqueRows,
} from "../../../../src/shared/pagination.ts";
import { can, Permission } from "../roles.ts";
import { Link, RouteId, routePath } from "../router.tsx";
import { ALL, useSandboxFilters } from "../sandbox-filters.tsx";
import { enumText, type Text } from "../text.ts";
import { CreateSandboxDialog } from "../components/create-sandbox-dialog.tsx";
import { DeviceListNotice } from "../components/device-list-notice.tsx";

/** Route `sandboxes`: the sandbox list with filters and creation. */
export function SandboxesPage() {
  const { organizationId, name: orgName, role } = useOrg();
  const i18n = useI18n();
  const { t, lang } = i18n;
  const queryClient = useQueryClient();
  const billingPhase = useOrganizationBilling(organizationId)?.phase;
  const billingAllowsCreation = billingPhase === BillingPhase.ALLOWED;
  // Kept above the routes, so returning to the list restores the filters.
  const [filters, changeFilters] = useSandboxFilters(organizationId);
  // `missing` becomes true once a complete inventory omits the selected device.
  // It stays true across later pending, partial or failed inventory reads until
  // the inventory lists the device again or the user changes the filter.
  // The saved "Show ended sandboxes" preference applies only under All states.
  const { state, search, device: deviceFilter, includeEnded } = filters;
  const [creating, setCreating] = useState(false);
  const deviceList = useDevices(organizationId);
  const { devices } = deviceList;
  const deviceNames = useMemo(
    () => new Map(devices.map((d) => [d.deviceId, d.name])),
    [devices],
  );
  // The filter shows the name alone, so devices with the same name need the
  // ID in their option text. It also reserves the localized All devices label
  // for the unrestricted filter option.
  const allDevicesLabel = t("sandboxes.filters.allDevices");
  const filterLabels = useMemo(
    () =>
      deviceSelectLabels(
        devices.map((d) => ({ deviceId: d.deviceId, label: d.name })),
        [allDevicesLabel],
      ),
    [allDevicesLabel, devices],
  );
  const deviceId = deviceFilter?.id;
  const deviceName =
    deviceId === undefined ? undefined : deviceNames.get(deviceId);
  // Keep the last name shown for the selected device across inventory refreshes.
  // Only a complete inventory can establish absence, and only a listed device
  // clears it: pending, partial and failed reads leave the flag unchanged.
  if (deviceFilter) {
    const listed = deviceNames.has(deviceFilter.id);
    const missing = listed
      ? false
      : deviceFilter.missing || deviceList.isComplete;
    const name = deviceName ?? deviceFilter.name;
    if (name !== deviceFilter.name || missing !== deviceFilter.missing) {
      changeFilters({ device: { id: deviceFilter.id, name, missing } });
    }
  }
  // The status uses the same distinct labels as the filter options, so an
  // omitted device that shares a name with a listed device or the All devices
  // option also shows its ID.
  const missingDeviceLabel = useMemo(() => {
    if (deviceFilter?.missing !== true) return undefined;
    const label = deviceFilter.name || deviceFilter.id;
    return deviceSelectLabels(
      [
        ...devices.map((d) => ({ deviceId: d.deviceId, label: d.name })),
        { deviceId: deviceFilter.id, label },
      ],
      [allDevicesLabel],
    ).get(deviceFilter.id);
  }, [allDevicesLabel, deviceFilter, devices]);
  // An explicit state decides whether ended sandboxes show: DELETED and FAILED
  // select only ended rows, and any other state selects none. Only All states
  // lets the saved preference decide, so the request sends it only there.
  const explicitState =
    state === ALL ? undefined : (Number(state) as SandboxState);
  const stateIsEnded =
    explicitState === SandboxState.DELETED ||
    explicitState === SandboxState.FAILED;
  const effectiveIncludeEnded =
    explicitState === undefined ? includeEnded : stateIsEnded;
  const transport = useTransport();
  const baseListOptions = createInfiniteQueryOptions(
    SandboxService.method.listSandboxes,
    {
      organizationId,
      pageSize: 50,
      pageToken: "",
      state: explicitState,
      deviceId,
      includeEnded: explicitState === undefined ? includeEnded : false,
    },
    {
      transport,
      pageParamKey: "pageToken",
      // A token that the chain already used ends paging, so **Show more**
      // never sends it again (see `repeatedContinuation` below).
      getNextPageParam: nextPageTokenUnlessRepeated,
    },
  );
  const listOptions = {
    ...baseListOptions,
    queryFn: markContinuationRejections(
      baseListOptions.queryFn,
      baseListOptions.initialPageParam,
    ),
  };
  const list = useInfiniteQuery({
    ...listOptions,
    refetchOnWindowFocus: refetchUnlessRetryableOrRepeated,
    refetchOnReconnect: refetchUnlessRetryableOrRepeated,
    refetchInterval: (query) => {
      // A terminal error (not found, permission denied, unauthenticated)
      // cannot clear on its own, so stale settling rows must not poll.
      if (isTerminalError(query.state.error)) return false;
      if (!refetchUnlessRetryableOrRepeated(query)) return false;
      return query.state.data?.pages.some((p) =>
        p.sandboxes.some(sandboxSettling),
      )
        ? POLL_INTERVAL_MS
        : false;
    },
  });
  const listKey = hashKey(listOptions.queryKey);
  const { data: listData, isSuccess: listSucceeded } = list;
  const previousDeleting = useRef({ key: listKey, ids: new Set<string>() });
  useEffect(() => {
    if (previousDeleting.current.key !== listKey) {
      previousDeleting.current = { key: listKey, ids: new Set() };
    }
    if (!listSucceeded || listData === undefined) return;

    // A failed refresh can keep stale rows on screen. Only a successful
    // response with an explicit terminal row confirms an allocation change.
    const before = previousDeleting.current.ids;
    const deleting = new Set<string>();
    let settled = false;
    for (const page of listData.pages) {
      for (const sandbox of page.sandboxes) {
        if (sandbox.state === SandboxState.DELETING) {
          deleting.add(sandbox.sandboxId);
        } else if (before.has(sandbox.sandboxId) && sandboxEnded(sandbox)) {
          settled = true;
        }
      }
    }
    previousDeleting.current.ids = deleting;
    if (settled) {
      void cancelUncachedDeviceList(
        queryClient,
        transport,
        organizationId,
      ).then(() => invalidateServices(queryClient, DeviceService));
    }
  }, [
    listData,
    listKey,
    listSucceeded,
    organizationId,
    queryClient,
    transport,
  ]);

  const pendingNextPages = useRef(new Set<string>());
  // A continuation response can repeat rows from an earlier page, for example
  // when it repeats the page and its token. Count and list each row once.
  const sandboxes = uniqueRows(
    list.data?.pages,
    (page) => page.sandboxes,
    (s) => s.sandboxId,
  );
  const idLabels = sandboxIdLabels(sandboxes);
  const normalizedSearch = foldCase(search.trim());
  const displaySearch = foldCase(displayWhitespace(search));
  const visibleSandboxes =
    normalizedSearch === ""
      ? sandboxes
      : sandboxes.filter((s) => {
          if (foldCase(s.sandboxId).includes(normalizedSearch)) return true;
          if (foldCase(shortIdText(s.sandboxId)).includes(normalizedSearch)) {
            return true;
          }
          if (foldCase(s.deviceId).includes(normalizedSearch)) return true;
          const dName = deviceNames.get(s.deviceId);
          if (dName && foldCase(dName).includes(normalizedSearch)) {
            return true;
          }
          return Object.entries(s.labels).some(
            ([k, v]) =>
              foldCase(displayWhitespace(labelText(k, v))).includes(
                displaySearch,
              ) ||
              foldCase(`${k}=${v}`).includes(normalizedSearch) ||
              foldCase(k).includes(normalizedSearch) ||
              foldCase(v).includes(normalizedSearch),
          );
        });
  const onlineDeviceCount = devices.filter(
    (d) => d.state === DeviceState.ONLINE,
  ).length;
  const runningCount = sandboxes.filter(
    (s) => s.state === SandboxState.RUNNING,
  ).length;
  const pausedCount = sandboxes.filter(
    (s) => s.state === SandboxState.PAUSED,
  ).length;
  const startingCount = sandboxes.filter(
    (s) => s.state === SandboxState.CREATING,
  ).length;
  const activeVcpus = sandboxes.reduce(
    (sum, s) =>
      s.state === SandboxState.RUNNING || s.state === SandboxState.CREATING
        ? sum + (s.resources?.vcpuCount ?? 0)
        : sum,
    0,
  );
  // A rejected `page_token` fails the same way on every retry, so Show more
  // gives way to a restart from the first page. The loaded rows stay until the
  // restart succeeds.
  const rejection = rejectedContinuationOf(list);
  const restartRejectedList = () => list.refetch({ cancelRefetch: false });
  // A successful response can repeat a token that the chain already used. The
  // query then offers no next page, so the list keeps its rows, hides **Show
  // more** and offers a restart from the first page, like a rejected token.
  const repeatedContinuation = hasRepeatedContinuation(list.data);
  // A failed "Show more" request is not a failed refresh of the list: the
  // loaded rows stay, and the error and its retry sit next to the button
  // (`QueryBoundary` would offer `refetch`, which reads the first page again
  // and never requests the failed continuation token). A terminal error
  // (`not_found`, `permission_denied`, `unauthenticated`) still takes the
  // boundary's full-error path, like every other list.
  const nextPageFailed =
    list.isFetchNextPageError && !isTerminalError(list.error);
  // The query keeps the rejected error while the restart is in flight.
  const rejectionShown = rejection !== null && !isTerminalError(list.error);
  const repeatedShown = repeatedContinuation && !isTerminalError(list.error);
  // List statistics summarize only loaded pages. A rejected or repeated
  // continuation also leaves the inventory incomplete after hiding Show more.
  const statisticsPartial =
    list.hasNextPage || rejection !== null || repeatedContinuation;
  // Search filters only the loaded rows. While another page is not loaded (not
  // requested yet, failed or rejected) or a repeated token ended paging, a
  // missing match says nothing about the rest of the list.
  const searchPartial =
    normalizedSearch !== "" &&
    (list.hasNextPage || rejection !== null || repeatedContinuation);
  // A rejected or repeated token leaves the loaded list incomplete after
  // hiding **Show more**, until a restart from the first page succeeds.
  const incompletePages = {
    isIncomplete: rejectionShown || repeatedShown,
    isLoadingMore: false,
    loadMoreError: rejectionShown
      ? rejectedContinuationError
      : repeatedShown
        ? repeatedContinuationError
        : null,
    retryLoadMore: restartRejectedList,
  };
  const listRef = useRef<HTMLTableElement>(null);
  const paginationRef = useRef<HTMLDivElement>(null);
  const moreFocus = useShowMoreFocus({
    listRef,
    wrapperRef: paginationRef,
    rows: visibleSandboxes.length,
    loading: list.isFetchingNextPage,
    failed:
      rejectionShown ||
      repeatedShown ||
      (nextPageFailed && !list.isFetchingNextPage),
  });

  async function requestNextPage() {
    const pending = pendingNextPages.current;
    if (pending.has(listKey)) return;

    // Supersede a background refresh. Guard the continuation before React
    // can mark the button disabled, and hold the guard for this query until
    // it settles.
    moreFocus.start();
    pending.add(listKey);
    try {
      await list.fetchNextPage({ cancelRefetch: true });
    } finally {
      pending.delete(listKey);
      moreFocus.finish();
    }
  }
  const boundaryQuery = {
    data: list.data,
    error:
      nextPageFailed || (rejection !== null && list.error === rejection)
        ? null
        : list.error,
    isPending: list.isPending,
    isFetching: list.isFetching,
    refetch: list.refetch,
  };
  const emptyDescription = billingAllowsCreation
    ? "sandboxes.empty.description"
    : billingBlocksCreation(billingPhase)
      ? "sandboxes.empty.billingRestricted"
      : "sandboxes.empty.filtersOnly";

  return (
    <>
      <PageHeader
        title={t("sandboxes.title")}
        description={t("sandboxes.description")}
        action={
          <Button onClick={() => setCreating(true)}>
            {t("sandboxes.create")}
          </Button>
        }
      />
      {!deviceList.boundary.isPending && !deviceList.boundary.error ? (
        <div className="status-strip">
          <span className="status-strip-copy">
            <strong>{orgName}</strong>
            <span className="muted" aria-hidden="true">
              ·
            </span>
            <span className="muted">
              {i18n.plural(
                "sandboxes.status.devicesOnline",
                onlineDeviceCount,
                { count: formatPlainNumber(onlineDeviceCount, lang) },
              )}
            </span>
          </span>
          <div className="actions">
            {can(role, Permission.ViewBilling) ? (
              <Link
                to={`${routePath({ id: RouteId.Settings, organizationId })}?tab=billing`}
                revealId={BILLING_SECTION_TITLE_ID}
              >
                {t("sandboxes.status.viewBilling")} →
              </Link>
            ) : null}
          </div>
        </div>
      ) : null}
      {!list.isPending &&
      (!list.error || nextPageFailed || rejectionShown || repeatedShown) &&
      sandboxes.length > 0 ? (
        <div className="kpi-strip">
          {statisticsPartial ? (
            <div className="muted search-partial-status" role="status">
              {t("sandboxes.kpi.partial")}
            </div>
          ) : null}
          <StatGrid>
            <StatCard
              label={t("sandboxes.kpi.running")}
              value={formatPlainNumber(runningCount, lang)}
              tone={runningCount > 0 ? StatTone.Success : StatTone.Default}
            />
            <StatCard
              label={t("sandboxes.kpi.paused")}
              value={formatPlainNumber(pausedCount, lang)}
            />
            <StatCard
              label={t("sandboxes.kpi.starting")}
              value={formatPlainNumber(startingCount, lang)}
              tone={startingCount > 0 ? StatTone.Warning : StatTone.Default}
            />
            <StatCard
              label={t("sandboxes.kpi.activeVcpus")}
              value={t("sandboxes.kpi.vcpuUnit", {
                count: formatPlainNumber(activeVcpus, lang),
              })}
              tone={activeVcpus > 0 ? StatTone.Accent : StatTone.Default}
            />
          </StatGrid>
        </div>
      ) : null}
      <div className="filters">
        <div className="filters-search">
          <TextField
            label={t("sandboxes.filters.search")}
            placeholder={t("sandboxes.filters.searchPlaceholder")}
            value={search}
            onValueChange={(value) => changeFilters({ search: value })}
            type="search"
            autoComplete="off"
          />
        </div>
        <Select
          label={t("sandboxes.filters.state")}
          value={state}
          onValueChange={(v) => changeFilters({ state: v ?? ALL })}
        >
          <SelectOption value={ALL}>
            {t("sandboxes.filters.allStates")}
          </SelectOption>
          {Object.values(SandboxState)
            .filter((v): v is SandboxState => typeof v === "number" && v !== 0)
            .map((v) => (
              <SelectOption key={v} value={String(v)}>
                {enumText(i18n, labels.sandboxState, v)}
              </SelectOption>
            ))}
        </Select>
        <Select
          label={t("sandboxes.filters.device")}
          value={deviceId ?? ALL}
          onValueChange={(id) =>
            changeFilters({
              device:
                id === null || id === ALL
                  ? null
                  : { id, name: deviceNames.get(id), missing: false },
            })
          }
        >
          <SelectOption value={ALL}>
            {t("sandboxes.filters.allDevices")}
          </SelectOption>
          {devices.map((d) => (
            <SelectOption key={d.deviceId} value={d.deviceId}>
              {filterLabels.get(d.deviceId)}
            </SelectOption>
          ))}
        </Select>
        <Checkbox
          label={t("sandboxes.filters.showEnded")}
          checked={effectiveIncludeEnded}
          disabled={explicitState !== undefined}
          onCheckedChange={(checked) =>
            changeFilters({ includeEnded: checked === true })
          }
        />
      </div>
      <div className="muted device-filter-status" role="status">
        {missingDeviceLabel
          ? t("sandboxes.filters.deviceMissing", {
              device: missingDeviceLabel,
              allDevices: t("sandboxes.filters.allDevices"),
            })
          : null}
      </div>
      {creating ? null : <DeviceListNotice list={deviceList} />}
      <QueryBoundary query={boundaryQuery} loading={t("sandboxes.loading")}>
        {() => (
          <>
            <div className="muted search-partial-status" role="status">
              {searchPartial ? t("sandboxes.search.partial") : null}
            </div>
            {visibleSandboxes.length === 0 && searchPartial ? (
              <Empty title={t("sandboxes.empty.partialTitle")} />
            ) : visibleSandboxes.length === 0 ? (
              <Empty title={t("sandboxes.empty.title")}>
                {t(emptyDescription)}
                {billingAllowsCreation &&
                deviceList.isComplete &&
                devices.length === 0 &&
                can(role, Permission.ManageEnrollmentTokens) ? (
                  <div className="empty-actions">
                    <Link
                      className="button-link"
                      to={routePath({
                        id: RouteId.EnrollmentTokens,
                        organizationId,
                      })}
                    >
                      {t("devices.add")}
                    </Link>
                  </div>
                ) : null}
              </Empty>
            ) : (
              <TableRegion label={t("sandboxes.table.label")}>
                <table ref={listRef} className="table table-responsive-cards">
                  <thead>
                    <tr>
                      <th scope="col">{t("sandboxes.table.sandbox")}</th>
                      <th scope="col">{t("sandboxes.table.state")}</th>
                      <th scope="col">{t("sandboxes.table.device")}</th>
                      <th scope="col">{t("sandboxes.table.resources")}</th>
                      <th scope="col">{t("sandboxes.table.idleDeadline")}</th>
                      <th scope="col">{t("sandboxes.table.maxDeadline")}</th>
                      <th scope="col">{t("sandboxes.table.labels")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleSandboxes.map((s) => (
                      <SandboxRow
                        key={s.sandboxId}
                        sandbox={s}
                        organizationId={organizationId}
                        deviceName={filterLabels.get(s.deviceId)}
                        idLabel={
                          idLabels.get(s.sandboxId) ?? shortIdText(s.sandboxId)
                        }
                      />
                    ))}
                  </tbody>
                </table>
              </TableRegion>
            )}
            <div ref={paginationRef}>
              {rejectionShown || repeatedShown ? (
                <MorePagesNotice
                  noun={ListNoun.Sandboxes}
                  pages={incompletePages}
                />
              ) : nextPageFailed && !list.isFetchingNextPage ? (
                <ErrorNotice error={list.error} onRetry={requestNextPage} />
              ) : null}
              {list.hasNextPage && !rejectionShown ? (
                <div className="pagination-actions">
                  <Button
                    variant={ButtonVariant.Secondary}
                    disabled={list.isFetchingNextPage}
                    focusableWhenDisabled={list.isFetchingNextPage}
                    pendingAnnouncement={t("common.loading")}
                    onClick={requestNextPage}
                  >
                    {t("common.showMore")}
                  </Button>
                </div>
              ) : null}
            </div>
          </>
        )}
      </QueryBoundary>
      <CreateSandboxDialog
        open={creating}
        onOpenChange={setCreating}
        deviceList={deviceList}
      />
    </>
  );
}

/**
 * The resources of a sandbox in one line, for example
 * `2 vCPU · 4 GiB · 20 GiB disk`. `key` selects the wording; its
 * placeholders are `vcpu`, `memory` and `disk`.
 */
export function resourcesText(
  resources: Sandbox["resources"],
  text: Text,
  key:
    | "sandboxes.resourcesValue"
    | "sandbox.resourcesValue" = "sandboxes.resourcesValue",
): string {
  if (resources === undefined) return "—";
  return text.t(key, {
    vcpu: formatPlainNumber(resources.vcpuCount, text.lang),
    memory: formatMib(resources.memoryMib, text.lang),
    disk: formatPlainNumber(resources.diskGib, text.lang),
  });
}

/**
 * The ID text of each row in the sandbox list, keyed by sandbox ID. The
 * shortened ID text is unique in most lists. When two or more loaded rows
 * shorten to the same text, each of them shows its full ID instead, so its
 * visible and accessible link name stays distinct.
 */
function sandboxIdLabels(
  sandboxes: readonly Sandbox[],
): ReadonlyMap<string, string> {
  const shortIdCounts = new Map<string, number>();
  for (const { sandboxId } of sandboxes) {
    const shortId = shortIdText(sandboxId);
    shortIdCounts.set(shortId, (shortIdCounts.get(shortId) ?? 0) + 1);
  }
  return new Map(
    sandboxes.map(({ sandboxId }) => {
      const shortId = shortIdText(sandboxId);
      return [
        sandboxId,
        shortIdCounts.get(shortId) === 1 ? shortId : sandboxId,
      ];
    }),
  );
}

function SandboxRow({
  sandbox: s,
  organizationId,
  deviceName,
  idLabel,
}: {
  sandbox: Sandbox;
  organizationId: string;
  deviceName: string | undefined;
  idLabel: string;
}) {
  const i18n = useI18n();
  const { t } = i18n;
  const deadlines = deadlineTexts(s, i18n);
  return (
    <tr>
      <td data-card-slot="title">
        <Link
          className="resource-card-link"
          to={routePath({
            id: RouteId.Sandbox,
            organizationId,
            sandboxId: s.sandboxId,
          })}
        >
          {idLabel === shortIdText(s.sandboxId) ? (
            <ShortId id={s.sandboxId} />
          ) : (
            <code className="id-full">{idLabel}</code>
          )}
        </Link>
      </td>
      <td data-card-slot="status">
        <SandboxStateBadge state={s.state} lastKnownState={s.lastKnownState} />
      </td>
      <td data-card-slot="meta" data-label={t("sandboxes.table.device")}>
        {s.deviceId ? (deviceName ?? <ShortId id={s.deviceId} />) : "—"}
      </td>
      <td data-card-slot="meta" data-label={t("sandboxes.table.resources")}>
        {resourcesText(s.resources, i18n)}
      </td>
      <td data-card-slot="meta" data-label={t("sandboxes.table.idleDeadline")}>
        <DeadlineValue value={deadlines.idle} />
      </td>
      <td data-card-slot="meta" data-label={t("sandboxes.table.maxDeadline")}>
        <DeadlineValue value={deadlines.max} />
      </td>
      <td
        className="wrap"
        data-card-slot="full-separated"
        data-label={t("sandboxes.table.labels")}
      >
        <LabelList labels={s.labels} />
      </td>
    </tr>
  );
}

export function LabelList({
  labels: values,
}: {
  labels: Record<string, string>;
}) {
  const { t } = useI18n();
  const entries = Object.entries(values);
  if (entries.length === 0)
    return <span className="muted">{t("sandboxes.labels.none")}</span>;
  return (
    <ul className="labels" aria-label={t("sandboxes.labels.list")}>
      {entries.map(([k, v]) => (
        <li key={k}>
          <Badge>{labelText(k, v)}</Badge>
        </li>
      ))}
    </ul>
  );
}

/** Keep the key/value separator distinct from literal equals signs in labels. */
function escapeLabelPart(value: string): string {
  return value.replaceAll("\\", "\\\\").replaceAll("=", "\\=");
}

function labelText(key: string, value: string): string {
  return `${escapeLabelPart(key)}=${escapeLabelPart(value)}`;
}

/**
 * Collapse white space as the browser renders a label badge, so a label
 * copied from the list matches the search text.
 */
function displayWhitespace(text: string): string {
  return text.replace(/[ \t\n\r\f]+/g, " ").trim();
}

/**
 * Fold text for case-insensitive search. Lowercasing then uppercasing
 * approximates Unicode case folding, so `Straße` matches `STRASSE` and
 * `Fußball` matches `FUSSBALL`, including the uppercase `ẞ`. The dotless `ı`
 * stays out of the conversion because it uppercases to `I` and would then
 * match an ASCII `i`, which Unicode case folding keeps distinct. Lowercasing
 * maps a Greek final sigma (`ς`) and a medial sigma (`σ`) to different
 * characters, but uppercasing maps both to `Σ`, so `ΤΕΣ` and `τεσ` match
 * inside `ΤΕΣΤ`.
 */
function foldCase(text: string): string {
  if (!text.includes("\u0131")) return text.toLowerCase().toUpperCase();
  return text
    .split("\u0131")
    .map((part) => part.toLowerCase().toUpperCase())
    .join("\u0131");
}
