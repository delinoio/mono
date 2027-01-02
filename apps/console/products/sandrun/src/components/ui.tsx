// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { type FetchStatus, onlineManager } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { CopyValue as DelinoCopyValue } from "delino-ui/copy-value";
import { DetailItem } from "delino-ui/detail-list";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader as DelinoPageHeader } from "delino-ui/page-header";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  type AlertDialogContentProps,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  type DialogOpening,
  DialogTitle,
  useDialogOpening,
} from "delino-ui/dialog";
import { SecretDialog as DelinoSecretDialog } from "delino-ui/secret-dialog";
import { ShortId as DelinoShortId } from "delino-ui/short-id";
import { ListSkeleton } from "delino-ui/skeleton";
import { toast } from "delino-ui/toast";
import {
  createContext,
  type FormEvent,
  type ReactNode,
  useContext,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { isTerminalError } from "../../../../src/shared/errors.ts";
import { useAuth } from "../auth.tsx";
import { errorMessage } from "../format.ts";
import { type Translate, useI18n, useLatestTranslate } from "../i18n.ts";
import { useRouter } from "../router.tsx";

const WorkspaceHiddenContext = createContext(false);

/**
 * Keeps workspace dialogs mounted while the embedded shell hides the
 * workspace for a failed organization read. Dialog portals stay outside the
 * hidden wrapper, so their open state must be suspended to hide the panel and
 * backdrop and release the modal layer. The content stays mounted to restore
 * its draft state after a successful retry.
 */
export function WorkspaceHiddenProvider({
  hidden,
  children,
}: {
  hidden: boolean;
  children: ReactNode;
}) {
  return (
    <WorkspaceHiddenContext.Provider value={hidden}>
      {children}
    </WorkspaceHiddenContext.Provider>
  );
}

export function PageHeader({
  title,
  description,
  action,
}: {
  title: string;
  description?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <DelinoPageHeader
      className="page-header"
      title={title}
      description={description}
      action={action}
    />
  );
}

/** Shows a failed action in a toast. */
function toastError(error: unknown, t: Translate): void {
  toast.error(errorMessage(error, t));
}

/** Tracks direct action sign-in notices for the current route visit. */
export function useActionSignInNotice() {
  const t = useLatestTranslate();
  const { isCurrentVisit } = useRouter();
  // An action can fail after the language changed. The fallback message of
  // that failure must use the catalog that is current when it is reported,
  // not the one of the render that started the action.
  const actionSequence = useRef(0);
  const [result, setResult] = useState<{
    visit: typeof isCurrentVisit;
    sequence: number;
    error: ConnectError | undefined;
  }>();

  function startAction() {
    const sequence = ++actionSequence.current;
    function reportResult(error?: ConnectError) {
      if (!isCurrentVisit()) return;
      // A success also supersedes a delayed failure from an older action.
      setResult((current) =>
        current?.visit === isCurrentVisit && current.sequence > sequence
          ? current
          : { visit: isCurrentVisit, sequence, error },
      );
    }

    return {
      reportSuccess: () => reportResult(),
      reportError: (error: unknown) => {
        // A failure from an action of an earlier visit belongs to the page
        // that started it, so it does not show a toast on another page.
        if (!isCurrentVisit()) return;
        if (
          error instanceof ConnectError &&
          error.code === Code.Unauthenticated
        ) {
          reportResult(error);
        } else {
          toastError(error, t);
        }
      },
    };
  }

  return {
    // A batched leave and return can reuse this component for a new visit.
    signInError: result?.visit === isCurrentVisit ? result.error : undefined,
    startAction,
    reportActionError: (error: unknown) => startAction().reportError(error),
  };
}

/** A loading placeholder for a list. */
export function Loading({ label }: { label?: string }) {
  const { t } = useI18n();
  return (
    <ListSkeleton className="loading" label={label ?? t("common.loading")} />
  );
}

export function SignInAction({ variant }: { variant?: ButtonVariant }) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <>
      <Button
        type="button"
        variant={variant}
        pendingAnnouncement={t("common.loading")}
        onClick={() => auth.signIn()}
      >
        {t("signIn.action")}
      </Button>
      {auth.signInFailed ? (
        <p className="sign-in-failure" role="alert">
          {t("signIn.failed")}
        </p>
      ) : null}
    </>
  );
}

