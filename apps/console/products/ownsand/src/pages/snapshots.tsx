// SPDX-License-Identifier: Apache-2.0
import { useMutation, useTransport } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Snapshot,
  SnapshotService,
  type Template,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { type RefObject, useLayoutEffect, useRef, useState } from "react";
import { invalidateServices } from "../api.ts";
import { keepRowFocus, useOpenerRemovalFocus } from "../components/focus.ts";
import { useOrg } from "../components/shell.tsx";
import {
  type BoundaryQuery,
  ConfirmDialog,
  Empty,
  ErrorNotice,
  FormDialog,
  ListNoun,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  showsFullError,
  ShortId,
  isTerminalError,
  shortIdText,
  useActionSignInNotice,
} from "../components/ui.tsx";
import { formatBytes, formatTime, labels } from "../format.ts";
import {
  DisplayNameError,
  displayNameError,
  hasControlCharacters,
  MAX_DISPLAY_NAME_BYTES,
} from "../forms.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import { type FollowedPages, cancelUncachedList } from "../pagination.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import {
  LIST_SURFACES,
  applyConfirmedSnapshotExport,
  cacheRulesOutSnapshotDeletion,
  cacheRulesOutTemplateSource,
  snapshotListOptions,
  templateListOptions,
  useSnapshots,
  useTemplates,
} from "../snapshot-lists.ts";
import { collidingTemplateIdLabels } from "../template-labels.ts";
import { enumText, type MessageKey } from "../text.ts";

enum SnapshotsView {
  Snapshots = "snapshots",
  Templates = "templates",
}

function snapshotStateVariant(state: SnapshotState): BadgeVariant {
  switch (state) {
    case SnapshotState.READY:
      return BadgeVariant.Success;
    case SnapshotState.CREATING:
    case SnapshotState.DELETING:
      return BadgeVariant.Warning;
    case SnapshotState.FAILED:
      return BadgeVariant.DangerSubtle;
    default:
      return BadgeVariant.Neutral;
  }
}

function exportStateVariant(state: SnapshotExportState): BadgeVariant {
  switch (state) {
    case SnapshotExportState.EXPORTED:
      return BadgeVariant.AccentSubtle;
    case SnapshotExportState.EXPORTING:
      return BadgeVariant.Warning;
    case SnapshotExportState.EXPORT_FAILED:
      return BadgeVariant.DangerSubtle;
    default:
      return BadgeVariant.Neutral;
  }
}

function snapshotsViewFromSearch(search: string): SnapshotsView {
  return new URLSearchParams(search).get("tab") === SnapshotsView.Templates
    ? SnapshotsView.Templates
    : SnapshotsView.Snapshots;
}

/**
 * The count shown in a tab of the view switcher. A list still loading or
 * hidden by a full error has no confirmed count, so the tab shows `—`
 * instead of reporting it as empty.
 */
function tabCount(list: {
  rows: readonly unknown[];
  boundary: BoundaryQuery<unknown>;
}): string {
  return list.boundary.isPending || showsFullError(list.boundary)
    ? "—"
    : String(list.rows.length);
}

