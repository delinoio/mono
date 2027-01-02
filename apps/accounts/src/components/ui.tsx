// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { Button, type ButtonProps, ButtonVariant } from "delino-ui/button";
import { DetailItem } from "delino-ui/detail-list";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader as DelinoPageHeader } from "delino-ui/page-header";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  type AlertDialogContentProps,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { ListSkeleton } from "delino-ui/skeleton";
import {
  type FormEvent,
  type ReactNode,
  type Ref,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useAuth } from "../auth.tsx";
import { errorMessage } from "../format.ts";
import { useI18n } from "../i18n.ts";
import {
  type AllPages,
  hasRepeatedToken,
  REPEATED_TOKEN_ERROR,
} from "../paging.ts";

export function PageHeader({
  title,
  description,
  action,
  headingRef,
}: {
  title: string;
  description?: ReactNode;
  action?: ReactNode;
  headingRef?: Ref<HTMLHeadingElement>;
}) {
  return (
    <DelinoPageHeader
      className="page-header"
      title={title}
      description={description}
      action={action}
      headingRef={headingRef}
    />
  );
}

/** A loading placeholder for a list. */
export function Loading({ label }: { label?: string }) {
  const { t } = useI18n();
  return (
    <ListSkeleton className="loading" label={label ?? t("common.loading")} />
  );
}

/**
 * A failed request. A request that ended with `Code.Unauthenticated` offers
 * the sign-in redirect, because retrying cannot succeed: the Logto SDK keeps
 * `isAuthenticated` true after a failed token refresh, so neither the route
 * guard nor the top bar would offer it. Any other failure offers a retry
 * when `onRetry` is set.
 *
 * `onSignIn` replaces the default `useAuth().signIn()` for a caller that has
 * to prepare the redirect first.
 */
export function ErrorNotice({
  error,
  announce = true,
  retryPending = false,
  title,
  message,
  onRetry,
  retryLabel,
  retryRef,
  onSignIn,
  noticeRef,
  focusable = false,
}: {
  error: unknown;
  /** Set to false when another notice already announces the same error. */
  announce?: boolean;
  /** A retry can also start from another view of the same query. */
  retryPending?: boolean;
  /** Names the failed content before the error text. */
  title?: string;
  /** Replaces the default text of the error. */
  message?: string;
  onRetry?: () => Promise<unknown> | void;
  /** Accessible name of the retry control. */
  retryLabel?: string;
  /** Ref to the retry control when it replaces the focused control. */
  retryRef?: Ref<HTMLButtonElement>;
  onSignIn?: () => Promise<void> | void;
  /** Receives the alert element for a caller that reveals the notice. */
  noticeRef?: Ref<HTMLDivElement>;
  /** Makes the alert a programmatic focus target for that reveal. */
  focusable?: boolean;
}) {
  const i18n = useI18n();
  const unauthenticated =
    error instanceof ConnectError && error.code === Code.Unauthenticated;
  const detail =
    message ?? errorMessage(error, i18n, title === undefined ? undefined : "");
  const text =
    title === undefined ? detail : detail === "" ? title : `${title} ${detail}`;
  return (
    <div
      ref={noticeRef}
      className="notice notice-error"
      role={announce ? "alert" : undefined}
      tabIndex={focusable ? -1 : undefined}
    >
      <p>{text}</p>
      {unauthenticated ? (
        <SignInAgainButton onSignIn={onSignIn} />
      ) : onRetry ? (
        <Button
          ref={retryRef}
          variant={ButtonVariant.Secondary}
          disabled={retryPending}
          focusableWhenDisabled
          aria-busy={retryPending || undefined}
          aria-label={retryLabel}
          pendingAnnouncement={i18n.t("common.loading")}
          onClick={onRetry}
        >
          {i18n.t("common.tryAgain")}
        </Button>
      ) : null}
    </div>
  );
}

/**
 * A failed background refetch of data that is already on screen (a window
 * focus refetch, a poll, or the refetch after a mutation). Render it above
 * the loaded content, and keep that content: the content, its selected tab,
 * its open dialogs and its typed input must survive a transient failure.
 * Only a request that failed before it ever returned data replaces the
 * content with an `ErrorNotice`.
 *
 * Pass the error of the failed refetch, or nothing while the last request
 * succeeded. The retry clears the notice when it succeeds. Keep the notice in
 * the same position of the tree in every state, so that the content below
 * does not remount when the notice appears.
 */