/** A failed request with the recovery action for its error. */
export function ErrorNotice({
  title,
  error,
  onRetry,
  retryLabel,
  retryAriaLabel,
}: {
  title?: string;
  error: unknown;
  /** A returned Promise keeps the retry pending until it settles. */
  onRetry?: () => unknown;
  /** Replaces the "Try again" label when the action is not a plain retry. */
  retryLabel?: string;
  /** Names the retried operation when several retries share a page. */
  retryAriaLabel?: string;
}) {
  const { t } = useI18n();
  if (error instanceof ConnectError && error.code === Code.Unauthenticated) {
    return (
      <div className="notice notice-error">
        <p role="alert">{errorMessage(error, t)}</p>
        <SignInAction variant={ButtonVariant.Secondary} />
      </div>
    );
  }
  const message = errorMessage(error, t, title === undefined ? undefined : "");
  return (
    <div className="notice notice-error" role="alert">
      <p>{title ? t("errors.titled", { title, message }) : message}</p>
      {onRetry ? (
        <Button
          type="button"
          variant={ButtonVariant.Secondary}
          aria-label={retryAriaLabel}
          pendingAnnouncement={t("common.loading")}
          onClick={onRetry}
        >
          {retryLabel ?? t("common.tryAgain")}
        </Button>
      ) : null}
    </div>
  );
}

interface BoundaryQuery<T> {
  data: T | undefined;
  error: unknown;
  isPending: boolean;
  isFetching: boolean;
  /** `paused` marks a refresh that waits for the network to return. */
  fetchStatus: FetchStatus;
  isFetchNextPageError?: boolean;
  dataUpdatedAt?: number;
  refetch: () => unknown;
  retryNextPage?: () => unknown;
}

/**
 * A refresh is in flight or paused offline. A paused refresh reports
 * `isFetching: false`, but a continuation request would only join it.
 */
function isRefreshing(query: Pick<BoundaryQuery<unknown>, "fetchStatus">) {
  return query.fetchStatus !== "idle";
}

type QueryData<T> = Pick<BoundaryQuery<T>, "data" | "error" | "dataUpdatedAt">;

/** The stable object of loaded data that a continuation keeps. */
function refreshFailureKey(data: unknown): object | undefined {
  if (typeof data !== "object" || data === null) return undefined;
  if ("pages" in data && Array.isArray(data.pages)) {
    const first: unknown = data.pages[0];
    if (typeof first === "object" && first !== null) return first;
  }
  return data;
}

/**
 * Loaded data that a terminal error retired from view, keyed by its stable
 * page object and recording its data update time at the failure. A later
 * transient failure while retrying cannot make the retired content usable
 * again. A successful read advances the data update time, also when
 * structural sharing keeps the same page object, and ends the retirement.
 */
const retiredData = new WeakMap<object, number>();

function isRetiredData(query: QueryData<unknown>): boolean {
  if (query.data === undefined) return false;
  const key = refreshFailureKey(query.data);
  if (key === undefined) return false;
  const retiredAt = retiredData.get(key);
  if (retiredAt === undefined) return false;
  if ((query.dataUpdatedAt ?? 0) > retiredAt) {
    retiredData.delete(key);
    return false;
  }
  return true;
}

export function showsFullError(query: QueryData<unknown>): boolean {
  if (
    query.data !== undefined &&
    query.error != null &&
    isTerminalError(query.error)
  ) {
    const key = refreshFailureKey(query.data);
    if (key !== undefined) retiredData.set(key, query.dataUpdatedAt ?? 0);
  }
  return (
    isRetiredData(query) ||
    (query.error != null &&
      (query.data === undefined || isTerminalError(query.error)))
  );
}

/** Returns the data that remains available behind the query boundary. */
export function usableQueryData<T>(query: QueryData<T> | undefined) {
  return query === undefined || showsFullError(query) ? undefined : query.data;
}

export function RefreshFailedNotice({
  query,
  retryAriaLabel,
}: {
  query: Pick<BoundaryQuery<unknown>, "error" | "isFetching" | "refetch">;
  retryAriaLabel?: string;
}) {
  const { t } = useI18n();
  return (
    <div className="notice notice-error" role="alert">
      <p>
        {t("errors.refreshFailed", {
          message: errorMessage(query.error, t),
        })}
      </p>
      <Button
        type="button"
        variant={ButtonVariant.Secondary}
        aria-label={retryAriaLabel}
        disabled={query.isFetching}
        onClick={() => query.refetch()}
      >
        {t("common.tryAgain")}
      </Button>
    </div>
  );
}