/** Route `snapshots`: snapshots, their export, and templates. */
export function SnapshotsPage() {
  const { organizationId } = useOrg();
  const { search, navigate } = useRouter();
  const view = snapshotsViewFromSearch(search);
  const { signInError, startAction } = useActionSignInNotice();
  const i18n = useI18n();
  const { t, lang } = i18n;
  // Feedback after an awaited request uses the language active at that time.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const refresh = () => {
    void invalidateServices(queryClient, SnapshotService);
  };
  // Invalidation reuses a pending fetch that has no cached data, so a list read
  // that started before the write could still cache its older result. Cancel
  // those uncached reads first. Cached lists keep their pages.
  const refreshAfterWrite = (
    submittedOrganizationId: string | undefined,
    lists: "snapshots" | "templates",
  ) => {
    if (submittedOrganizationId === undefined) {
      refresh();
      return;
    }
    const listOptions =
      lists === "snapshots" ? snapshotListOptions : templateListOptions;
    void Promise.all(
      LIST_SURFACES.map((surface) =>
        cancelUncachedList(
          queryClient,
          listOptions(transport, submittedOrganizationId, surface).queryKey,
        ),
      ),
    ).then(refresh);
  };
  const snapshots = useSnapshots(organizationId, "management");
  const templates = useTemplates(organizationId, "management");
  const exportSnapshot = useMutation(SnapshotService.method.exportSnapshot, {
    onSuccess: ({ snapshot }, { organizationId: submittedOrganizationId }) => {
      if (snapshot !== undefined && submittedOrganizationId !== undefined) {
        applyConfirmedSnapshotExport(
          queryClient,
          transport,
          submittedOrganizationId,
          snapshot,
        );
      }
      return refreshAfterWrite(submittedOrganizationId, "snapshots");
    },
  });
  const deleteSnapshot = useMutation(SnapshotService.method.deleteSnapshot, {
    onSuccess: (_, { organizationId: submittedOrganizationId }) =>
      refreshAfterWrite(submittedOrganizationId, "snapshots"),
  });
  const createTemplate = useMutation(SnapshotService.method.createTemplate, {
    onSuccess: (_, { organizationId: submittedOrganizationId }) =>
      refreshAfterWrite(submittedOrganizationId, "templates"),
  });
  const deleteTemplate = useMutation(SnapshotService.method.deleteTemplate, {
    onSuccess: (_, { organizationId: submittedOrganizationId }) =>
      refreshAfterWrite(submittedOrganizationId, "templates"),
  });
  const [templateFrom, setTemplateFrom] = useState<{
    snapshotId: string;
    unavailable: boolean;
  }>();
  const [templateName, setTemplateName] = useState("");
  const [templateNameError, setTemplateNameError] =
    useState<DisplayNameError>();
  const [deletingSnapshot, setDeletingSnapshot] = useState<Snapshot>();
  const [deletingTemplate, setDeletingTemplate] = useState<Template>();
  // The template id shown for the template of the open confirmation, or
  // undefined when its name is unique. It is fixed when the dialog opens, so
  // a list refresh after the deletion does not change the title during the
  // dialog exit.
  const [deletingTemplateLabel, setDeletingTemplateLabel] = useState<string>();
  // The Delete button that opened the template confirmation. A deletion whose
  // list refresh finishes after the dialog exit removes that button when the
  // focus already returned to it, so the page heading takes the focus then.
  const [templateOpener, setTemplateOpener] = useState<HTMLElement | null>(
    null,
  );
  // The Delete button that opened the snapshot confirmation. A deletion whose
  // list refresh finishes after the dialog exit removes that button the same
  // way, so the page heading takes the focus then. The snapshot and template
  // confirmations never open together, so both share one watch.
  const [snapshotOpener, setSnapshotOpener] = useState<HTMLElement | null>(
    null,
  );
  const openerRemovalFocus = useOpenerRemovalFocus(organizationId);
  const snapshotListRef = useRef<HTMLUListElement>(null);
  const templateListRef = useRef<HTMLUListElement>(null);

  // A null entry means more than one displayed snapshot has the abbreviation.
  const snapshotIdByAbbreviation = new Map<string, string | null>();
  for (const { snapshotId } of snapshots.rows) {
    const shortId = shortIdText(snapshotId);
    snapshotIdByAbbreviation.set(
      shortId,
      snapshotIdByAbbreviation.has(shortId) ? null : snapshotId,
    );
  }
  const snapshotLabel = (snapshotId: string) => {
    const shortId = shortIdText(snapshotId);
    const knownId = snapshotIdByAbbreviation.get(shortId);
    return knownId === undefined || knownId === snapshotId
      ? shortId
      : snapshotId;
  };

  // Distinct source sandboxes can repeat across loaded snapshots. Only two or
  // more distinct sandbox IDs with the same abbreviation need the full ID.
  const sourceSandboxShortIdCounts = new Map<string, number>();
  for (const sourceSandboxId of new Set(
    snapshots.rows.map((row) => row.sourceSandboxId),
  )) {
    const shortId = shortIdText(sourceSandboxId);
    sourceSandboxShortIdCounts.set(
      shortId,
      (sourceSandboxShortIdCounts.get(shortId) ?? 0) + 1,
    );
  }
  const sourceSandboxLabel = (sourceSandboxId: string) => {
    const shortId = shortIdText(sourceSandboxId);
    return sourceSandboxShortIdCounts.get(shortId) === 1
      ? shortId
      : sourceSandboxId;
  };

  // Only templates whose names look the same as another name show their id.
  const templateIdLabels = collidingTemplateIdLabels(templates.rows);

  const terminalSnapshotError = isTerminalError(snapshots.boundary.error);
  const sourceSnapshot = templateFrom
    ? snapshots.rows.find((row) => row.snapshotId === templateFrom.snapshotId)
    : undefined;
  // A missing row only confirms unavailability after a complete read.
  const sourceUnavailable = sourceSnapshot
    ? sourceSnapshot.state !== SnapshotState.READY
    : snapshots.isComplete || templateFrom?.unavailable === true;
  // The form identifies its source snapshot throughout, including while the
  // list refreshes or the source becomes unavailable.
  const selectedSourceLabel = templateFrom
    ? snapshotLabel(templateFrom.snapshotId)
    : undefined;

  // An open action belongs to its list. Discard it when access to that list ends.
  if (terminalSnapshotError) {
    if (templateFrom) {
      setTemplateFrom(undefined);
      setTemplateName("");
      setTemplateNameError(undefined);
    }
  } else if (templateFrom && templateFrom.unavailable !== sourceUnavailable) {
    setTemplateFrom({ ...templateFrom, unavailable: sourceUnavailable });
  }
  if (
    deletingSnapshot &&
    (terminalSnapshotError ||
      (snapshots.isComplete &&
        !snapshots.rows.some(
          ({ snapshotId }) => snapshotId === deletingSnapshot.snapshotId,
        )))
  ) {
    setDeletingSnapshot(undefined);
  }
  if (deletingTemplate && isTerminalError(templates.boundary.error)) {
    setDeletingTemplate(undefined);
  }

  return (
    <>
      <PageHeader
        title={t("snapshots.title")}
        description={t("snapshots.description")}
      />
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <div className="subnav-bar">
        <SegmentedControl
          className="subnav-control"
          aria-label={t("snapshots.view")}
          value={view}
          onValueChange={(next) => {
            if (
              next === SnapshotsView.Snapshots ||
              next === SnapshotsView.Templates
            ) {
              const base = routePath({
                id: RouteId.Snapshots,
                organizationId,
              });
              const params = new URLSearchParams(search);
              if (next === SnapshotsView.Snapshots) {
                params.delete("tab");
              } else {
                params.set("tab", next);
              }
              const query = params.toString();
              navigate(query ? `${base}?${query}` : base, { replace: true });
            }
          }}
        >
          <SegmentedControlItem value={SnapshotsView.Snapshots}>
            {`${t("snapshots.title")} (${tabCount(snapshots)})`}
          </SegmentedControlItem>
          <SegmentedControlItem value={SnapshotsView.Templates}>
            {`${t("templates.title")} (${tabCount(templates)})`}
          </SegmentedControlItem>
        </SegmentedControl>
      </div>
      {view === SnapshotsView.Snapshots ? (
        <>
          <QueryBoundary
            query={snapshots.boundary}
            loading={t("snapshots.loading")}
          >
            {() =>
              snapshots.rows.length === 0 ? (
                <Empty title={t("snapshots.empty.title")}>
                  {t("snapshots.empty.description")}
                </Empty>
              ) : (
                <ul
                  ref={snapshotListRef}
                  className="list"
                  aria-label={t("snapshots.list")}
                >
                  {snapshots.rows.map((s) => {
                    const displayId = snapshotLabel(s.snapshotId);
                    const exportable =
                      s.state === SnapshotState.READY &&
                      (s.exportState === SnapshotExportState.NOT_EXPORTED ||
                        s.exportState === SnapshotExportState.EXPORT_FAILED);
                    return (
                      <li key={s.snapshotId} className="list-row snapshot-row">
                        <div className="list-main">
                          <span className="list-title list-title-row">
                            {displayId === shortIdText(s.snapshotId) ? (
                              <ShortId id={s.snapshotId} />
                            ) : (
                              <code>{displayId}</code>
                            )}
                            <Badge variant={snapshotStateVariant(s.state)}>
                              {enumText(i18n, labels.snapshotState, s.state)}
                            </Badge>
                            <Badge variant={exportStateVariant(s.exportState)}>
                              {enumText(
                                i18n,
                                labels.exportState,
                                s.exportState,
                              )}
                            </Badge>
                          </span>
                          <span className="muted">
                            {i18n.rich(
                              s.hasMemoryState
                                ? "snapshots.rowDetailsWithMemory"
                                : "snapshots.rowDetails",
                              {
                                os: enumText(i18n, labels.guestOs, s.guestOs),
                                size: formatBytes(s.sizeBytes, lang),
                                sandbox: (
                                  <Link
                                    to={routePath({
                                      id: RouteId.Sandbox,
                                      organizationId,
                                      sandboxId: s.sourceSandboxId,
                                    })}
                                  >
                                    {sourceSandboxLabel(s.sourceSandboxId) ===
                                    shortIdText(s.sourceSandboxId) ? (
                                      <ShortId id={s.sourceSandboxId} />
                                    ) : (
                                      <code className="id-full">
                                        {s.sourceSandboxId}
                                      </code>
                                    )}
                                  </Link>
                                ),
                                time: formatTime(s.createTime, lang),
                              },
                            )}
                          </span>
                        </div>
                        <div className="list-actions">
                          {exportable ? (
                            <Button
                              ref={keepRowFocus}
                              variant={ButtonVariant.Secondary}
                              size={ButtonSize.Small}
                              aria-label={t("snapshots.exportNamed", {
                                id: displayId,
                              })}
                              pendingAnnouncement={t("common.loading")}
                              onClick={async () => {
                                const action = startAction();
                                try {
                                  const { snapshot } =
                                    await exportSnapshot.mutateAsync({
                                      organizationId,
                                      snapshotId: s.snapshotId,
                                    });
                                  action.reportSuccess();
                                  toast.success(
                                    latestT(
                                      snapshot?.exportState ===
                                        SnapshotExportState.EXPORTED
                                        ? "snapshots.exportAlreadyComplete"
                                        : "snapshots.exportStarted",
                                    ),
                                  );
                                } catch (error) {
                                  action.reportActionError(error);
                                }
                              }}
                            >
                              {t("snapshots.export")}
                            </Button>
                          ) : null}
                          {s.state === SnapshotState.READY ? (
                            <Button
                              data-row-focus
                              variant={ButtonVariant.Secondary}
                              size={ButtonSize.Small}
                              aria-label={t("snapshots.makeTemplateNamed", {
                                id: displayId,
                              })}
                              onClick={() =>
                                setTemplateFrom({
                                  snapshotId: s.snapshotId,
                                  unavailable: false,
                                })
                              }
                            >
                              {t("snapshots.makeTemplate")}
                            </Button>
                          ) : null}
                          <Button
                            variant={ButtonVariant.Danger}
                            size={ButtonSize.Small}
                            aria-label={t("snapshots.deleteNamed", {
                              id: displayId,
                            })}
                            onClick={(event) => {
                              setSnapshotOpener(event.currentTarget);
                              setDeletingSnapshot(s);
                            }}
                          >
                            {t("common.delete")}
                          </Button>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )
            }
          </QueryBoundary>
          <ShowMore
            noun={ListNoun.Snapshots}
            list={snapshots}
            listRef={snapshotListRef}
          />
        </>
      ) : (
        <section className="section" aria-labelledby="templates-title">
          <h2 id="templates-title">{t("templates.title")}</h2>
          <QueryBoundary
            query={templates.boundary}
            loading={t("templates.loading")}
          >
            {() =>
              templates.rows.length === 0 ? (
                <Empty title={t("templates.empty.title")}>
                  {t("templates.empty.description")}
                </Empty>
              ) : (
                <ul
                  ref={templateListRef}
                  className="list"
                  aria-label={t("templates.list")}
                >
                  {templates.rows.map((template) => {
                    const label = templateIdLabels.get(template.templateId);
                    const sourceSnapshotLabel = snapshotLabel(
                      template.snapshotId,
                    );
                    return (
                      <li
                        key={template.templateId}
                        className="list-row template-row"
                      >
                        <div className="list-main">
                          <span className="list-title">{template.name}</span>
                          <span className="muted">
                            {label !== undefined
                              ? i18n.rich("templates.rowDetailsWithId", {
                                  snapshot:
                                    sourceSnapshotLabel ===
                                    shortIdText(template.snapshotId) ? (
                                      <ShortId id={template.snapshotId} />
                                    ) : (
                                      <code className="id">
                                        {sourceSnapshotLabel}
                                      </code>
                                    ),
                                  time: formatTime(template.createTime, lang),
                                  template:
                                    label ===
                                    shortIdText(template.templateId) ? (
                                      <ShortId id={template.templateId} />
                                    ) : (
                                      <code className="id">{label}</code>
                                    ),
                                })
                              : i18n.rich("templates.rowDetails", {
                                  snapshot:
                                    sourceSnapshotLabel ===
                                    shortIdText(template.snapshotId) ? (
                                      <ShortId id={template.snapshotId} />
                                    ) : (
                                      <code className="id">
                                        {sourceSnapshotLabel}
                                      </code>
                                    ),
                                  time: formatTime(template.createTime, lang),
                                })}
                          </span>
                        </div>
                        <Button
                          variant={ButtonVariant.Danger}
                          size={ButtonSize.Small}
                          aria-label={
                            label !== undefined
                              ? t("templates.deleteNamedWithId", {
                                  name: template.name,
                                  template: label,
                                  id: sourceSnapshotLabel,
                                })
                              : t("templates.deleteNamed", {
                                  name: template.name,
                                  id: sourceSnapshotLabel,
                                })
                          }
                          onClick={(event) => {
                            setTemplateOpener(event.currentTarget);
                            setDeletingTemplateLabel(label);
                            setDeletingTemplate(template);
                          }}
                        >
                          {t("common.delete")}
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              )
            }
          </QueryBoundary>
          <ShowMore
            noun={ListNoun.Templates}
            list={templates}
            listRef={templateListRef}
          />
        </section>
      )}
      <FormDialog
        open={templateFrom !== undefined}
        onOpenChange={(open) => {
          if (!open) {
            setTemplateFrom(undefined);
            setTemplateName("");
            setTemplateNameError(undefined);
          }
        }}
        title={t("templates.createDialog.title")}
        description={
          templateFrom !== undefined && selectedSourceLabel !== undefined ? (
            <>
              {i18n.rich("templates.createDialog.source", {
                snapshot:
                  selectedSourceLabel ===
                  shortIdText(templateFrom.snapshotId) ? (
                    <ShortId id={templateFrom.snapshotId} />
                  ) : (
                    <code className="id-full">{selectedSourceLabel}</code>
                  ),
              })}
              {sourceUnavailable ? (
                <>
                  {" "}
                  <span role="alert">
                    {t("templates.createDialog.sourceUnavailable")}
                  </span>
                </>
              ) : null}
            </>
          ) : undefined
        }
        submitLabel={t("templates.createDialog.submit")}
        submitDisabled={sourceUnavailable}
        onSubmit={async (opening) => {
          if (!templateFrom || sourceUnavailable) return;
          // The list cache can change before the dialog rerenders, so ask it
          // again at submit time. The dialog stays open with the draft and
          // records the result, so a refresh that starts before the next
          // render does not restore the source.
          if (
            cacheRulesOutTemplateSource(
              queryClient,
              transport,
              organizationId,
              templateFrom.snapshotId,
            )
          ) {
            setTemplateFrom({ ...templateFrom, unavailable: true });
            return;
          }
          // The API limit counts UTF-8 bytes of the trimmed name, so a native
          // `maxLength` (UTF-16 units, untrimmed) would reject or truncate
          // valid input. Reject an oversized name instead of truncating it.
          const trimmedName = templateName.trim();
          const invalid = displayNameError(trimmedName);
          if (invalid) {
            setTemplateNameError(invalid);
            return;
          }
          if (hasControlCharacters(trimmedName)) {
            setTemplateNameError(DisplayNameError.ControlCharacters);
            return;
          }
          await createTemplate.mutateAsync({
            organizationId,
            snapshotId: templateFrom.snapshotId,
            name: trimmedName,
          });
          // The list refreshes either way (`onSuccess`). A request of a
          // dismissed opening does not close the form of a later opening.
          if (!opening.isCurrent()) return;
          setTemplateFrom(undefined);
          setTemplateName("");
          setTemplateNameError(undefined);
        }}
      >
        {({ pending }) => (
          <TextField
            label={t("templates.createDialog.name")}
            value={templateName}
            disabled={pending}
            onValueChange={(value) => {
              if (pending) return;
              setTemplateName(value);
              setTemplateNameError(undefined);
            }}
            error={
              templateNameError === DisplayNameError.Required
                ? t("templates.createDialog.nameRequired")
                : templateNameError === DisplayNameError.TooLong
                  ? t("organizations.createDialog.nameTooLong", {
                      max: MAX_DISPLAY_NAME_BYTES,
                    })
                  : templateNameError === DisplayNameError.ControlCharacters
                    ? t("templates.createDialog.nameControlCharacters")
                    : undefined
            }
            autoFocus
            required
          />
        )}
      </FormDialog>
      <ConfirmDialog
        open={deletingSnapshot !== undefined}
        onOpenChange={(open) => !open && setDeletingSnapshot(undefined)}
        title={t("snapshots.deleteDialog.title", {
          id: deletingSnapshot
            ? snapshotLabel(deletingSnapshot.snapshotId)
            : "",
        })}
        description={t("snapshots.deleteDialog.description")}
        confirmLabel={t("snapshots.deleteDialog.confirm")}
        onClosed={openerRemovalFocus.closed}
        onConfirm={async (opening) => {
          if (!deletingSnapshot) return false;
          // A refresh can update the cache before React renders the new list.
          if (
            cacheRulesOutSnapshotDeletion(
              queryClient,
              transport,
              organizationId,
              deletingSnapshot.snapshotId,
            )
          ) {
            setDeletingSnapshot(undefined);
            return false;
          }
          await deleteSnapshot.mutateAsync({
            organizationId,
            snapshotId: deletingSnapshot.snapshotId,
          });
          // A request of a dismissed opening leaves the focus where the SDK
          // returned it.
          if (opening.isCurrent()) openerRemovalFocus.watch(snapshotOpener);
        }}
      />
      <ConfirmDialog
        open={deletingTemplate !== undefined}
        onOpenChange={(open) => !open && setDeletingTemplate(undefined)}
        title={
          deletingTemplate && deletingTemplateLabel !== undefined
            ? t("templates.deleteDialog.titleWithId", {
                name: deletingTemplate.name,
                template: deletingTemplateLabel,
              })
            : t("templates.deleteDialog.title", {
                name: deletingTemplate?.name ?? "",
              })
        }
        description={t("templates.deleteDialog.description")}
        confirmLabel={t("templates.deleteDialog.confirm")}
        onClosed={openerRemovalFocus.closed}
        onConfirm={async (opening) => {
          await deleteTemplate.mutateAsync({
            organizationId,
            templateId: deletingTemplate!.templateId,
          });
          // A request of a dismissed opening leaves the focus where the SDK
          // returned it.
          if (opening.isCurrent()) openerRemovalFocus.watch(templateOpener);
        }}
      />
    </>
  );
}

/** The accessible names of the Show more buttons of the two lists. */
const SHOW_MORE_LABELS = {
  [ListNoun.Snapshots]: "snapshots.showMore",
  [ListNoun.Templates]: "templates.showMore",
} as const satisfies Partial<Record<ListNoun, MessageKey>>;

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

/** Elements in `root` that a Tab press can reach, in DOM order. */
function tabbableElements(root: ParentNode): HTMLElement[] {
  return Array.from(
    root.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

interface PendingPageLoad {
  /** Number of loaded rows when the request started. */
  rows: number;
  /** The rows list when the request started. */
  list: HTMLElement | null;
  /** The last tabbable control of the rows loaded before the request. */
  anchor: HTMLElement | null;
  /** Whether focus was in the rows or their pagination when the request started. */
  focusOwned: boolean;
}

/** The parts of a Snapshot or Template list that Show more changes. */
interface ShowMoreList {
  rows: readonly unknown[];
  boundary: BoundaryQuery<unknown>;
  pages: FollowedPages;
  hasNextPage: boolean;
  isRefreshPaused: boolean;
  fetchNextPage: (options?: { cancelRefetch?: boolean }) => unknown;
}

function ShowMore({
  noun,
  list,
  listRef,
}: {
  noun: keyof typeof SHOW_MORE_LABELS;
  list: ShowMoreList;
  listRef: RefObject<HTMLUListElement | null>;
}) {
  const { t } = useI18n();
  const { boundary, pages, hasNextPage, isRefreshPaused, fetchNextPage, rows } =
    list;
  const wrapperRef = useRef<HTMLDivElement>(null);
  const pendingLoad = useRef<PendingPageLoad | null>(null);

  useLayoutEffect(() => {
    const pending = pendingLoad.current;
    if (pending === null || pages.isLoadingMore) return;
    pendingLoad.current = null;
    if (!pending.focusOwned) return;
    const active = document.activeElement;
    const wrapper = wrapperRef.current;
    const focusStillInList =
      active === null ||
      active === document.body ||
      (wrapper?.contains(active) ?? false) ||
      (pending.list?.contains(active) ?? false);
    if (!focusStillInList) return;
    if (pages.loadMoreError !== null) {
      const retry = wrapper ? tabbableElements(wrapper)[0] : undefined;
      retry?.focus();
      return;
    }
    if (rows.length > pending.rows) {
      const anchor = pending.anchor;
      if (anchor?.isConnected && anchor.tabIndex >= 0) {
        anchor.focus();
        return;
      }
    }
    const fallback =
      (wrapper ? tabbableElements(wrapper)[0] : undefined) ??
      (pending.list?.isConnected
        ? tabbableElements(pending.list).at(-1)
        : undefined);
    fallback?.focus();
  }, [pages.isLoadingMore, pages.loadMoreError, rows.length]);

  const loadMore = () => {
    if (
      pendingLoad.current !== null ||
      boundary.isFetching ||
      isRefreshPaused
    ) {
      return;
    }
    const listElement = listRef.current;
    const wrapper = wrapperRef.current;
    const active = document.activeElement;
    const focusOwned =
      active !== null &&
      active !== document.body &&
      ((wrapper?.contains(active) ?? false) ||
        (listElement?.contains(active) ?? false));
    const focusable = listElement ? tabbableElements(listElement) : [];
    pendingLoad.current = {
      rows: rows.length,
      list: listElement,
      anchor: focusable.at(-1) ?? null,
      focusOwned,
    };
    void fetchNextPage({ cancelRefetch: false });
  };

  if (!pages.isIncomplete || isTerminalError(boundary.error)) return null;
  // Show more would send a rejected token again, so only the restart remains.
  if (!hasNextPage || pages.isContinuationRejected) {
    return (
      <div ref={wrapperRef}>
        <MorePagesNotice noun={noun} pages={pages} />
      </div>
    );
  }

  return (
    <div ref={wrapperRef}>
      {pages.loadMoreError && !pages.isLoadingMore ? (
        <ErrorNotice
          error={pages.loadMoreError}
          onRetry={pages.retryLoadMore}
        />
      ) : null}
      <div className="pagination-actions">
        <Button
          variant={ButtonVariant.Secondary}
          aria-label={t(SHOW_MORE_LABELS[noun])}
          // A refresh that waits for the network (`fetchStatus: "paused"`) is
          // not `isFetching`, and `fetchNextPage({ cancelRefetch: false })`
          // would join it instead of requesting the current continuation token.
          // The button stays disabled until the query is idle. A continuation
          // that this button started keeps the focus on it; the native
          // `disabled` attribute would drop the focus to the document body.
          disabled={boundary.isFetching || isRefreshPaused}
          focusableWhenDisabled={pendingLoad.current !== null}
          onClick={loadMore}
        >
          {t("common.showMore")}
        </Button>
      </div>
    </div>
  );
}