export function RefetchNotice({
  error,
  title,
  retryLabel,
  onRetry,
  noticeRef,
  focusable = false,
}: {
  error: unknown;
  title?: string;
  retryLabel?: string;
  onRetry: () => Promise<unknown> | void;
  noticeRef?: Ref<HTMLDivElement>;
  focusable?: boolean;
}) {
  return error === undefined || error === null ? null : (
    <ErrorNotice
      error={error}
      title={title}
      retryLabel={retryLabel}
      onRetry={onRetry}
      noticeRef={noticeRef}
      focusable={focusable}
    />
  );
}

/**
 * The part of a TanStack infinite query result that `InfiniteListNotice`
 * reads. Any `useInfiniteQuery` result satisfies it.
 */
interface InfiniteListState {
  data:
    | {
        pages: readonly { nextPageToken: string }[];
        pageParams: readonly unknown[];
      }
    | undefined;
  error: unknown;
  isRefetchError: boolean;
  isFetchNextPageError: boolean;
  refetch: (options?: { cancelRefetch?: boolean }) => Promise<unknown>;
  fetchNextPage: (options?: { cancelRefetch?: boolean }) => Promise<unknown>;
}

/**
 * The notice of a list that the user reads on with a button. It keeps the
 * loaded rows and shows one of two failures above them:
 *
 * - A failed refresh of the loaded pages (`isRefetchError`) retries with
 *   `refetch`, which reads the list again from the first page.
 * - A failed request for the next page (`isFetchNextPageError`) retries with
 *   `fetchNextPage`, which requests the failed cursor again and appends the
 *   rows once. TanStack Query excludes this failure from `isRefetchError`,
 *   so the notice has to read it separately.
 *
 * - A chain whose last page returns a token that an earlier request already
 *   used (`getNextUnusedPageParam` stops it, so the show-more button is gone)
 *   shows a pagination failure like `useAllPages`. The retry reads the list
 *   again from the first page with `refetch`, because the used cursor cannot be
 *   requested again. A refresh failure takes precedence.
 *
 * A failed first request is not handled here: it replaces the section with
 * an `ErrorNotice`. An `Unauthenticated` failure offers the sign-in action
 * in both cases, like `ErrorNotice`. Render it in the same tree position in
 * every state, like `RefetchNotice`.
 *
 * A pagination failure appears above rows that the user reads with a button
 * at the bottom of a long list. Focus the notice and bring it into view when
 * that failure appears, so the notice and its retry action are visible from
 * the reading position that requested the failed page. A failed background
 * refresh keeps its focus behavior.
 */
export function InfiniteListNotice({ list }: { list: InfiniteListState }) {
  const paginationError = list.isFetchNextPageError
    ? list.error
    : !list.isRefetchError && hasRepeatedToken(list.data)
      ? REPEATED_TOKEN_ERROR
      : undefined;
  const noticeRef = useRef<HTMLDivElement>(null);
  const shownPaginationError = useRef(paginationError);
  useLayoutEffect(() => {
    const previous = shownPaginationError.current;
    shownPaginationError.current = paginationError;
    if (paginationError === undefined || paginationError === previous) return;
    const notice = noticeRef.current;
    if (notice === null) return;
    notice.focus({ preventScroll: true });
    notice.scrollIntoView?.({ block: "nearest" });
  }, [paginationError]);
  if (list.isFetchNextPageError) {
    return (
      <RefetchNotice
        error={list.error}
        onRetry={() => list.fetchNextPage({ cancelRefetch: false })}
        noticeRef={noticeRef}
        focusable
      />
    );
  }
  return (
    <RefetchNotice
      error={list.isRefetchError ? list.error : paginationError}
      onRetry={() => list.refetch({ cancelRefetch: false })}
      noticeRef={noticeRef}
      focusable={paginationError !== undefined}
    />
  );
}