/**
 * A failed refresh of the loaded pages. The marker follows the first cached
 * page, which a continuation keeps until it appends a page, and records the
 * page count and data update time at the failure. A continuation that adds
 * pages keeps the failed refresh visible because it cannot establish whether
 * the loaded rows still belong in the list. Only a refresh of the loaded pages
 * clears the marker: its data update time advances without adding pages, also
 * when structural sharing keeps the same page object.
 */
interface RefreshFailure {
  error: unknown;
  pages: number;
  updatedAt: number;
}

const refreshFailures = new WeakMap<object, RefreshFailure>();

/** Keeps loaded content mounted during a transient refresh failure. */
export function QueryBoundary<T>({
  query,
  loading,
  errorTitle,
  retryAriaLabel,
  children,
}: {
  query: BoundaryQuery<T>;
  loading: string;
  errorTitle?: string;
  retryAriaLabel?: string;
  children: (data: T) => ReactNode;
}) {
  const { t } = useI18n();
  const failureKey = refreshFailureKey(query.data);
  const pageCount = loadedPageCount(query.data);
  const updatedAt = query.dataUpdatedAt ?? 0;
  let refreshFailure: RefreshFailure | undefined;
  if (failureKey !== undefined) {
    refreshFailure = refreshFailures.get(failureKey);
    if (
      query.error != null &&
      !query.isFetchNextPageError &&
      query.fetchStatus === "idle" &&
      !showsFullError(query)
    ) {
      refreshFailure = { error: query.error, pages: pageCount, updatedAt };
      refreshFailures.set(failureKey, refreshFailure);
    } else if (
      refreshFailure !== undefined &&
      query.error == null &&
      query.fetchStatus === "idle" &&
      updatedAt > refreshFailure.updatedAt
    ) {
      if (pageCount > refreshFailure.pages) {
        refreshFailure = { ...refreshFailure, pages: pageCount, updatedAt };
        refreshFailures.set(failureKey, refreshFailure);
      } else {
        refreshFailures.delete(failureKey);
        refreshFailure = undefined;
      }
    }
  }
  if (showsFullError(query)) {
    return (
      <ErrorNotice
        title={errorTitle}
        error={query.error}
        retryAriaLabel={retryAriaLabel}
        onRetry={() => query.refetch()}
      />
    );
  }
  if (query.isPending || query.data === undefined) {
    if (query.fetchStatus === "paused") {
      return (
        <div className="notice" role="status">
          <p>{t("common.loadingPausedOffline")}</p>
        </div>
      );
    }
    return <Loading label={loading} />;
  }
  return (
    <>
      {refreshFailure !== undefined ? (
        <RefreshFailedNotice
          query={{
            error: refreshFailure.error,
            isFetching: query.isFetching,
            refetch: query.refetch,
          }}
          retryAriaLabel={retryAriaLabel}
        />
      ) : null}
      {query.isFetchNextPageError &&
      !query.isFetching &&
      query.retryNextPage ? (
        <ErrorNotice error={query.error} onRetry={query.retryNextPage} />
      ) : null}
      {children(query.data)}
    </>
  );
}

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

function loadedPageCount(data: unknown): number {
  if (typeof data !== "object" || data === null || !("pages" in data)) {
    return 0;
  }
  return Array.isArray(data.pages) ? data.pages.length : 0;
}

interface PendingPageLoad {
  /** Number of loaded pages when the request started. */
  pages: number;
  /** List content before the pagination controls. */
  list: HTMLElement | null;
  /** Last control of that content before the request started. */
  anchor: HTMLElement | null;
  /** Whether focus was inside the pagination controls when the request started. */
  focusOwned: boolean;
}

