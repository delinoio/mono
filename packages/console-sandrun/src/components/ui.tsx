// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { type FetchStatus, onlineManager } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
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
  type FormEvent,
  type ReactNode,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useAuth } from "../auth.tsx";
import { errorMessage } from "../format.ts";
import { type Translate, useI18n } from "../i18n.ts";
import { useRouter } from "../router.tsx";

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
    <header className="page-header">
      <div className="page-header-copy">
        <h1 tabIndex={-1}>{title}</h1>
        {description ? <p className="muted">{description}</p> : null}
      </div>
      {action ? <div className="page-header-action">{action}</div> : null}
    </header>
  );
}

/** Shows a failed action in a toast. */
export function toastError(error: unknown, t: Translate): void {
  toast.error(errorMessage(error, t));
}

/** Tracks direct action sign-in notices for the current route visit. */
export function useActionSignInNotice() {
  const { t } = useI18n();
  const { isCurrentVisit } = useRouter();
  // An action can fail after the language changed. The fallback message of
  // that failure must use the catalog that is current when it is reported,
  // not the one of the render that started the action.
  const translateOnFailure = useRef(t);
  useLayoutEffect(() => {
    translateOnFailure.current = t;
  }, [t]);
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
        if (
          error instanceof ConnectError &&
          error.code === Code.Unauthenticated
        ) {
          reportResult(error);
        } else {
          toastError(error, translateOnFailure.current);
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
}: {
  title?: string;
  error: unknown;
  onRetry?: () => void;
  /** Replaces the "Try again" label when the action is not a plain retry. */
  retryLabel?: string;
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
          pendingAnnouncement={t("common.loading")}
          onClick={onRetry}
        >
          {retryLabel ?? t("common.tryAgain")}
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

type QueryData<T> = Pick<BoundaryQuery<T>, "data" | "error">;

export function showsFullError(query: QueryData<unknown>): boolean {
  return (
    query.error != null &&
    (query.data === undefined || isTerminalError(query.error))
  );
}

/** Returns the data that remains available behind the query boundary. */
export function usableQueryData<T>(query: QueryData<T> | undefined) {
  return query === undefined || showsFullError(query) ? undefined : query.data;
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
          message: errorMessage(query.error, t),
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

/** Keeps loaded content mounted during a transient refresh failure. */
export function QueryBoundary<T>({
  query,
  loading,
  errorTitle,
  children,
}: {
  query: BoundaryQuery<T>;
  loading: string;
  errorTitle?: string;
  children: (data: T) => ReactNode;
}) {
  if (showsFullError(query)) {
    return (
      <ErrorNotice
        title={errorTitle}
        error={query.error}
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
  onRestart,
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
  onRestart?: () => void;
}) {
  const { t } = useI18n();
  if (!query.hasNextPage || showsFullError(query)) return null;

  const loadMore = () => void query.fetchNextPage({ cancelRefetch: false });
  const busy = isRefreshing(query);
  if (query.isFetchNextPageError && !busy) {
    if (
      onRestart &&
      query.error instanceof ConnectError &&
      query.error.code === Code.InvalidArgument
    ) {
      return (
        <div className="list-pagination">
          <ErrorNotice
            error={query.error}
            retryLabel={t("common.startOver")}
            onRetry={onRestart}
          />
        </div>
      );
    }
    return (
      <div className="list-pagination">
        <ErrorNotice error={query.error} onRetry={loadMore} />
      </div>
    );
  }
  return (
    <div className="list-pagination">
      <Button
        variant={ButtonVariant.Secondary}
        disabled={busy}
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
  const copy = async () => {
    if (secret === undefined) return;
    try {
      await navigator.clipboard.writeText(secret);
      toast.success(t("common.copied"));
    } catch {
      toast.error(t("common.copyFailed"));
    }
  };
  return (
    <Dialog
      open={secret !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{t("secretDialog.description")}</DialogDescription>
        <div className="secret">
          <span className="secret-label">{label}</span>
          <code className="secret-value" aria-label={label}>
            {secret}
          </code>
        </div>
        {hint ? <p className="muted">{hint}</p> : null}
        <DialogActions>
          <DialogClose>{t("common.done")}</DialogClose>
          <Button pendingAnnouncement={t("common.loading")} onClick={copy}>
            {t("common.copy")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

type DialogOpening = { isCurrent(): boolean };

function useDialogOpening(open: boolean) {
  const opening = useRef(0);
  const end = () => {
    opening.current += 1;
  };
  useLayoutEffect(() => {
    // Invalidate the opening during a controlled close or unmount.
    return () => {
      opening.current += 1;
    };
  }, [open]);

  return {
    begin(): DialogOpening {
      const startedIn = opening.current;
      return { isCurrent: () => opening.current === startedIn };
    },
    end,
  };
}

/**
 * An explicit confirmation step for a destructive action. The cancel
 * button comes first and gets the focus; Escape closes the dialog.
 * Check the opening before redirecting after a successful request. Cache
 * invalidation belongs to the request and runs even after dismissal.
 * While the browser is offline, the confirm action stays disabled. React
 * Query would otherwise pause the request, close the dialog and send the
 * destructive request silently when the network returns.
 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  confirmDisabled = false,
  pendingKey,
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
  onConfirm: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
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

  const online = useSyncExternalStore(
    (notify) => onlineManager.subscribe(notify),
    () => onlineManager.isOnline(),
    () => true,
  );
  const dialogOpening = useDialogOpening(open);
  const keyInFlight = pendingKey !== undefined && inFlight.has(pendingKey);
  const confirm = async () => {
    if (pending || confirmDisabled || !onlineManager.isOnline()) return;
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
        {online ? null : (
          <div className="notice notice-error" role="alert">
            <p>{t("common.offlineConfirm")}</p>
          </div>
        )}
        <AlertDialogActions>
          <AlertDialogClose>{t("common.cancel")}</AlertDialogClose>
          <Button
            variant={ButtonVariant.Danger}
            disabled={pending || keyInFlight || confirmDisabled || !online}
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
  // A long form on a short screen can show no sign of a failed submit. The
  // fields stay enabled for a rejected submit, so their invalid state is in
  // the document of this commit.
  useLayoutEffect(() => {
    if (rejections === 0) return;
    const invalid = form.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]',
    );
    invalid?.focus({ preventScroll: true });
    // Center the control, so its label and message are visible too.
    invalid?.scrollIntoView({ block: "center" });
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
          submittedFrom.current = null;
          setPending(false);
          setError(undefined);
        }
        onOpenChange(next);
      }}
    >
      <DialogContent className={wide ? "dialog-wide" : undefined}>
        <DialogTitle>{title}</DialogTitle>
        {description ? (
          <DialogDescription>{description}</DialogDescription>
        ) : null}
        <form ref={form} className="form" onSubmit={submit} noValidate>
          {/* The fields stay disabled while a request is in flight: the request
              holds the values from the submit, so a later edit would be dropped
              when a successful request closes the form. Cancel stays enabled. */}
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

/** Shortens a UUID while keeping the full value available in a disclosure. */
export function ShortId({ id }: { id: string }) {
  const [expanded, setExpanded] = useState(false);
  if (id.length <= 13) {
    return (
      <code className="id" title={id}>
        {id}
      </code>
    );
  }
  const shortId = `${id.slice(0, 8)}…${id.slice(-4)}`;
  return (
    <details
      className="short-id"
      onToggle={(event) => setExpanded(event.currentTarget.open)}
    >
      <summary aria-label={id}>
        <code className="id" title={id}>
          {shortId}
        </code>
      </summary>
      {expanded ? <code className="short-id-full">{id}</code> : null}
    </details>
  );
}

/** Copies a value to the clipboard and reports the result in a toast. */
export async function copyText(value: string, t: Translate): Promise<void> {
  try {
    await navigator.clipboard.writeText(value);
    toast.success(t("common.copied"));
  } catch {
    toast.error(t("common.copyFailed"));
  }
}

/** A value to copy, such as a `runs-on` label or a webhook URL. */
export function CopyValue({ label, value }: { label: string; value: string }) {
  const { t } = useI18n();
  return (
    <span className="copy-value">
      <code aria-label={label}>{value}</code>
      <Button
        variant={ButtonVariant.Secondary}
        size={ButtonSize.Small}
        onClick={() => void copyText(value, t)}
        aria-label={t("common.copyValue", { label })}
      >
        {t("common.copy")}
      </Button>
    </span>
  );
}
