// SPDX-License-Identifier: Apache-2.0
import {
  createConnectQueryKey,
  useInfiniteQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  Mode,
  type ListWorkflowsResponse,
  type Workflow,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { useQueryClient, type InfiniteData } from "@tanstack/react-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import {
  AppMainSkeleton,
  AppShell,
  AppSidebar,
  AppSidebarContextHeader,
  DelinoProduct,
  useAppShellNav,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { PageHeader } from "delino-ui/page-header";
import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import {
  pageTitle,
  useDocumentTitle,
} from "../../../src/shared/document-title.tsx";
import { useI18n } from "./i18n.ts";
import { MemoryPanel } from "./Memory.tsx";
import { Runs } from "./Runs.tsx";
import {
  More,
  pagination,
  Problem,
  useCompactViewport,
  useRefresh,
} from "./ui.tsx";
import { Editor, methods, retryList } from "./WorkflowEditor.tsx";
enum View {
  Runs = "runs",
  Edit = "edit",
  Memory = "memory",
}

export function Workflows({
  organizationId,
  organizationName,
  organizationPath,
}: {
  organizationId: string;
  organizationName?: string;
  organizationPath?: string;
}) {
  const { t } = useI18n();
  const compact = useCompactViewport();
  const nav = useAppShellNav();
  const refresh = useRefresh();
  const client = useQueryClient();
  const transport = useTransport();
  const listKey = createConnectQueryKey({
    schema: methods.listWorkflows,
    input: { pageToken: "" },
    pageParamKey: pagination.pageParamKey,
    cardinality: "infinite",
    transport,
  });
  const list = useInfiniteQuery(
    methods.listWorkflows,
    { pageToken: "" },
    pagination,
  );
  const [selected, select] = useState<Workflow>();
  // A conflict whose following read fails keeps the rejected revision blocked
  // until the current revision loads, also after the owner leaves Edit.
  const [unresolvedConflict, setUnresolvedConflict] = useState<{
    workflowId: string;
    revision: number;
  }>();
  // A refresh can move the open workflow to a later page when another
  // workflow arrives before it. Read the following pages until the open
  // workflow is loaded again, so Edit reopens on its saved revision.
  async function refreshSelected(rejected?: {
    workflowId?: string;
    revision?: number;
  }): Promise<boolean> {
    await refresh();
    const workflowId = rejected?.workflowId ?? selected?.workflowId;
    if (!workflowId) return true;
    for (;;) {
      if (client.getQueryState(listKey)?.status !== "success") return false;
      const data =
        client.getQueryData<InfiniteData<ListWorkflowsResponse>>(listKey);
      if (!data) return false;
      const current = data.pages
        .flatMap((page) => page.workflows)
        .find((workflow) => workflow.workflowId === workflowId);
      if (current)
        return (
          rejected?.revision === undefined ||
          current.revision > rejected.revision
        );
      const last = data.pages.at(-1);
      if (
        !last ||
        !pagination.getNextPageParam(
          last,
          data.pages,
          undefined,
          data.pageParams,
        )
      )
        return false;
      const loaded = data.pages.length;
      const result = await list.fetchNextPage();
      if (result.isError || (result.data?.pages.length ?? 0) <= loaded)
        return false;
    }
  }
  async function reloadConflict(rejected?: {
    workflowId?: string;
    revision?: number;
  }) {
    const target = rejected?.workflowId
      ? { workflowId: rejected.workflowId, revision: rejected.revision ?? 0 }
      : undefined;
    // Block the rejected revision before the read starts, so Save stays
    // disabled if the owner leaves Edit while the recovery read is pending.
    if (target) setUnresolvedConflict(target);
    const loaded = await refreshSelected(target);
    if (loaded && target)
      setUnresolvedConflict((current) =>
        current?.workflowId === target.workflowId &&
        current.revision <= target.revision
          ? undefined
          : current,
      );
    return loaded;
  }
  async function retryUnresolvedConflict() {
    if (!unresolvedConflict) return;
    const loaded = await refreshSelected(unresolvedConflict);
    if (loaded) setUnresolvedConflict(undefined);
  }
  const [creating, setCreating] = useState(false);
  // Whether the editor of a new workflow holds edits that starting another New
  // would discard.
  const [newDraftDirty, setNewDraftDirty] = useState(false);
  const [newCreatePending, setNewCreatePending] = useState(false);
  const [confirmDiscardNew, setConfirmDiscardNew] = useState(false);
  // Remounts the new-workflow editor to start a clean draft.
  const [newDraftRevision, setNewDraftRevision] = useState(0);
  const [view, setView] = useState(View.Runs);
  const viewTabs = useRef<Partial<Record<View, HTMLButtonElement | null>>>({});
  const latestView = useRef(view);
  // The view tab to focus once a successful save hides the editor that owned
  // keyboard focus.
  const focusViewTab = useRef<View | null>(null);
  // A new workflow whose row the library has not shown yet.
  const [unrevealed, setUnrevealed] = useState<string>();
  // A create without a definite answer can have stored the workflow. Keep its
  // warning after the owner opens a workflow and returns to New, so another
  // create still needs confirmation.
  const [uncertainCreate, setUncertainCreate] = useState(false);
  const openedHeading = useRef<HTMLHeadingElement>(null);
  // Counts each request to open a workflow view, so that drafting in an
  // already shown editor does not scroll it again.
  const [openedView, setOpenedView] = useState(0);
  function open(workflow?: Workflow, revealHeading = false) {
    setUnrevealed(undefined);
    setNewDraftDirty(false);
    // A failed list refresh leaves the library row at its older revision. Keep
    // the newest revision that a save confirmed for the open workflow.
    select((current) =>
      workflow &&
      current?.workflowId === workflow.workflowId &&
      current.revision > workflow.revision
        ? current
        : workflow,
    );
    setCreating(!workflow);
    setView(workflow ? View.Runs : View.Edit);
    if (revealHeading) setOpenedView((count) => count + 1);
  }
  function resetNewDraft() {
    setNewDraftDirty(false);
    setNewDraftRevision((revision) => revision + 1);
    setOpenedView((count) => count + 1);
  }
  // The compact drawer closes and the selected view replaces the previous one,
  // which kept the document scroll position. Bring the heading and first
  // controls of the opened view into view once it renders.
  useLayoutEffect(() => {
    if (!openedView) return;
    openedHeading.current?.scrollIntoView({ block: "nearest" });
  }, [openedView]);
  // Track the committed view and move focus after a successful save hides the
  // editor, so the next Tab starts in the visible workspace.
  useLayoutEffect(() => {
    latestView.current = view;
    const target = focusViewTab.current;
    if (!target || view !== target) return;
    focusViewTab.current = null;
    viewTabs.current[target]?.focus();
  });
  function created(workflow: Workflow) {
    setUncertainCreate(false);
    focusViewTab.current = View.Runs;
    open(workflow);
    setUnrevealed(workflow.workflowId);
  }
  // The library keeps its scroll position when a workflow is added to it.
  function revealRow(row: HTMLButtonElement | null) {
    if (!row) return;
    // A small screen stacks the library above the open workflow and the compact
    // drawer scrolls its sidebar body. Scroll only that container, so that the
    // page does not leave the workflow, and bring the saved row into view even
    // when another workflow appears before it.
    let scroller: HTMLElement | null = null;
    if (compact) {
      const drawer = row.closest(".dui-sidebar-in-drawer");
      scroller = row.closest<HTMLElement>(
        drawer ? ".dui-sidebar-groups" : ".choices",
      );
    }
    if (scroller) {
      const view = scroller.getBoundingClientRect();
      const item = row.getBoundingClientRect();
      scroller.scrollTop += Math.min(
        item.top - view.top,
        Math.max(0, item.bottom - view.bottom),
      );
    } else {
      row.scrollIntoView({ block: "nearest" });
    }
    setUnrevealed(undefined);
  }
  // A save can finish after the owner opened another view. Stay in that view.
  function stored(workflow: Workflow) {
    select(workflow);
    if (latestView.current === View.Edit) focusViewTab.current = View.Runs;
    setView((current) => (current === View.Edit ? View.Runs : current));
  }
  const items = list.data?.pages.flatMap((p) => p.workflows) ?? [];
  // A failed first read leaves nothing to show. The main content then carries
  // the error and the retry action, because a compact viewport hides the
  // sidebar behind a drawer.
  const readFailed = list.isError && !list.data;
  const active = creating
    ? undefined
    : selected
      ? (items.find(
          (item) =>
            item.workflowId === selected.workflowId &&
            item.revision >= selected.revision,
        ) ?? selected)
      : items[0];
  // Keep the latest loaded revision if a refresh moves the open workflow
  // beyond the pages in the library.
  useEffect(() => {
    if (active && (!selected || active.revision > selected.revision))
      select(active);
  }, [active, selected]);
  const conflictNotRefreshed = Boolean(
    unresolvedConflict &&
    active?.workflowId === unresolvedConflict.workflowId &&
    active.revision <= unresolvedConflict.revision,
  );
  useEffect(() => {
    if (
      unresolvedConflict &&
      active?.workflowId === unresolvedConflict.workflowId &&
      active.revision > unresolvedConflict.revision
    )
      setUnresolvedConflict(undefined);
  }, [active, unresolvedConflict]);
  const newWorkflowShown = !active && (creating || Boolean(list.data));
  // New starts a clean draft. When the new-workflow editor holds edits, ask
  // before discarding them instead of keeping the old draft or losing it.
  function chooseNew() {
    // A pending create owns the current draft until it settles, so New cannot
    // replace it yet. Opening a saved workflow still shows the guarded editor.
    if (newWorkflowShown && newCreatePending) return;
    // The compact drawer closes itself only for choices in its list, not for
    // actions in its header.
    nav?.setOpen(false);
    if (newWorkflowShown) {
      if (newDraftDirty) {
        setConfirmDiscardNew(true);
        return;
      }
      resetNewDraft();
      return;
    }
    open(undefined, true);
  }
  // The content area carries the read failure only when nothing else replaces
  // it. While the editor of a new workflow or a workflow is showing, the
  // sidebar keeps the error and its retry action.
  const failureInContent = readFailed && !active && !newWorkflowShown;
  const failureInEdit = conflictNotRefreshed && view === View.Edit;
  useDocumentTitle(
    pageTitle(
      active ? t(view) : newWorkflowShown ? t("newWorkflow") : t("workflows"),
      "SandFlow",
    ),
  );
  const contextSubtitle = organizationName
    ? organizationPath
      ? `${organizationName} · ${organizationPath}`
      : organizationName
    : undefined;
  const activeTriggers = active
    ? [
        active.intervalSeconds ? t("schedule") : "",
        active.eventName ? t("event") : "",
      ].filter(Boolean)
    : [];
  return (
    <div className="sandflow-root">
      <AppShell
        className="workspace"
        topBar={null}
        sidebar={
          <AppSidebar
            className="library"
            aria-label={t("workflows")}
            header={
              <AppSidebarContextHeader
                product={DelinoProduct.SandFlow}
                title="SandFlow"
                subtitle={contextSubtitle}
                trailing={
                  <Button
                    variant={ButtonVariant.Secondary}
                    size={ButtonSize.Small}
                    disabled={newWorkflowShown && newCreatePending}
                    onClick={chooseNew}
                  >
                    + {t("new")}
                  </Button>
                }
              />
            }
          >
            <div className="dui-sidebar-group sandflow-root">
              <p className="dui-sidebar-group-label">{t("workflows")}</p>
              <div className="stack">
                {!failureInContent && !failureInEdit && (
                  <>
                    <Problem error={list.error} />
                    {list.error && (
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() => retryList(list)}
                      >
                        {t("retry")}
                      </Button>
                    )}
                  </>
                )}
                <ul className="dui-sidebar-list choices" role="list">
                  {items.map((w) => {
                    // A workflow can have a schedule and an event trigger.
                    const triggers = [
                      w.intervalSeconds ? t("schedule") : "",
                      w.eventName ? t("event") : "",
                    ].filter(Boolean);
                    return (
                      <li key={w.workflowId}>
                        <button
                          className="sandflow-workflow-btn"
                          ref={
                            unrevealed === w.workflowId ? revealRow : undefined
                          }
                          type="button"
                          title={w.workflowId}
                          aria-current={active?.workflowId === w.workflowId}
                          onClick={() => open(w, true)}
                        >
                          <span className="dui-sidebar-item-stack">
                            <strong>{w.name}</strong>
                            <small className="dui-sidebar-item-subtitle">
                              {[
                                w.mode === Mode.TYPESCRIPT
                                  ? "TypeScript"
                                  : t("goal"),
                                ...(triggers.length ? triggers : [t("manual")]),
                              ].join(" · ")}
                            </small>
                            <small className="dui-sidebar-item-subtitle sandflow-workflow-id">
                              {w.workflowId}
                            </small>
                          </span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
                <More list={list} />
              </div>
            </div>
          </AppSidebar>
        }
      >
        <section key={active?.workflowId} className="main">
          {active ? (
            <>
              <PageHeader
                headingRef={openedHeading}
                className="main-header"
                title={active.name}
                meta={
                  <>
                    <Badge variant={BadgeVariant.Neutral}>
                      {active.mode === Mode.TYPESCRIPT
                        ? "TypeScript"
                        : t("goal")}
                    </Badge>
                    {(activeTriggers.length
                      ? activeTriggers
                      : [t("manual")]
                    ).map((trigger) => (
                      <Badge key={trigger} variant={BadgeVariant.Neutral}>
                        {trigger}
                      </Badge>
                    ))}
                  </>
                }
                action={
                  compact ? (
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      className="mobile-new-workflow"
                      onClick={chooseNew}
                    >
                      + {t("new")}
                    </Button>
                  ) : undefined
                }
              />
              <div className="tabs">
                {Object.values(View).map((item) => (
                  <button
                    key={item}
                    ref={(node) => {
                      viewTabs.current[item] = node;
                    }}
                    type="button"
                    aria-pressed={view === item}
                    onClick={() => setView(item)}
                  >
                    {t(item)}
                  </button>
                ))}
              </div>
              <Card className="sandflow-panel">
                <Views view={view}>
                  {(item, visible) =>
                    item === View.Edit ? (
                      <Editor
                        initial={active}
                        saved={stored}
                        reload={reloadConflict}
                        retryUnresolvedConflict={retryUnresolvedConflict}
                        conflictNotRefreshed={conflictNotRefreshed}
                        visible={visible}
                        organizationId={organizationId}
                      />
                    ) : item === View.Memory ? (
                      <MemoryPanel
                        workflowId={active.workflowId}
                        mode={active.mode}
                        visible={visible}
                      />
                    ) : (
                      <Runs workflow={active} visible={visible} />
                    )
                  }
                </Views>
              </Card>
            </>
          ) : newWorkflowShown ? (
            <>
              <PageHeader
                headingRef={openedHeading}
                className="main-header"
                title={t("newWorkflow")}
              />
              <Card className="sandflow-panel">
                <Editor
                  key={newDraftRevision}
                  saved={created}
                  reload={reloadConflict}
                  // Keep this editor, its draft and its messages if a later read
                  // finds a workflow. The first edit and a send both start a draft
                  // that only the owner may replace.
                  drafting={() => setCreating(true)}
                  organizationId={organizationId}
                  uncertain={uncertainCreate}
                  setUncertain={setUncertainCreate}
                  setDirty={setNewDraftDirty}
                  createPending={newCreatePending}
                  setCreatePending={setNewCreatePending}
                />
              </Card>
            </>
          ) : failureInContent ? (
            <Banner
              variant={BannerVariant.Danger}
              actions={
                <Button
                  variant={ButtonVariant.Secondary}
                  size={ButtonSize.Small}
                  onClick={() => retryList(list)}
                >
                  {t("retry")}
                </Button>
              }
            >
              <Problem error={list.error} />
            </Banner>
          ) : list.isPending ? (
            <AppMainSkeleton label={t("loading")} cards={2} />
          ) : null}
        </section>
      </AppShell>
      <AlertDialog
        open={confirmDiscardNew}
        onOpenChange={(next) => {
          if (!next) setConfirmDiscardNew(false);
        }}
      >
        <AlertDialogContent>
          <AlertDialogTitle>{t("discardNew")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("discardNewConfirm")}
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("continueEditing")}
            </AlertDialogClose>
            <AlertDialogClose
              value="confirm"
              variant={ButtonVariant.Danger}
              action={() => {
                setConfirmDiscardNew(false);
                if (newCreatePending) return;
                resetNewDraft();
              }}
            >
              {t("discardNewAction")}
            </AlertDialogClose>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

// Keeps each opened view mounted, so that a view change keeps its drafts. The
// keyed parent discards them when the owner opens another workflow.
function Views({
  view,
  children,
}: {
  view: View;
  children(item: View, visible: boolean): ReactNode;
}) {
  const [opened, setOpened] = useState([view]);
  if (!opened.includes(view)) setOpened([...opened, view]);
  return opened.map((item) => (
    // No class here: a layout class would override the hidden attribute.
    <div key={item} hidden={item !== view}>
      {children(item, item === view)}
    </div>
  ));
}
