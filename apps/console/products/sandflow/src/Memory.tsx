// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useMutation,
  useInfiniteQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Button, ButtonVariant } from "delino-ui/button";
import {
  Mode,
  WorkflowService,
  type ListMemoryResponse,
  type Memory,
  type SaveMemoryResponse,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import {
  matchQuery,
  skipToken,
  useInfiniteQuery as useInfiniteQueryWithOptions,
  useQueryClient,
  type InfiniteData,
} from "@tanstack/react-query";
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useI18n } from "./i18n.ts";
import {
  DateTime,
  More,
  pagination,
  Problem,
  shouldAutoFocus,
  useRefresh,
  useResume,
} from "./ui.tsx";

const methods = WorkflowService.method;
// ListMemory limits a query to 512 UTF-8 bytes, not characters.
const queryByteLimit = 512;
// SaveMemory rejects a document of more than 64 KiB of UTF-8.
const documentByteLimit = 64 * 1024;

// A multi-page refetch reports one error for the whole query. Keep the
// original error for the query client's retry policy and identify its page.
const historyErrors = new WeakSet<Error>();

function useCurrentMemory(workflowId: string) {
  const transport = useTransport();
  const options = createInfiniteQueryOptions(
    methods.listMemory,
    { workflowId, pageToken: "" },
    { ...pagination, transport },
  );
  return useInfiniteQueryWithOptions({
    ...options,
    async queryFn(context) {
      if (context.pageParam) {
        try {
          return await options.queryFn(context);
        } catch (error) {
          if (error instanceof Error) historyErrors.add(error);
          throw error;
        }
      }
      const first = await options.queryFn(context);
      // React Query commits a refresh only after all loaded pages succeed.
      // Publish a new head immediately. The old pages belong to the previous
      // continuation chain, so only the ongoing refresh can put them back.
      if (!context.signal.aborted) {
        context.client.setQueryData<InfiniteData<ListMemoryResponse>>(
          context.queryKey,
          (data) => {
            if (!data || data.pages.length < 2) return undefined;
            const previous = data.pages[0];
            if (
              previous?.memories[0]?.revision === first.memories[0]?.revision &&
              previous?.nextPageToken === first.nextPageToken
            )
              return undefined;
            return { pages: [first], pageParams: [context.pageParam] };
          },
        );
      }
      return first;
    },
  });
}

// Adds a revision that the server confirmed to the cached history.
function withRevision(
  data: InfiniteData<ListMemoryResponse>,
  saved: Memory,
): InfiniteData<ListMemoryResponse> {
  const [first, ...rest] = data.pages;
  // A read that ran after the save can already hold this or a newer revision.
  if (!first || (first.memories[0]?.revision ?? 0) >= saved.revision)
    return data;
  // A deletion removes the earlier revisions.
  if (!saved.markdown)
    return {
      pages: [{ ...first, memories: [saved], nextPageToken: "" }],
      pageParams: data.pageParams.slice(0, 1),
    };
  return {
    ...data,
    pages: [{ ...first, memories: [saved, ...first.memories] }, ...rest],
  };
}

// Query keys omit default input values, so only a search has a query.
function isMemorySearch(key: readonly unknown[]): boolean {
  const input = (key[1] as { input?: { query?: string } })?.input;
  return !!input?.query;
}

function RevisionHistory({
  history,
  hasNextPage,
}: {
  history: Memory[];
  hasNextPage: boolean;
}) {
  const { lang } = useI18n();
  const [open, setOpen] = useState<Memory[]>([]);
  // A refresh can push open revisions past the last loaded page. Keep their
  // keyed rows mounted so the browser retains focus and the text selection.
  const boundary = hasNextPage ? history.at(-1)?.revision : undefined;
  const rows = boundary
    ? history.concat(open.filter((m) => m.revision < boundary))
    : history;
  // A complete read can show a replacement document after a deletion. Forget
  // missing rows before the new history grows to more than one page.
  if (open.length) {
    const visible = new Set(rows.map((m) => m.revision));
    const remaining = open.filter((m) => visible.has(m.revision));
    if (remaining.length !== open.length) setOpen(remaining);
  }
  return rows.map((m) => (
    <details
      key={m.revision}
      onToggle={(event) => {
        const expanded = event.currentTarget.open;
        setOpen((previous) => {
          const others = previous.filter(
            (item) => item.revision !== m.revision,
          );
          return expanded
            ? [...others, m].sort((a, b) => b.revision - a.revision)
            : others;
        });
      }}
    >
      <summary>
        #{m.revision.toLocaleString(lang)} · <DateTime value={m.createdAt} />
      </summary>
      <pre>{m.markdown}</pre>
    </details>
  ));
}

