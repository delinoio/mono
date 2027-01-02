// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { type FetchStatus } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { DetailItem } from "delino-ui/detail-list";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader as DelinoPageHeader } from "delino-ui/page-header";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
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
import { ListSkeleton } from "delino-ui/skeleton";
import { toast } from "delino-ui/toast";
import {
  createContext,
  type FormEvent,
  type ReactNode,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { isTerminalError } from "../../../../src/shared/errors.ts";
import { useAuth } from "../auth.tsx";
import { errorMessageWithCode } from "../format.ts";
import {
  type MessageKey,
  type Translate,
  useI18n,
  useLatestTranslate,
} from "../i18n.ts";
import { useRouter } from "../router.tsx";
import { shouldAutoFocus } from "../viewport.ts";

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

/** Extra detail for a failed action toast. */
export interface ActionFailureContext {
  /** Catalog key for the detail text under the error message. */
  key: MessageKey;
  /** Values for the placeholders in that text. */
  values?: Readonly<Record<string, string | number>>;
}

/** Shows a failed action in a toast and returns its ID. */
function toastError(
  error: unknown,
  t: Translate,
  context?: ActionFailureContext,
): string {
  const message = errorMessageWithCode(error, t);
  if (context === undefined) return toast.error(message);
  return toast.error(message, {
    description: t(context.key, context.values),
  });
}

/** Shows direct action feedback for the visit that started the action. */
export function useActionSignInNotice() {
  const { isCurrentVisit } = useRouter();
  // The language menu stays enabled while an action is pending, so the
  // failure toast uses the language selected when the action fails, not the
  // language of the render that started it.
  const t = useLatestTranslate();
  const nextAttempt = useRef(0);
  const latestOutcome = useRef(0);
  const activeVisit = useRef<typeof isCurrentVisit>(undefined);
  const toastIds = useRef<Set<string>>(new Set());
  const [failure, setFailure] = useState<{
    visit: typeof isCurrentVisit;
    error: ConnectError;
  }>();

  // Failure feedback belongs only to the visit that showed it. A batched
  // leave and return can reuse this component for a new visit, so the cleanup
  // follows the visit identity as well as unmounting.
  useLayoutEffect(() => {
    activeVisit.current = isCurrentVisit;
    const ids = new Set<string>();
    toastIds.current = ids;
    return () => {
      if (activeVisit.current === isCurrentVisit) {
        activeVisit.current = undefined;
      }
      for (const id of ids) toast.dismiss(id);
      if (toastIds.current === ids) toastIds.current = new Set();
    };
  }, [isCurrentVisit]);

  const isActiveVisit = () =>
    activeVisit.current === isCurrentVisit && isCurrentVisit();

  /**
   * Runs an action and reports its outcome. `confirmed` reports whether the
   * transcript already records the action's outcome, such as a permission
   * answer or a stopped turn. A failure that follows then counts as success
   * and asks the user to repeat nothing. `failure` adds detail to an error
   * toast that names the failed action.
   */
  async function runAction(
    action: () => Promise<void>,
    confirmed?: () => boolean,
    failure?: ActionFailureContext,
  ) {
    const attempt = ++nextAttempt.current;
    const recordOutcome = (error?: ConnectError) => {
      if (attempt < latestOutcome.current) return;
      latestOutcome.current = attempt;
      setFailure(
        error === undefined ? undefined : { visit: isCurrentVisit, error },
      );
    };
    try {
      await action();
      if (isActiveVisit()) recordOutcome();
    } catch (error) {
      if (!isActiveVisit()) return;
      if (confirmed?.()) {
        recordOutcome();
        return;
      }
      if (
        error instanceof ConnectError &&
        error.code === Code.Unauthenticated
      ) {
        recordOutcome(error);
      } else {
        toastIds.current.add(toastError(error, t, failure));
      }
    }
  }

  return {
    // A batched leave and return can reuse this component for a new visit.
    signInError: failure?.visit === isCurrentVisit ? failure.error : undefined,
    runAction,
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
        {t("auth.signIn")}
      </Button>
      {auth.signInFailed ? (
        <p className="sign-in-failure" role="alert">
          {t("auth.signInFailed")}
        </p>
      ) : null}
    </>
  );
}

/**
 * The notice of a failed shared sign-out with its retry. It does not depend
 * on `isAuthenticated`: the SDK clears the local session before the failure.
 */
export function SignOutFailureNotice() {
  const auth = useAuth();
  const { t } = useI18n();
  if (!auth.signOutFailed) return null;
  return (
    <div className="notice notice-error" role="alert">
      <p>{t("auth.sharedSignOutFailed")}</p>
      <Button
        type="button"
        variant={ButtonVariant.Secondary}
        pendingAnnouncement={t("common.loading")}
        onClick={() => auth.signOut()}
      >
        {t("auth.retrySignOut")}
      </Button>
    </div>
  );
}

/**
 * The notice of a creation reply that lacks the new session. The call
 * succeeded, so no request error exists to show; without this notice the
 * form would stay silent and the user could not tell why nothing happened.
 */
export function IncompleteSessionReplyNotice() {
  const { t } = useI18n();
  return (
    <div className="notice notice-error" role="alert">
      <p>{t("newSession.error.incompleteReply")}</p>
    </div>
  );
}

/** A failed request with the recovery action for its error. */
export function ErrorNotice({
  title,
  error,
  onRetry,
  retryLabel,
}: {
  title?: string;
  error: unknown;
  onRetry?: () => void;
  retryLabel?: string;
}) {
  const { t } = useI18n();
  if (error instanceof ConnectError && error.code === Code.Unauthenticated) {
    return (
      <div className="notice notice-error">
        <p role="alert">{errorMessageWithCode(error, t)}</p>
        <SignInAction variant={ButtonVariant.Secondary} />
      </div>
    );
  }
  return (
    <div className="notice notice-error" role="alert">
      <p>
        {title ? `${title} ` : null}
        {errorMessageWithCode(error, t, title === undefined ? undefined : "")}
      </p>
      {onRetry ? (
        <Button
          type="button"
          variant={ButtonVariant.Secondary}
          aria-label={retryLabel}
          pendingAnnouncement={t("common.loading")}
          onClick={onRetry}
        >
          {t("common.tryAgain")}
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
  refetch: () => unknown;
  retryNextPage?: () => void;
}

/**
 * A refresh is in flight or paused offline. A paused refresh reports
 * `isFetching: false`, but a continuation request would only join it.
 */
function isRefreshing(query: Pick<BoundaryQuery<unknown>, "fetchStatus">) {
  return query.fetchStatus !== "idle";
}

export function showsFullError(query: BoundaryQuery<unknown>): boolean {
  return (
    query.error != null &&
    (query.data === undefined || isTerminalError(query.error))
  );
}

export function RefreshFailedNotice({
  query,
}: {
  query: BoundaryQuery<unknown>;
}) {
  const { t } = useI18n();
  return (
    <div className="notice notice-error" role="alert">
      <p>
        {t("errors.refreshFailed", {
          message: errorMessageWithCode(query.error, t),
        })}
      </p>
      <Button
        type="button"
        variant={ButtonVariant.Secondary}
        disabled={query.isFetching}
        onClick={() => void query.refetch()}
      >
        {t("common.tryAgain")}
      </Button>
    </div>
  );
}

/**
 * Returns to the organization picker when an error says the caller lost the
 * organization. OrgShell and OrgContextProvider provide it; defined here
 * because shell.tsx imports this module.
 */
export const OrganizationLossContext = createContext<
  ((error: unknown) => boolean) | undefined
>(undefined);

/**
 * Leaves the organization when an organization-scoped read fails with
 * NotFound. Child-specific reads (a deleted session) and user-scoped reads
 * must not use it: their NotFound does not mean the membership is gone.
 */
export function useLeaveOnOrganizationLoss(error: unknown) {
  const leaveOnNotFound = useContext(OrganizationLossContext);
  useEffect(() => {
    if (error != null) leaveOnNotFound?.(error);
  }, [error, leaveOnNotFound]);
}

function OrganizationLossWatcher({ error }: { error: unknown }) {
  useLeaveOnOrganizationLoss(error);
  return null;
}

/** Keeps loaded content mounted during a transient refresh failure. */
export function QueryBoundary<T>({
  query,
  loading,
  errorTitle,
  retryLabel,
  organizationScoped = false,
  children,
}: {
  query: BoundaryQuery<T>;
  loading: string;
  errorTitle?: string;
  retryLabel?: string;
  /** Set for organization-scoped reads: NotFound then leaves the organization. */
  organizationScoped?: boolean;
  children: (data: T) => ReactNode;
}) {
  if (organizationScoped) {
    return (
      <>
        <OrganizationLossWatcher error={query.error} />
        <QueryBoundary
          query={query}
          loading={loading}
          errorTitle={errorTitle}
          retryLabel={retryLabel}
        >
          {children}
        </QueryBoundary>
      </>
    );
  }
  if (showsFullError(query)) {
    return (
      <ErrorNotice
        title={errorTitle}
        error={query.error}
        retryLabel={retryLabel}
        onRetry={() => void query.refetch()}
      />
    );
  }
  if (query.isPending || query.data === undefined) {
    return <Loading label={loading} />;
  }
  return (
    <>
      {query.error != null && !query.isFetchNextPageError ? (
        <RefreshFailedNotice query={query} />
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
}: {
  query: BoundaryQuery<unknown> & {
    hasNextPage: boolean;
    isFetchNextPageError: boolean;
    fetchNextPage: (options: { cancelRefetch: boolean }) => unknown;
  };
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
    void query.fetchNextPage({ cancelRefetch: false });
  };
  if (query.isFetchNextPageError && !busy) {
    return (
      <div ref={wrapperRef}>
        <ErrorNotice error={query.error} onRetry={loadMore} />
      </div>
    );
  }
  return (
    <div ref={wrapperRef}>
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
}: {
  title: string;
  children?: ReactNode;
}) {
  return <EmptyState className="empty" title={title} description={children} />;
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
 * An explicit confirmation step for a destructive action. The cancel
 * button comes first and gets the focus; Escape closes the dialog.
 * Check the opening before redirecting after a successful request. Cache
 * invalidation belongs to the request and runs even after dismissal.
 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  pendingKey,
  onConfirm,
  onOpenChange,
  onClosed,
}: {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  /**
   * Identifies the confirmed target. While a request for this key is in
   * flight, the confirm action stays disabled even if the dialog was closed
   * and reopened for the same target. Without a key, the pending state is
   * tied to one opening of the dialog.
   */
  pendingKey?: string;
  onConfirm: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  /** Runs once the dialog has finished closing. */
  onClosed?: () => void;
}) {
  const { t } = useI18n();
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

  const dialogOpening = useDialogOpening(open);
  const keyInFlight = pendingKey !== undefined && inFlight.has(pendingKey);
  const confirmUnavailable = pending || keyInFlight;
  const confirm = async () => {
    if (confirmUnavailable) return;
    if (pendingKey !== undefined && inFlightRef.current.has(pendingKey)) return;
    const opening = dialogOpening.begin();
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
      open={open}
      onOpenChangeComplete={(complete) => {
        if (!complete) onClosed?.();
      }}
      onOpenChange={(next) => {
        if (!next) {
          dialogOpening.end();
          setPending(false);
          setError(undefined);
        }
        onOpenChange(next);
      }}
    >
      <AlertDialogContent>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription>{description}</AlertDialogDescription>
        {error !== undefined ? <ErrorNotice error={error} /> : null}
        <AlertDialogActions>
          <AlertDialogClose>{t("common.cancel")}</AlertDialogClose>
          <Button
            variant={ButtonVariant.Danger}
            disabled={confirmUnavailable}
            focusableWhenDisabled={pending}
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

/** Whether a control cannot currently receive focus. */
function isControlDisabled(element: HTMLElement): boolean {
  return (
    element.hasAttribute("disabled") ||
    element.closest("fieldset[disabled]") !== null
  );
}

/**
 * A dialog with a form and one submit button. The dialog disables its fields
 * while a submit is pending.
 */
export function FormDialog({
  open,
  title,
  description,
  submitLabel,
  onSubmit,
  onOpenChange,
  children,
  wide = false,
  submitDisabled = false,
  errorResetKey,
}: {
  open: boolean;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  /** Disables the submit button, for example while there is nothing to submit. */
  submitDisabled?: boolean;
  /** Clears a submission error when the form's current request changes. */
  errorResetKey?: string;
  /** A wider panel for forms with several fields per row. */
  wide?: boolean;
  /** Apply dialog follow-up only while the opening is current. Refresh data either way. */
  onSubmit: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>();
  const [shownErrorResetKey, setShownErrorResetKey] = useState(errorResetKey);
  const [pending, setPending] = useState(false);
  const [wasOpen, setWasOpen] = useState(open);
  if (shownErrorResetKey !== errorResetKey) {
    setShownErrorResetKey(errorResetKey);
    setError(undefined);
  }
  if (open !== wasOpen) {
    setWasOpen(open);
    setPending(false);
    setError(undefined);
  }
  const dialogOpening = useDialogOpening(open);
  const panelRef = useRef<HTMLDivElement>(null);
  const submitRef = useRef<HTMLButtonElement>(null);
  const [settledSubmissions, setSettledSubmissions] = useState(0);
  const handledSubmission = useRef(0);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!open || pending || submitDisabled) return;
    // Move focus to the submit action before the pending render disables the
    // fields, so a field that loses focus to the disabled fieldset cannot drop
    // it to the page body. The button stays focusable while pending.
    submitRef.current?.focus({ preventScroll: true });
    const opening = dialogOpening.begin();
    setPending(true);
    setError(undefined);
    try {
      await onSubmit(opening);
    } catch (e) {
      if (opening.isCurrent()) setError(e);
    } finally {
      if (opening.isCurrent()) {
        setPending(false);
        setSettledSubmissions((count) => count + 1);
      }
    }
  };

  useEffect(() => {
    if (settledSubmissions === handledSubmission.current) return;
    handledSubmission.current = settledSubmissions;
    if (!open) return;
    const panel = panelRef.current;
    if (panel === null || !panel.isConnected) return;
    let cancelled = false;
    const focusInvalid = () => {
      const invalid = panel.querySelector<HTMLElement>('[aria-invalid="true"]');
      if (invalid === null || isControlDisabled(invalid)) return false;
      invalid.focus({ preventScroll: true });
      return true;
    };
    const restoreFocus = () => {
      if (focusInvalid()) return;
      const active = document.activeElement;
      if (
        active !== null &&
        active !== document.body &&
        active !== document.documentElement &&
        panel.contains(active)
      ) {
        return;
      }
      const submitButton = submitRef.current;
      if (submitButton !== null && !isControlDisabled(submitButton)) {
        submitButton.focus({ preventScroll: true });
      }
    };
    restoreFocus();
    // The field primitive catches up with the re-enabled fieldset after the
    // commit, so look for the invalid field once its attributes are written.
    const timer = setTimeout(() => {
      if (cancelled || !panel.isConnected) return;
      const active = document.activeElement;
      if (
        active === null ||
        active === document.body ||
        active === document.documentElement ||
        active === submitRef.current ||
        !panel.contains(active)
      ) {
        focusInvalid();
      }
    }, 0);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [open, settledSubmissions]);
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          dialogOpening.end();
          setPending(false);
          setError(undefined);
        }
        onOpenChange(next);
      }}
    >
      <DialogContent
        wide={wide}
        className={wide ? "dialog-wide" : undefined}
        ref={panelRef}
        // With no marked field, the default initial focus lands on the first
        // tabbable element, which is usually a text input and would open the
        // soft keyboard. On compact viewports and coarse pointers, focus the
        // panel itself so the dialog still holds focus without a keyboard.
        initialFocus={shouldAutoFocus() ? "auto" : () => panelRef.current}
      >
        <DialogTitle>{title}</DialogTitle>
        {description ? (
          <DialogDescription>{description}</DialogDescription>
        ) : null}
        <form className="form" onSubmit={submit} noValidate>
          {/* The fields stay read-only while a save is in flight: a draft that
              the user types after the submit would otherwise be cleared by the
              earlier request when it succeeds. Cancel stays enabled. */}
          <fieldset className="form-fields" disabled={pending}>
            {children}
          </fieldset>
          {error !== undefined ? <ErrorNotice error={error} /> : null}
          <DialogActions>
            <DialogClose>{t("common.cancel")}</DialogClose>
            <Button
              ref={submitRef}
              type="submit"
              disabled={pending || submitDisabled}
              focusableWhenDisabled={pending}
              aria-busy={pending ? "true" : undefined}
              data-pending={pending ? "" : undefined}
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