/** Retries the continuation separately from a refresh of the loaded pages. */
export function ListPagination({
  query,
  onRestart,
  repeatedContinuation = false,
}: {
  query: BoundaryQuery<unknown> & {
    hasNextPage: boolean;
    isFetchNextPageError: boolean;
    fetchNextPage: (options: { cancelRefetch: boolean }) => unknown;
  };
  /**
   * Restarts the list from its first page. When set, a continuation that the
   * server rejects as `invalid_argument` (an expired or invalid page token)
   * offers this action instead of retrying the same token, which can never
   * succeed. Other failures keep retrying with the same token.
   */
  onRestart?: () => unknown;
  /**
   * The loaded pages end with a continuation token that the chain already
   * used. The list keeps its rows and offers a restart from the first page.
   */
  repeatedContinuation?: boolean;
}) {
  const { t } = useI18n();
  const wrapperRef = useRef<HTMLDivElement>(null);
  const pendingLoad = useRef<PendingPageLoad | null>(null);

  useLayoutEffect(() => {
    const onFocusIn = (event: FocusEvent) => {
      const pending = pendingLoad.current;
      if (pending === null) return;
      const target = event.target;
      if (!(target instanceof Node)) return;
      const wrapper = wrapperRef.current;
      if (wrapper?.contains(target)) {
        pending.focusOwned = true;
      } else if (
        target !== document.body &&
        target !== document.documentElement
      ) {
        pending.focusOwned = false;
      }
    };
    document.addEventListener("focusin", onFocusIn);
    return () => document.removeEventListener("focusin", onFocusIn);
  }, []);

  useLayoutEffect(() => {
    const pending = pendingLoad.current;
    if (pending === null || isRefreshing(query)) return;
    const wrapper = wrapperRef.current;
    const active = document.activeElement;
    const activeInside =
      wrapper !== null &&
      active !== null &&
      active.isConnected &&
      wrapper.contains(active);
    const activeOutside =
      active !== null &&
      active.isConnected &&
      active !== document.body &&
      active !== document.documentElement &&
      !activeInside;
    const ownsFocus = !activeOutside && (pending.focusOwned || activeInside);
    if (query.isFetchNextPageError) {
      pendingLoad.current = null;
      if (!ownsFocus) return;
      const retry = wrapper ? tabbableElements(wrapper)[0] : undefined;
      retry?.focus({ preventScroll: true });
      return;
    }
    if (loadedPageCount(query.data) <= pending.pages) return;
    pendingLoad.current = null;
    if (!ownsFocus) return;
    const anchor = pending.anchor;
    if (anchor?.isConnected && anchor.tabIndex >= 0) {
      anchor.focus({ preventScroll: true });
      return;
    }
    if (pending.list?.isConnected) {
      tabbableElements(pending.list)[0]?.focus({ preventScroll: true });
    }
  }, [query.data, query.fetchStatus, query.isFetchNextPageError]);

  if (showsFullError(query)) return null;

  const busy = isRefreshing(query);
  if (repeatedContinuation) {
    const restart = onRestart ?? (() => query.refetch());
    return (
      <div className="list-pagination" ref={wrapperRef}>
        <div className="notice notice-error" role="alert">
          <p>{t("errors.repeatedContinuation")}</p>
          <Button
            type="button"
            variant={ButtonVariant.Secondary}
            disabled={busy}
            pendingAnnouncement={t("common.loading")}
            onClick={restart}
          >
            {t("common.startOver")}
          </Button>
        </div>
      </div>
    );
  }
  if (!query.hasNextPage) return null;

  const loadMore = () => {
    if (isRefreshing(query)) return;
    const wrapper = wrapperRef.current;
    const sibling = wrapper?.previousElementSibling;
    const list = sibling instanceof HTMLElement ? sibling : null;
    const focusable = list ? tabbableElements(list) : [];
    const active = document.activeElement;
    const focusOwned =
      wrapper !== null && active !== null && wrapper.contains(active);
    pendingLoad.current = {
      pages: loadedPageCount(query.data),
      list,
      anchor: focusable[focusable.length - 1] ?? null,
      focusOwned,
    };
    return query.fetchNextPage({ cancelRefetch: false });
  };
  if (query.isFetchNextPageError && !busy) {
    if (
      onRestart &&
      query.error instanceof ConnectError &&
      query.error.code === Code.InvalidArgument
    ) {
      return (
        <div className="list-pagination" ref={wrapperRef}>
          <ErrorNotice
            error={query.error}
            retryLabel={t("common.startOver")}
            onRetry={onRestart}
          />
        </div>
      );
    }
    return (
      <div className="list-pagination" ref={wrapperRef}>
        <ErrorNotice error={query.error} onRetry={loadMore} />
      </div>
    );
  }
  return (
    <div className="list-pagination" ref={wrapperRef}>
      <Button
        variant={ButtonVariant.Secondary}
        disabled={busy}
        focusableWhenDisabled={pendingLoad.current !== null}
        onClick={loadMore}
      >
        {t("common.showMore")}
      </Button>
    </div>
  );
}

export function Empty({
  title,
  children,
  action,
}: {
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <EmptyState
      className="empty"
      title={title}
      description={children}
      action={action}
    />
  );
}