export function MemoryPanel({
  workflowId,
  mode,
  visible = true,
}: {
  workflowId: string;
  mode: Mode;
  visible?: boolean;
}) {
  const { t, plural } = useI18n();
  const [autoFocus] = useState(shouldAutoFocus);
  // The revision that the owner reviewed when the deletion prompt opened. The
  // confirmation deletes only that revision.
  const [confirmDelete, setConfirmDelete] = useState<number>();
  const [query, setQuery] = useState("");
  const [search, setSearch] = useState("");
  // The editor must not take focus from a revision search that the owner has
  // already started while the initial read was pending, or the next keystrokes
  // would change the loaded document draft instead of the query.
  const [searchStarted, setSearchStarted] = useState(false);
  const editorErrorId = useId();
  const searchErrorId = useId();
  // The field reports the query that it shows, not the last submitted search.
  const tooLong = new TextEncoder().encode(query).length > queryByteLimit;
  const searchActive = !!search;
  const keepSearchFocus = searchStarted || query !== "" || searchActive;
  const current = useCurrentMemory(workflowId);
  const historyError =
    current.error && historyErrors.has(current.error) ? current.error : null;
  const headRefreshFailed = current.isRefetchError && !historyError;
  const matches = useInfiniteQuery(
    methods.listMemory,
    searchActive ? { workflowId, query: search, pageToken: "" } : skipToken,
    pagination,
  );
  const revisions = searchActive ? matches : current;
  const continuationError = revisions.isFetchNextPageError
    ? revisions.error
    : null;
  const client = useQueryClient();
  const transport = useTransport();
  function refreshRevisions() {
    void current.refetch();
    // An active search shows its own result, so read that result again too.
    if (searchActive) void matches.refetch();
  }
  const cancelRevisions = useCallback(() => {
    const keys = [
      createConnectQueryKey({
        schema: methods.listMemory,
        input: { workflowId, pageToken: "" },
        pageParamKey: pagination.pageParamKey,
        cardinality: "infinite",
        transport,
      }),
    ];
    if (searchActive)
      keys.push(
        createConnectQueryKey({
          schema: methods.listMemory,
          input: { workflowId, query: search, pageToken: "" },
          pageParamKey: pagination.pageParamKey,
          cardinality: "infinite",
          transport,
        }),
      );
    return Promise.all(
      keys.map((queryKey) => client.cancelQueries({ queryKey, exact: true })),
    );
  }, [client, transport, workflowId, searchActive, search]);
  useResume(visible, refreshRevisions, cancelRevisions);
  const [draft, edit] = useState<Pick<Memory, "markdown" | "revision">>();
  // The base revision of a save whose response omitted the saved revision.
  // Keep its submitted draft until a read verifies the new document, so the
  // previous document cannot replace text that the server saved.
  const [unreturnedRevision, setUnreturnedRevision] = useState<number>();
  // The base revision of a save that the server rejected as obsolete. Keep it
  // blocked until a read returns a newer revision, so editing the retained
  // draft cannot repeat the guaranteed conflict.
  const [rejectedRevision, setRejectedRevision] = useState<number>();
  const revisionUnavailable = unreturnedRevision !== undefined;
  const panel = useRef<HTMLDivElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const deleteButton = useRef<HTMLButtonElement>(null);
  const searchForm = useRef<HTMLFormElement>(null);
  const errorArea = useRef<HTMLDivElement>(null);
  const revealedSaveError = useRef<Error>(null);
  const revealedSaveResult = useRef<SaveMemoryResponse>(null);
  const continuationErrorArea = useRef<HTMLParagraphElement>(null);
  const revealedContinuationError = useRef<Error>(null);
  const latest = current.data?.pages[0]?.memories[0];
  const hasEditor = current.data !== undefined;
  // The loaded editor inserts above the revision history and can move a focused
  // search control below the viewport, including where autoFocus is suppressed.
  useLayoutEffect(() => {
    if (!visible || !hasEditor) return;
    const focused = document.activeElement;
    if (focused instanceof HTMLElement && searchForm.current?.contains(focused))
      focused.scrollIntoView({ block: "nearest" });
  }, [visible, hasEditor]);
  const history =
    revisions.data?.pages
      .flatMap((p) => p.memories)
      .filter((m) => m.markdown) ?? [];
  // The prompt belongs to the revision that it asked about. Cancel it for good
  // when that document disappears or another client saves a newer revision, so
  // the owner never confirms a deletion of text that they did not review.
  if (
    confirmDelete !== undefined &&
    current.data &&
    (!latest?.markdown || latest.revision !== confirmDelete)
  )
    setConfirmDelete(undefined);
  const latestMarkdown = latest?.markdown ?? "";
  // A draft that matches the saved text has no remaining changes. Hide it while
  // the effect below clears the stored draft and its rejected-save error.
  const activeDraft =
    draft && draft.markdown !== latestMarkdown ? draft : undefined;
  const text = activeDraft?.markdown ?? latestMarkdown;
  const revision = activeDraft?.revision ?? latest?.revision ?? 0;
  const tooLarge = new TextEncoder().encode(text).length > documentByteLimit;
  // The textarea shows a draft of an older revision than the head. The owner has
  // not reviewed the head, so the draft must go before a deletion can start.
  const stale = !!activeDraft && revision !== (latest?.revision ?? 0);
  // A rejected conflict marks its base revision obsolete even before the
  // recovery read returns a newer revision.
  const rejectedObsolete =
    rejectedRevision !== undefined &&
    (latest?.revision ?? 0) <= rejectedRevision;
  const conflicted = stale || rejectedObsolete;
  // A read verifies a save whose response omitted the new revision once it
  // returns a newer revision. Clear the retained draft when it matches.
  if (
    unreturnedRevision !== undefined &&
    latest &&
    latest.revision > unreturnedRevision &&
    !headRefreshFailed
  ) {
    setUnreturnedRevision(undefined);
    if (draft && latest.markdown === draft.markdown) edit(undefined);
  }
  const refresh = useRefresh();
  const save = useMutation(methods.saveMemory, {
    onSuccess: async ({ memory }, request) => {
      // This key identifies the current history exactly and matches its searches.
      const queryKey = createConnectQueryKey({
        schema: methods.listMemory,
        input: { workflowId },
        pageParamKey: pagination.pageParamKey,
        cardinality: "infinite",
        transport,
      });
      const memoryQueries = { queryKey };
      // Show the confirmed revision even if the following read fails.
      await client.cancelQueries();
      if (memory) {
        client.setQueryData<InfiniteData<ListMemoryResponse>>(
          queryKey,
          (data) => data && withRevision(data, memory),
        );
        // A deletion removes every earlier revision. Invalidation keeps the
        // data of an inactive search, which would show the deleted revisions
        // again when the owner repeats that search before its read finishes.
        if (!memory.markdown)
          await client.resetQueries({
            ...memoryQueries,
            predicate: (query) => isMemorySearch(query.queryKey),
          });
        setUnreturnedRevision(undefined);
        edit(undefined);
      } else if (request.markdown) {
        // The response omitted the saved revision. Keep the submitted draft
        // until a read verifies the new document.
        setUnreturnedRevision(request.revision ?? 0);
        edit({ revision: request.revision ?? 0, markdown: request.markdown });
      } else {
        setUnreturnedRevision(undefined);
        edit(undefined);
      }
      // The workflow list and other reads can finish in the background.
      void client.invalidateQueries({
        predicate: (query) => !matchQuery(memoryQueries, query),
      });
      await client.invalidateQueries(memoryQueries);
    },
    // A conflict means the cached head is stale. Read the newer revision.
    onError: (error, request) => {
      setUnreturnedRevision(undefined);
      if (error.code === Code.Aborted) {
        // Record the rejected base before starting the read. A late rejection
        // from an older request must not lower the revision already blocked.
        setRejectedRevision((current) =>
          Math.max(current ?? 0, request.revision ?? 0),
        );
        refresh();
      }
    },
  });
  // A read resolves the rejected base once it returns a newer revision. Drafts
  // of that base stay stale until the owner discards them.
  useEffect(() => {
    if (
      rejectedRevision !== undefined &&
      latest !== undefined &&
      latest.revision > rejectedRevision
    )
      setRejectedRevision(undefined);
  }, [latest, rejectedRevision]);
  // Clear a matching draft for good so newer refreshes cannot reactivate it,
  // and drop the rejected-save error that belonged to it.
  useEffect(() => {
    if (draft && draft.markdown === latestMarkdown) {
      edit(undefined);
      if (save.isError) save.reset();
    }
  }, [draft, latestMarkdown, save]);
  // Save disables while its request is pending, so the browser drops focus to
  // the body. On rejection, focus the error and scroll only as far as needed,
  // so a scrolled editor cannot hide the failure above the viewport.
  useEffect(() => {
    if (
      !visible ||
      !save.error ||
      revealedSaveError.current === save.error ||
      !errorArea.current
    )
      return;
    revealedSaveError.current = save.error;
    errorArea.current.focus({ preventScroll: true });
    errorArea.current.scrollIntoView({ block: "nearest" });
  }, [visible, save.error]);
  // A failed continuation leaves the loaded history in place and the Load more
  // control at its footer. Focus the failure beside it and scroll only as far
  // as needed so the error and retry stay visible from the history footer.
  useEffect(() => {
    if (
      !visible ||
      !continuationError ||
      revealedContinuationError.current === continuationError ||
      !continuationErrorArea.current
    )
      return;
    revealedContinuationError.current = continuationError;
    continuationErrorArea.current.focus({ preventScroll: true });
    continuationErrorArea.current.scrollIntoView({ block: "nearest" });
  }, [visible, continuationError]);
  // A pending save disables Save and the editor, so the browser drops focus to
  // the body. A confirmed deletion also removes the Delete control and closes
  // the dialog that cannot restore focus to its opener. When a save or deletion
  // succeeds, focus the editor so the owner stays in the editing context
  // instead of continuing from the page body.
  useEffect(() => {
    if (
      !visible ||
      !save.isSuccess ||
      save.isPending ||
      save.variables === undefined ||
      revealedSaveResult.current === save.data
    )
      return;
    revealedSaveResult.current = save.data;
    editor.current?.focus();
  }, [visible, save.isSuccess, save.isPending, save.data, save.variables]);
  function submit(markdown: string, baseRevision = revision) {
    if (!save.isPending && !conflicted)
      save.mutate({ workflowId, revision: baseRevision, markdown });
  }
  function clearDraft() {
    edit(undefined);
    // Only a rejected save has an error that belongs to the discarded draft.
    if (save.isError) save.reset();
  }
  function discard() {
    setUnreturnedRevision(undefined);
    clearDraft();
    // Discard changes disappears with the draft, so return focus to the editor.
    editor.current?.focus();
    // The draft can hide a revision that another client saved.
    refreshRevisions();
  }
  // A saved confirmation belongs to the saved document, not to a later draft.
  // A failed background read with a new draft reports the read failure and
  // keeps the draft unsaved.
  const deletionSearchFailed =
    save.data?.memory?.markdown === "" && searchActive && matches.isError;
  const savedNotRefreshed =
    save.isSuccess && !draft && (headRefreshFailed || deletionSearchFailed);
  // A failed read hides the newer revision of a rejected save conflict too.
  const conflictNotRefreshed = rejectedObsolete && headRefreshFailed;
  const unrefreshed = savedNotRefreshed || conflictNotRefreshed;
  // A failed first read leaves the editor unavailable. Keep its error and
  // retry action in the panel, including while a search shows its own result.
  const readFailed = current.isError && !current.data;
  const notice = save.error ?? (historyError ? null : current.error);
  const unrefreshedNotice = readFailed || revisionUnavailable || unrefreshed;
  return (
    <div ref={panel} className="stack" tabIndex={-1}>
      <small>
        {mode === Mode.TYPESCRIPT ? t("typescriptMemoryHint") : t("memoryHint")}
      </small>
      {(unrefreshedNotice || notice) && (
        <div
          ref={errorArea}
          className={unrefreshedNotice ? "row" : undefined}
          tabIndex={save.error ? -1 : undefined}
        >
          {unrefreshedNotice ? (
            <>
              {readFailed ? (
                <Problem error={current.error} />
              ) : (
                <p role="alert">
                  {t(
                    revisionUnavailable
                      ? "savedRevisionUnavailable"
                      : savedNotRefreshed
                        ? "savedNotRefreshed"
                        : "conflictNotRefreshed",
                  )}
                </p>
              )}
              <Button
                variant={ButtonVariant.Secondary}
                disabled={
                  current.isFetching || (searchActive && matches.isFetching)
                }
                onClick={refreshRevisions}
              >
                {t("retry")}
              </Button>
            </>
          ) : (
            <Problem error={notice} />
          )}
        </div>
      )}
      {current.data && (
        <>
          <label>
            Markdown
            <textarea
              ref={editor}
              autoFocus={autoFocus && !keepSearchFocus}
              rows={9}
              aria-invalid={tooLarge}
              aria-describedby={tooLarge ? editorErrorId : undefined}
              value={text}
              disabled={save.isPending}
              onChange={(e) => {
                const markdown = e.target.value;
                if (markdown === latestMarkdown) clearDraft();
                else edit({ revision, markdown });
              }}
            />
          </label>
          {activeDraft && conflicted && <p role="alert">{t("changed")}</p>}
          {tooLarge && (
            <p id={editorErrorId} role="alert">
              {t("memoryTooLarge")}
            </p>
          )}
          <div className="row">
            <Button
              disabled={
                !activeDraft ||
                conflicted ||
                revisionUnavailable ||
                save.isPending ||
                !text.trim() ||
                tooLarge
              }
              onClick={() => submit(text)}
            >
              {t("save")}
            </Button>
            {activeDraft && (
              <Button
                variant={ButtonVariant.Secondary}
                disabled={save.isPending}
                onClick={discard}
              >
                {t("discard")}
              </Button>
            )}
            {latest?.markdown && (
              <Button
                ref={deleteButton}
                variant={ButtonVariant.Danger}
                disabled={save.isPending || conflicted || revisionUnavailable}
                onClick={() => setConfirmDelete(latest.revision)}
              >
                {t("delete")}
              </Button>
            )}
          </div>
          <AlertDialog
            open={confirmDelete !== undefined}
            onOpenChange={(next) => {
              if (!next) setConfirmDelete(undefined);
            }}
          >
            <AlertDialogContent
              finalFocus={() => {
                const trigger = deleteButton.current;
                if (trigger?.isConnected && !trigger.disabled) return trigger;
                return panel.current;
              }}
            >
              <AlertDialogTitle>{t("delete")}</AlertDialogTitle>
              <AlertDialogDescription>
                {t("deleteConfirm")}
              </AlertDialogDescription>
              <AlertDialogActions>
                <AlertDialogClose variant={ButtonVariant.Secondary}>
                  {t("close")}
                </AlertDialogClose>
                <AlertDialogClose
                  value="confirm"
                  variant={ButtonVariant.Danger}
                  disabled={save.isPending}
                  action={() => {
                    // Send the reviewed revision, not the current head, so the
                    // server rejects a deletion of a newer revision.
                    if (confirmDelete !== undefined) submit("", confirmDelete);
                    setConfirmDelete(undefined);
                  }}
                >
                  {t("delete")}
                </AlertDialogClose>
              </AlertDialogActions>
            </AlertDialogContent>
          </AlertDialog>
        </>
      )}
      <hr />
      <h2>{t("history")}</h2>
      <form
        ref={searchForm}
        className="row"
        onFocus={() => setSearchStarted(true)}
        onSubmit={(e) => {
          e.preventDefault();
          // An over-limit query is reported without sending it.
          if (tooLong) return;
          const next = query.trim();
          if (next !== search) {
            setSearch(next);
            return;
          }
          // Submitting the active query again reads it again, so a failed
          // search retries without clearing the field.
          if (searchActive) void matches.refetch();
        }}
      >
        <input
          className="grow"
          type="search"
          value={query}
          aria-label={t("search")}
          aria-invalid={tooLong || undefined}
          aria-describedby={tooLong ? searchErrorId : undefined}
          onChange={(e) => {
            setQuery(e.target.value);
            if (!e.target.value) setSearch("");
          }}
        />
        <Button type="submit" variant={ButtonVariant.Secondary}>
          {t("search")}
        </Button>
      </form>
      {tooLong ? (
        <p id={searchErrorId} role="alert">
          {t("searchTooLong")}
        </p>
      ) : (
        <>
          {searchActive
            ? !matches.isFetchNextPageError && <Problem error={matches.error} />
            : !continuationError && <Problem error={historyError} />}
          {!searchActive && historyError && !current.hasNextPage && (
            <Button
              variant={ButtonVariant.Secondary}
              disabled={current.isFetching}
              onClick={refreshRevisions}
            >
              {t("retry")}
            </Button>
          )}
          {/* A failed read has no result, so it is not an empty result. */}
          <p
            role="status"
            aria-live="polite"
            aria-atomic="true"
            className={
              revisions.isSuccess && history.length ? "dui-sr-only" : undefined
            }
          >
            {revisions.isPending ? (
              t("loading")
            ) : revisions.isSuccess ? (
              history.length ? (
                plural("revisionsFound", history.length)
              ) : (
                <small>{t("empty")}</small>
              )
            ) : null}
          </p>
          {!revisions.isPending && history.length ? (
            <RevisionHistory
              key={search}
              history={history}
              hasNextPage={revisions.hasNextPage}
            />
          ) : null}
          <div className="row">
            <More list={revisions} />
            {continuationError && (
              <>
                <p ref={continuationErrorArea} role="alert" tabIndex={-1}>
                  {continuationError.message}
                </p>
                <Button
                  variant={ButtonVariant.Secondary}
                  disabled={revisions.isFetching}
                  onClick={() => void revisions.fetchNextPage()}
                >
                  {t("retry")}
                </Button>
              </>
            )}
          </div>
        </>
      )}
    </div>
  );
}