/**
 * The state of the pages after the first one: a short loading line while
 * later pages load and an error with a retry that resumes at the failed page,
 * or the sign-in action when the session ended. The items of the earlier pages
 * stay visible above it.
 */
export function MorePages({ pages }: { pages: AllPages<unknown> }) {
  const i18n = useI18n();
  if (pages.continuationError !== undefined) {
    // An ended session cannot recover through a retry, so offer the sign-in
    // action instead, like `ErrorNotice`. The loaded rows stay either way.
    const unauthenticated =
      pages.continuationError instanceof ConnectError &&
      pages.continuationError.code === Code.Unauthenticated;
    return (
      <div className="notice notice-error" role="alert">
        <p>
          {i18n.t("common.someItemsDidNotLoad", {
            message: errorMessage(pages.continuationError, i18n),
          })}
        </p>
        {unauthenticated ? (
          <SignInAgainButton onSignIn={undefined} />
        ) : (
          <Button
            variant={ButtonVariant.Secondary}
            pendingAnnouncement={i18n.t("common.loading")}
            onClick={pages.retryContinuation}
          >
            {i18n.t("common.tryAgain")}
          </Button>
        )}
      </div>
    );
  }
  return pages.isLoadingMore ? (
    <p className="muted" role="status">
      {i18n.t("common.loadingMore")}
    </p>
  ) : null;
}

/**
 * Starts the sign-in redirect. It reads the auth context only when it is
 * rendered, so an `ErrorNotice` for another failure needs no auth provider.
 */
function SignInAgainButton({
  onSignIn,
}: {
  onSignIn: (() => Promise<void> | void) | undefined;
}) {
  return (
    <>
      <SignInButton variant={ButtonVariant.Secondary} onSignIn={onSignIn} />
      <SignInFailureNotice />
    </>
  );
}

/** Shares the provider's pending state across all sign-in controls. */
export function SignInButton({
  children,
  onSignIn,
  pendingAnnouncement,
  variant,
}: Pick<ButtonProps, "children" | "pendingAnnouncement" | "variant"> & {
  onSignIn?: () => Promise<void> | void;
}) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <Button
      variant={variant}
      disabled={auth.signInPending}
      focusableWhenDisabled
      aria-busy={auth.signInPending || undefined}
      pendingAnnouncement={pendingAnnouncement ?? t("auth.signingIn")}
      onClick={onSignIn ?? auth.signIn}
    >
      {children ?? t("auth.signInWithDelino")}
    </Button>
  );
}

/**
 * The alert for a sign-in that failed before the redirect started. The text
 * is fixed: the SDK error can carry request details, and the user can only
 * retry. It renders nothing while the latest attempt did not fail, and the
 * next attempt clears it.
 */
export function SignInFailureNotice() {
  const auth = useAuth();
  const { t } = useI18n();
  return auth.signInFailed ? <p role="alert">{t("auth.didNotStart")}</p> : null;
}