/** A state label; failures use the danger color, active states the accent. */
export function StateBadge({
  text,
  tone = BadgeVariant.Neutral,
}: {
  text: string;
  tone?: BadgeVariant;
}) {
  return <Badge variant={tone}>{text}</Badge>;
}

/**
 * Shows a new secret once, with a copy action. The console keeps the
 * secret only in component state and drops it when the dialog closes.
 */
export function SecretDialog({
  title,
  label,
  secret,
  hint,
  onClose,
}: {
  title: string;
  label: string;
  secret: string | undefined;
  hint?: ReactNode;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const workspaceHidden = useContext(WorkspaceHiddenContext);
  if (workspaceHidden) return null;
  return (
    <DelinoSecretDialog
      title={title}
      description={t("secretDialog.description")}
      label={label}
      secret={secret}
      hint={hint}
      doneLabel={t("common.done")}
      copyLabel={t("common.copy")}
      copiedMessage={t("common.copied")}
      copyFailedMessage={t("common.copyFailed")}
      pendingAnnouncement={t("common.loading")}
      onClose={onClose}
    />
  );
}

/**
 * An explicit confirmation step for a destructive action. The cancel
 * button comes first and gets the focus; Escape closes the dialog.
 * Check the opening before redirecting after a successful request. Cache
 * invalidation belongs to the request and runs even after dismissal.
 * While the browser is offline, the confirm action stays disabled. React
 * Query would otherwise pause the request, close the dialog and send the
 * destructive request silently when the network returns. While the confirm
 * action is unavailable, focus moves to Cancel inside the alert, and a failed
 * request gives focus back to the confirm action for a retry.
 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  confirmDisabled = false,
  pendingKey,
  finalFocus,
  onConfirm,
  onOpenChange,
}: {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  confirmDisabled?: boolean;
  /**
   * Identifies the confirmed target. While a request for this key is in
   * flight, the confirm action stays disabled even if the dialog was closed
   * and reopened for the same target. Without a key, the pending state is
   * tied to one opening of the dialog.
   */
  pendingKey?: string;
  /** Where focus goes when the confirmation closes. */
  finalFocus?: AlertDialogContentProps["finalFocus"];
  onConfirm: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useI18n();
  const workspaceHidden = useContext(WorkspaceHiddenContext);
  const suspended = workspaceHidden && open;
  const [error, setError] = useState<unknown>();
  const [pending, setPending] = useState(false);
  // In-flight keys outlive one opening. The ref guards a second click before
  // the next render and the state re-renders the disabled button.
  const inFlightRef = useRef(new Set<string>());
  const [inFlight, setInFlight] = useState<ReadonlySet<string>>(new Set());
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    setPending(false);
    setError(undefined);
  }
  const confirmRef = useRef<HTMLButtonElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  // Set when the confirm action sends a request. A browser drops the focus
  // of a disabled button, so a failed request uses this flag to give focus
  // back to the confirm action for a retry.
  const confirmAttempted = useRef(false);

  const online = useSyncExternalStore(
    (notify) => onlineManager.subscribe(notify),
    () => onlineManager.isOnline(),
    () => true,
  );
  const dialogOpening = useDialogOpening(open);
  const keyInFlight = pendingKey !== undefined && inFlight.has(pendingKey);
  const confirmUnavailable =
    pending || keyInFlight || confirmDisabled || !online;
  useLayoutEffect(() => {
    if (!open) {
      confirmAttempted.current = false;
      return;
    }
    const active = document.activeElement;
    if (confirmUnavailable) {
      // A browser drops the focus of a button that becomes disabled, to the
      // body outside the alert. Keep the focus on Cancel, which stays enabled,
      // while the confirm action is unavailable.
      if (
        active === confirmRef.current ||
        active === null ||
        active === document.body
      ) {
        cancelRef.current?.focus();
      }
      return;
    }
    if (!confirmAttempted.current) return;
    confirmAttempted.current = false;
    // A failed request keeps the alert open with the error notice. Put focus
    // back on the confirm action so that it is the keyboard retry control.
    if (
      active === null ||
      active === document.body ||
      active === cancelRef.current
    ) {
      confirmRef.current?.focus();
    }
  }, [open, confirmUnavailable]);
  const confirm = async () => {
    if (pending || confirmDisabled || !onlineManager.isOnline()) return;
    if (pendingKey !== undefined && inFlightRef.current.has(pendingKey)) return;
    const opening = dialogOpening.begin();
    confirmAttempted.current = true;
    setPending(true);
    setError(undefined);
    if (pendingKey !== undefined) {
      inFlightRef.current.add(pendingKey);
      setInFlight(new Set(inFlightRef.current));
    }
    try {
      await onConfirm(opening);
      if (opening.isCurrent()) onOpenChange(false);
    } catch (e) {
      if (opening.isCurrent()) setError(e);
    } finally {
      if (pendingKey !== undefined) {
        // Release the key even after the dialog closed, so a later opening
        // for the same target can confirm once the request has settled.
        inFlightRef.current.delete(pendingKey);
        setInFlight(new Set(inFlightRef.current));
      }
      if (opening.isCurrent()) setPending(false);
    }
  };
  return (
    <AlertDialog
      open={open && !workspaceHidden}
      onOpenChange={(next) => {
        if (!next) {
          dialogOpening.end();
          setPending(false);
          setError(undefined);
        }
        onOpenChange(next);
      }}
    >
      <AlertDialogContent keepMounted={suspended} finalFocus={finalFocus}>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription>{description}</AlertDialogDescription>
        {error !== undefined ? <ErrorNotice error={error} /> : null}
        {online ? null : (
          <div className="notice notice-error" role="alert">
            <p>{t("common.offlineConfirm")}</p>
          </div>
        )}
        <AlertDialogActions>
          <AlertDialogClose ref={cancelRef}>
            {t("common.cancel")}
          </AlertDialogClose>
          <Button
            ref={confirmRef}
            variant={ButtonVariant.Danger}
            disabled={confirmUnavailable}
            pendingAnnouncement={t("common.loading")}
            onClick={confirm}
          >
            {confirmLabel}
          </Button>
        </AlertDialogActions>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** How far a pending form submission has progressed. */
enum FormSubmitPhase {
  Idle = "idle",
  Saving = "saving",
  Refreshing = "refreshing",
}

/** Controls for one pending form submission. */
interface FormSubmission {
  /**
   * Marks that the server accepted the change. The dialog announces that the
   * change is saved and that data is refreshing; Cancel is disabled because
   * it can no longer undo the change. A dismissed opening ignores this call.
   */
  saved(): void;
}

/** How far to keep a revealed control from the dialog scrollport edge. */
const REVEAL_MARGIN_PX = 8;

/** The field error message that an invalid control describes, if shown. */
function invalidFieldError(control: HTMLElement): HTMLElement | undefined {
  // Read the error from the field container: the UI SDK connects
  // `aria-describedby` after the commit, but the error text is already in the
  // document when this layout effect runs.
  const field = control.closest(".dui-text-field, .dui-radio-field");
  const fieldError = field?.querySelector<HTMLElement>(
    ".dui-text-field-error, .dui-radio-field-error",
  );
  if (fieldError && (fieldError.textContent?.trim() ?? "") !== "") {
    return fieldError;
  }
  const describedBy = control.getAttribute("aria-describedby");
  if (describedBy === null) return undefined;
  for (const id of describedBy.split(/\s+/)) {
    if (id === "") continue;
    const element = control.ownerDocument.getElementById(id);
    if (
      element?.matches(".dui-text-field-error, .dui-radio-field-error") &&
      (element.textContent?.trim() ?? "") !== ""
    ) {
      return element;
    }
  }
  return undefined;
}

/** The nearest ancestor that scrolls the control vertically. */
function scrollableAncestor(control: HTMLElement): HTMLElement | undefined {
  const view = control.ownerDocument.defaultView;
  if (view === null) return undefined;
  for (
    let parent = control.parentElement;
    parent !== null;
    parent = parent.parentElement
  ) {
    const overflowY = view.getComputedStyle(parent).overflowY;
    if (
      (overflowY === "auto" || overflowY === "scroll") &&
      parent.scrollHeight > parent.clientHeight
    ) {
      return parent;
    }
  }
  return undefined;
}

/**
 * Reveals the invalid control and its linked error message in the dialog
 * scrollport. When both fit, they are centered together. When the dialog is
 * too short for both, the focused control stays fully visible near the top so
 * its focus ring and value remain readable, and the error begins below it.
 */
function revealInvalidField(control: HTMLElement) {
  const scroller = scrollableAncestor(control);
  if (scroller === undefined) {
    control.scrollIntoView({ block: "center" });
    return;
  }
  const error = invalidFieldError(control);
  const controlBox = control.getBoundingClientRect();
  const errorBox = (error ?? control).getBoundingClientRect();
  const top = Math.min(controlBox.top, errorBox.top);
  const bottom = Math.max(controlBox.bottom, errorBox.bottom);
  const viewTop = scroller.getBoundingClientRect().top + scroller.clientTop;
  const visibleHeight = scroller.clientHeight;
  const height = bottom - top;
  if (height <= visibleHeight) {
    scroller.scrollTop += top - (viewTop + (visibleHeight - height) / 2);
    return;
  }
  const margin = Math.min(
    REVEAL_MARGIN_PX,
    Math.max(0, (visibleHeight - controlBox.height) / 2),
  );
  scroller.scrollTop += controlBox.top - (viewTop + margin);
}

/** A dialog with a form and one submit button. */
export function FormDialog({
  open,
  title,
  description,
  submitLabel,
  validate,
  onSubmit,
  onOpenChange,
  children,
  wide = false,
  submitDisabled = false,
  conflictValue,
}: {
  open: boolean;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  /** Disables the submit button, for example while there is nothing to submit. */
  submitDisabled?: boolean;
  /**
   * The value that an `AlreadyExists` rejection is about, such as a unique
   * name. A change removes that rejection, which no longer describes the
   * draft. Other errors stay until the next submit.
   */
  conflictValue?: string;
  /** A wider panel for forms with several fields per row. */
  wide?: boolean;
  /**
   * Checks the fields before a submit. Return `false` after showing field
   * errors: `onSubmit` does not run, and the dialog moves to the first invalid
   * field.
   */
  validate?: () => boolean;
  /**
   * Apply dialog follow-up only while the opening is current. Refresh data either way.
   * Call `submission.saved()` after the server accepts the change and before
   * waiting for data refresh.
   */
  onSubmit: (
    opening: DialogOpening,
    submission: FormSubmission,
  ) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  /**
   * Renders the fields. A function receives the message of an `AlreadyExists`
   * rejection, so the form can show it beside the field that it describes
   * instead of in the error notice below the fields.
   */
  children: ReactNode | ((conflict: string | undefined) => ReactNode);
}) {
  const { t } = useI18n();
  const workspaceHidden = useContext(WorkspaceHiddenContext);
  const suspended = workspaceHidden && open;
  const [error, setError] = useState<unknown>();
  const [phase, setPhase] = useState(FormSubmitPhase.Idle);
  const pending = phase !== FormSubmitPhase.Idle;
  const refreshing = phase === FormSubmitPhase.Refreshing;
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    setPhase(FormSubmitPhase.Idle);
    setError(undefined);
  }
  const [rejectedValue, setRejectedValue] = useState(conflictValue);
  if (conflictValue !== rejectedValue) {
    setRejectedValue(conflictValue);
    if (error instanceof ConnectError && error.code === Code.AlreadyExists) {
      setError(undefined);
    }
  }
  const dialogOpening = useDialogOpening(open);
  const form = useRef<HTMLFormElement>(null);
  // Counts the rejected submits, so that each one moves to the invalid field.
  const [rejections, setRejections] = useState(0);
  // A field that owns the rejected value shows an `AlreadyExists` message
  // inline, so the submit moves to that field instead of an error notice.
  const showsInlineConflict = (value: unknown): value is ConnectError =>
    typeof children === "function" &&
    value instanceof ConnectError &&
    value.code === Code.AlreadyExists;
  // A long form on a short screen can show no sign of a failed submit. The
  // fields stay enabled for a rejected submit, so their invalid state is in
  // the document of this commit.
  useLayoutEffect(() => {
    if (rejections === 0) return;
    const invalid = form.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]',
    );
    if (invalid === null || invalid === undefined) return;
    invalid.focus({ preventScroll: true });
    revealInvalidField(invalid);
  }, [rejections]);
  // The control that held the focus at the submit. A browser drops the focus of
  // a control when its fieldset is disabled, also for a submit that only shows
  // a validation error, so give it back when the fields are enabled again.
  const submittedFrom = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (pending) return;
    const target = submittedFrom.current;
    submittedFrom.current = null;
    const active = document.activeElement;
    if (open && (active === null || active === document.body)) target?.focus();
  }, [open, pending]);
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!open || pending || submitDisabled) return;
    if (validate?.() === false) {
      setError(undefined);
      setRejections((count) => count + 1);
      return;
    }
    const opening = dialogOpening.begin();
    const focused = document.activeElement;
    submittedFrom.current =
      focused instanceof HTMLElement && event.currentTarget.contains(focused)
        ? focused
        : null;
    setPhase(FormSubmitPhase.Saving);
    setError(undefined);
    try {
      await onSubmit(opening, {
        saved: () => {
          if (!opening.isCurrent()) return;
          setPhase((current) =>
            current === FormSubmitPhase.Saving
              ? FormSubmitPhase.Refreshing
              : current,
          );
        },
      });
    } catch (e) {
      if (opening.isCurrent()) {
        setError(e);
        if (showsInlineConflict(e)) {
          setRejections((count) => count + 1);
        }
      }
    } finally {
      if (opening.isCurrent()) setPhase(FormSubmitPhase.Idle);
    }
  };
  const conflict = showsInlineConflict(error)
    ? errorMessage(error, t)
    : undefined;
  return (
    <Dialog
      open={open && !workspaceHidden}
      onOpenChange={(next) => {
        if (!next) {
          dialogOpening.end();
          submittedFrom.current = null;
          setPhase(FormSubmitPhase.Idle);
          setError(undefined);
        }
        onOpenChange(next);
      }}
    >
      <DialogContent
        wide={wide}
        keepMounted={suspended}
        className={wide ? "dialog-wide" : undefined}
      >
        <DialogTitle>{title}</DialogTitle>
        {description ? (
          <DialogDescription>{description}</DialogDescription>
        ) : null}
        {/* Outside the busy form: an aria-busy container suppresses live
            announcements for its descendants until the busy state clears. */}
        {pending ? (
          <p className="muted form-status" role="status">
            {t(refreshing ? "common.savedRefreshing" : "common.saving")}
          </p>
        ) : null}
        <form
          ref={form}
          className="form"
          onSubmit={submit}
          noValidate
          aria-busy={pending ? true : undefined}
        >
          {/* The fields stay disabled while a request is in flight: the request
              holds the values from the submit, so a later edit would be dropped
              when a successful request closes the form. Cancel can close the
              form while the write is in flight; once the server accepts the
              change, Cancel is disabled because it cannot undo that change. */}
          <fieldset
            className="form-fields"
            disabled={pending}
            aria-busy={pending ? true : undefined}
          >
            {typeof children === "function" ? children(conflict) : children}
          </fieldset>
          {error !== undefined && conflict === undefined ? (
            <ErrorNotice error={error} />
          ) : null}
          <DialogActions>
            <DialogClose disabled={refreshing}>
              {t("common.cancel")}
            </DialogClose>
            <Button
              type="submit"
              disabled={pending || submitDisabled}
              data-pending={pending ? "" : undefined}
              aria-busy={pending ? true : undefined}
            >
              {submitLabel}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** A label and value pair of a details list. */
export function Detail({
  term,
  children,
}: {
  term: string;
  children: ReactNode;
}) {
  return (
    <DetailItem className="detail" term={term}>
      {children}
    </DetailItem>
  );
}

/** Shortens a UUID while keeping the full value available in a disclosure. */
export function ShortId({ id }: { id: string }) {
  return <DelinoShortId id={id} expandable className="short-id" />;
}

/** Copies a value to the clipboard and reports the result in a toast. */
export async function copyText(value: string, t: Translate): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(value);
    toast.success(t("common.copied"));
    return true;
  } catch {
    toast.error(t("common.copyFailed"));
    return false;
  }
}

/**
 * A value to copy, such as a `runs-on` label or a webhook URL. The label is
 * translated again when the copy settles, so a delayed notice keeps the
 * copied target's identity in the active language.
 */
export function CopyValue({
  label,
  value,
}: {
  label: (t: Translate) => string;
  value: string;
}) {
  const { t } = useI18n();
  // The copy toast follows the clipboard write, so it uses the language active then.
  const latestT = useLatestTranslate();
  const labelText = label(t);
  return (
    <DelinoCopyValue
      className="copy-value"
      label={labelText}
      value={value}
      copyLabel={t("common.copy")}
      copyAriaLabel={t("common.copyValue", { label: labelText })}
      onCopied={() =>
        toast.success(latestT("common.copiedValue", { label: label(latestT) }))
      }
      onCopyError={() =>
        toast.error(
          latestT("common.copyFailedValue", { label: label(latestT) }),
        )
      }
      size={ButtonSize.Small}
    />
  );
}
