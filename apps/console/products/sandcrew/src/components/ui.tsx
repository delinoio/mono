// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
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
  DialogTitle,
} from "delino-ui/dialog";
import { Skeleton } from "delino-ui/skeleton";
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
import { useAuth } from "../auth.tsx";
import { errorMessageWithCode } from "../format.ts";
import { type Translate, useI18n, useLatestTranslate } from "../i18n.ts";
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

/** Shows a failed action in a toast. */
export function toastError(error: unknown, t: Translate): void {
  toast.error(errorMessageWithCode(error, t));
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
  const [failure, setFailure] = useState<{
    visit: typeof isCurrentVisit;
    error: ConnectError;
  }>();

  async function runAction(action: () => Promise<void>) {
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
      if (isCurrentVisit()) recordOutcome();
    } catch (error) {
      if (!isCurrentVisit()) return;
      if (
        error instanceof ConnectError &&
        error.code === Code.Unauthenticated
      ) {
        recordOutcome(error);
      } else {
        toastError(error, t);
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
    <div
      className="loading"
      role="status"
      aria-label={label ?? t("common.loading")}
    >
      <Skeleton height="56px" />
      <Skeleton height="56px" />
      <Skeleton height="56px" />
    </div>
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

function isTerminalError(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    (error.code === Code.NotFound ||
      error.code === Code.PermissionDenied ||
      error.code === Code.Unauthenticated)
  );
}

interface BoundaryQuery<T> {
  data: T | undefined;
  error: unknown;
  isPending: boolean;
  isFetching: boolean;
  isFetchNextPageError?: boolean;
  refetch: () => unknown;
  retryNextPage?: () => void;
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
  if (!query.hasNextPage || showsFullError(query)) return null;

  const loadMore = () => void query.fetchNextPage({ cancelRefetch: false });
  if (query.isFetchNextPageError && !query.isFetching) {
    return <ErrorNotice error={query.error} onRetry={loadMore} />;
  }
  return (
    <Button
      variant={ButtonVariant.Secondary}
      disabled={query.isFetching}
      onClick={loadMore}
    >
      {t("common.showMore")}
    </Button>
  );
}

export function Empty({
  title,
  children,
}: {
  title: string;
  children?: ReactNode;
}) {
  return (
    <div className="empty">
      <p className="empty-title">{title}</p>
      {children ? <p className="muted">{children}</p> : null}
    </div>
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

export type DialogOpening = {
  /** False after a dismissal, a controlled close or an unmount. */
  isCurrent(): boolean;
  /**
   * True after the user or the parent closed the dialog. An unmount of the
   * dialog's owner is not a dismissal: a confirmed request still runs, and
   * its follow-up may continue when the route visit still matches.
   */
  wasDismissed(): boolean;
};

function useDialogOpening(open: boolean) {
  const opening = useRef(0);
  const dismissals = useRef(0);
  const unmounting = useRef(false);
  const end = () => {
    opening.current += 1;
    dismissals.current += 1;
  };
  // Declared before the open effect: React runs cleanups in declaration
  // order, so the flag is set when the open cleanup runs during an unmount.
  useLayoutEffect(() => {
    unmounting.current = false;
    return () => {
      unmounting.current = true;
    };
  }, []);
  useLayoutEffect(() => {
    // Invalidate the opening during a controlled close or unmount.
    return () => {
      opening.current += 1;
      if (!unmounting.current) dismissals.current += 1;
    };
  }, [open]);

  return {
    begin(): DialogOpening {
      const startedIn = opening.current;
      const dismissedIn = dismissals.current;
      return {
        isCurrent: () => opening.current === startedIn,
        wasDismissed: () => dismissals.current !== dismissedIn,
      };
    },
    end,
  };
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
  onConfirm,
  onOpenChange,
}: {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  onConfirm: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    setPending(false);
    setError(undefined);
  }

  const dialogOpening = useDialogOpening(open);
  const confirm = async () => {
    if (pending) return;
    const opening = dialogOpening.begin();
    setPending(true);
    setError(undefined);
    try {
      await onConfirm(opening);
      if (opening.isCurrent()) onOpenChange(false);
    } catch (e) {
      if (opening.isCurrent()) setError(e);
    } finally {
      if (opening.isCurrent()) setPending(false);
    }
  };
  return (
    <AlertDialog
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
      <AlertDialogContent>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription>{description}</AlertDialogDescription>
        {error !== undefined ? <ErrorNotice error={error} /> : null}
        <AlertDialogActions>
          <AlertDialogClose>{t("common.cancel")}</AlertDialogClose>
          <Button
            variant={ButtonVariant.Danger}
            disabled={pending}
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
}: {
  open: boolean;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  /** Disables the submit button, for example while there is nothing to submit. */
  submitDisabled?: boolean;
  /** A wider panel for forms with several fields per row. */
  wide?: boolean;
  /** Apply dialog follow-up only while the opening is current. Refresh data either way. */
  onSubmit: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    setPending(false);
    setError(undefined);
  }
  const dialogOpening = useDialogOpening(open);
  const panelRef = useRef<HTMLDivElement>(null);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!open || pending || submitDisabled) return;
    const opening = dialogOpening.begin();
    setPending(true);
    setError(undefined);
    try {
      await onSubmit(opening);
    } catch (e) {
      if (opening.isCurrent()) setError(e);
    } finally {
      if (opening.isCurrent()) setPending(false);
    }
  };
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
            <Button type="submit" disabled={pending || submitDisabled}>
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
    <div className="detail">
      <dt>{term}</dt>
      <dd>{children}</dd>
    </div>
  );
}