export function SignInUnavailableNotice() {
  const { storageUnavailable } = useAuth();
  const { t } = useI18n();
  return (
    <div>
      <p role="alert">
        {storageUnavailable
          ? t("auth.storageUnavailable")
          : t("auth.notConfigured")}
      </p>
      {storageUnavailable ? (
        <Button onClick={() => window.location.reload()}>
          {t("auth.reload")}
        </Button>
      ) : null}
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

/**
 * Settings for `useDialogSubmission`. A confirmation keeps its pending state
 * across dismissal so that reopening it cannot send a conflicting request
 * for the same target.
 */
interface DialogSubmissionOptions {
  /**
   * Keeps a submission pending after the dialog closes until its request
   * settles, so reopening cannot start a second request for the same target.
   */
  keepPendingOnClose?: boolean;
  /**
   * The target of the action. With `keepPendingOnClose`, a pending submission
   * blocks another submission only for the same target.
   */
  target?: string;
}

/**
 * Runs one submission at a time and applies its outcome only to the
 * opening that started it.
 */
export function useDialogSubmission(
  open: boolean,
  { keepPendingOnClose = false, target = "" }: DialogSubmissionOptions = {},
) {
  const [error, setError] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const [pendingTargets, setPendingTargets] = useState<readonly string[]>([]);
  const pendingTargetsRef = useRef(new Set<string>());
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    // Adjust state while rendering: every time the dialog opens again it
    // starts without the notice of an earlier submission, including a
    // failure that arrived after the dialog closed. A submission retained
    // across dismissal stays pending for its target.
    setWasOpen(open);
    if (open) {
      setError(undefined);
      if (!keepPendingOnClose) setPending(false);
    }
  }
  // End the opening during the commit so a promise that resumes after
  // close or unmount sees that its opening is gone.
  const opening = useRef(0);
  const busy = useRef(false);
  useLayoutEffect(() => {
    if (!keepPendingOnClose) busy.current = false;
    return () => {
      opening.current += 1;
    };
  }, [open, keepPendingOnClose]);
  const clearError = useCallback(() => setError(undefined), []);
  const submit = useCallback(
    async <T,>(action: () => Promise<T>, onSucceeded: (result: T) => void) => {
      // Block a second submission before the pending state renders.
      if (keepPendingOnClose) {
        if (pendingTargetsRef.current.has(target)) return;
      } else if (busy.current) {
        return;
      }
      if (keepPendingOnClose) {
        pendingTargetsRef.current.add(target);
        setPendingTargets([...pendingTargetsRef.current]);
      } else {
        busy.current = true;
        setPending(true);
      }
      const mine = opening.current;
      // A retry removes the notice of the previous failure.
      setError(undefined);
      let result: T;
      try {
        result = await action();
      } catch (e) {
        if (mine === opening.current) setError(e);
        return;
      } finally {
        if (keepPendingOnClose) {
          pendingTargetsRef.current.delete(target);
          if (mounted.current) {
            setPendingTargets([...pendingTargetsRef.current]);
          }
        } else if (mine === opening.current) {
          busy.current = false;
          setPending(false);
        }
      }
      if (mine === opening.current) onSucceeded(result);
    },
    [keepPendingOnClose, target],
  );
  const currentPending = keepPendingOnClose
    ? pendingTargets.includes(target)
    : pending;
  return { error, pending: currentPending, clearError, submit };
}

/**
 * Keeps keyboard focus inside a modal dialog after a rejected submission.
 * The submit action stays focusable while pending, so focus normally stays
 * on it; a browser can still drop focus when the field that submitted the
 * form becomes disabled. Restore focus to the submit action after a failure
 * only when focus left the dialog, so a control the user chose keeps focus.
 */
function useDialogFocusAfterFailure(
  open: boolean,
  pending: boolean,
  failed: boolean,
) {
  const panelRef = useRef<HTMLDivElement>(null);
  const actionRef = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);

  useLayoutEffect(() => {
    if (!open) restoreFocus.current = false;
  }, [open]);

  useLayoutEffect(() => {
    if (!open || pending || !failed || !restoreFocus.current) return;
    restoreFocus.current = false;
    const panel = panelRef.current;
    const action = actionRef.current;
    if (panel === null || action === null) return;
    const active = document.activeElement;
    if (
      active !== null &&
      active !== document.body &&
      active !== document.documentElement &&
      active.isConnected &&
      panel.contains(active)
    ) {
      return;
    }
    action.focus({ preventScroll: true });
  }, [open, pending, failed]);

  const rememberFocus = useCallback(() => {
    const panel = panelRef.current;
    const active = document.activeElement;
    restoreFocus.current =
      panel !== null &&
      active !== null &&
      active !== document.body &&
      active !== document.documentElement &&
      panel.contains(active);
  }, []);

  return { panelRef, actionRef, rememberFocus };
}

/**
 * An explicit confirmation step for a destructive action. The cancel
 * button comes first and gets the focus; Escape closes the dialog.
 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  onConfirm,
  onOpenChange,
  target,
  finalFocus,
}: {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  onConfirm: () => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  /**
   * Identifies the action target. A pending submission stays pending when
   * the dialog reopens and blocks another submission for the same target
   * until its request settles.
   */
  target?: string;
  /**
   * Where focus goes when the confirmation closes. Undefined keeps the
   * default of returning focus to the opener when it remains in the page.
   */
  finalFocus?: AlertDialogContentProps["finalFocus"];
}) {
  const { error, pending, clearError, submit } = useDialogSubmission(open, {
    keepPendingOnClose: true,
    target,
  });
  const focus = useDialogFocusAfterFailure(open, pending, error !== undefined);
  const { t } = useI18n();
  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!next) clearError();
        onOpenChange(next);
      }}
    >
      <AlertDialogContent ref={focus.panelRef} finalFocus={finalFocus}>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription>{description}</AlertDialogDescription>
        {error !== undefined ? <ErrorNotice error={error} /> : null}
        <AlertDialogActions>
          <AlertDialogClose>{t("common.cancel")}</AlertDialogClose>
          <Button
            ref={focus.actionRef}
            variant={ButtonVariant.Danger}
            disabled={pending}
            focusableWhenDisabled={pending}
            pendingAnnouncement={t("common.loading")}
            onClick={() => {
              focus.rememberFocus();
              return submit(onConfirm, () => onOpenChange(false));
            }}
          >
            {confirmLabel}
          </Button>
        </AlertDialogActions>
      </AlertDialogContent>
    </AlertDialog>
  );
}

enum FormSubmitOutcome {
  /** The input passed the checks and the request was sent and succeeded. */
  Submitted = "submitted",
  /** The input failed a check; the form shows the message and sent nothing. */
  Invalid = "invalid",
}

/**
 * What `FormDialog.onSubmit` resolves with. `onSucceeded` holds the effects
 * that belong to the opening that submitted the form (close, reset, navigate,
 * toast). The dialog runs it only while that opening is current. Work
 * that must happen for every success, such as refreshing cached data, stays
 * in `onSubmit` before it resolves.
 */
export type FormSubmission =
  | { outcome: FormSubmitOutcome.Invalid }
  | { outcome: FormSubmitOutcome.Submitted; onSucceeded?: () => void };

/** The submission of a form whose input failed a check. */
export function formInvalid(): FormSubmission {
  return { outcome: FormSubmitOutcome.Invalid };
}

/** The submission of a form whose request succeeded. */
export function formSubmitted(onSucceeded?: () => void): FormSubmission {
  return { outcome: FormSubmitOutcome.Submitted, onSucceeded };
}

/** A dialog with a form and one submit button. */
export function FormDialog({
  open,
  title,
  description,
  submitLabel,
  onSubmit,
  onOpenChange,
  children,
  wide = false,
  errorText,
}: {
  open: boolean;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  /** A wider panel for forms with several fields per row. */
  wide?: boolean;
  onSubmit: () => Promise<FormSubmission>;
  onOpenChange: (open: boolean) => void;
  /** A render function receives the pending state for the current opening. */
  children: ReactNode | ((pending: boolean) => ReactNode);
  /**
   * The text of a failed submission for a form that knows more about the
   * failure than the default text says. Nothing keeps the default.
   */
  errorText?: (error: unknown) => string | undefined;
}) {
  const { error, pending, clearError, submit } = useDialogSubmission(open);
  const focus = useDialogFocusAfterFailure(open, pending, error !== undefined);
  const { t } = useI18n();
  const handleSubmit = (event: FormEvent) => {
    event.preventDefault();
    focus.rememberFocus();
    return submit(onSubmit, (submission) => {
      if (submission.outcome === FormSubmitOutcome.Submitted) {
        submission.onSucceeded?.();
      }
    });
  };
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) clearError();
        onOpenChange(next);
      }}
    >
      <DialogContent
        ref={focus.panelRef}
        wide={wide}
        className={wide ? "dialog-wide" : undefined}
      >
        <DialogTitle>{title}</DialogTitle>
        {description ? (
          <DialogDescription>{description}</DialogDescription>
        ) : null}
        <form className="form" onSubmit={handleSubmit} noValidate>
          {typeof children === "function" ? children(pending) : children}
          {error !== undefined ? (
            <ErrorNotice error={error} message={errorText?.(error)} />
          ) : null}
          <DialogActions>
            <DialogClose>{t("common.cancel")}</DialogClose>
            <Button
              ref={focus.actionRef}
              type="submit"
              disabled={pending}
              focusableWhenDisabled={pending}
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
