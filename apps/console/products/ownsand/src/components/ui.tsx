// SPDX-License-Identifier: Apache-2.0
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { DataTableRegion } from "delino-ui/data-table";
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
import { SecretDialog as DelinoSecretDialog } from "delino-ui/secret-dialog";
import { ShortId as DelinoShortId, shortIdText } from "delino-ui/short-id";
import { ListSkeleton } from "delino-ui/skeleton";
import { toast } from "delino-ui/toast";
import { Code, ConnectError } from "@connectrpc/connect";
import { DeviceState, SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type FocusEvent,
  type FormEvent,
  type ReactNode,
  type Ref,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { billingReasonOf } from "../api.ts";
import { isTerminalError } from "../../../../src/shared/errors.ts";
import { useAuth } from "../auth.tsx";
import {
  focusPageHeadingAfterClose,
  focusPendingPageHeading,
} from "./focus.ts";
import { ACCOUNTS_URL, PRODUCTION_ACCOUNTS_URL } from "../config.ts";
import { type DeadlineText, errorMessage, labels } from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import type { FollowedPages } from "../pagination.ts";
import { useRouter } from "../router.tsx";
import { enumText, type MessageKey } from "../text.ts";

export { type DialogOpening, isTerminalError, shortIdText };

export function PageHeader({
  title,
  description,
  action,
}: {
  title: string;
  description?: ReactNode;
  action?: ReactNode;
}) {
  // A navigation that found no heading yet focuses this one once it mounts.
  useEffect(focusPendingPageHeading, []);
  return (
    <DelinoPageHeader
      className="page-header"
      title={title}
      description={description}
      action={action}
    />
  );
}

/** The failure text template of one direct action. */
interface ActionFailureContext {
  /** Catalog key with an `{error}` placeholder for the error text. */
  key: MessageKey;
  /** Values for the other placeholders in that text. */
  values?: Readonly<Record<string, string | number>>;
}

/** The outcome reporters of one direct action. */
interface ActionAttempt {
  /** Clears the sign-in notice when no newer attempt has completed. */
  reportSuccess: () => void;
  /**
   * Shows the sign-in notice or an error toast for a failed action. The
   * optional context identifies the failed action in the toast text.
   */
  reportActionError: (error: unknown, context?: ActionFailureContext) => void;
}

/**
 * Reports direct action failures while keeping loaded page data visible.
 * Call `startAction` before each direct action. Within one route visit the
 * completed attempt with the highest number decides the sign-in notice: a
 * success clears it and an authentication failure sets it, so an older
 * completion never overrides a newer one. Any other failure leaves the notice
 * as it is, and an authentication failure of an older attempt that completes
 * after it does not show the notice. A completion from an earlier visit is
 * ignored. An error toast uses the language that is active when the action
 * fails.
 */
export function useActionSignInNotice() {
  const latestT = useLatestTranslate();
  const { isCurrentVisit } = useRouter();
  const [outcome, setOutcome] = useState<{
    visit: typeof isCurrentVisit;
    attempt: number;
    error?: ConnectError;
  }>();
  const counter = useRef<{
    visit: typeof isCurrentVisit;
    last: number;
    /** The highest attempt that failed for another reason than sign-in. */
    lastOtherFailure: number;
  }>(undefined);

  function settle(
    visit: typeof isCurrentVisit,
    attempt: number,
    error?: ConnectError,
    superseded = false,
  ) {
    if (!visit()) return;
    setOutcome((current) => {
      if (current?.visit !== visit) {
        return { visit, attempt, error: superseded ? undefined : error };
      }
      if (current.attempt > attempt) return current;
      return { visit, attempt, error: superseded ? current.error : error };
    });
  }

  function startAction(): ActionAttempt {
    const visit = isCurrentVisit;
    // A batched leave and return can reuse this component for a new visit.
    if (counter.current?.visit !== visit) {
      counter.current = { visit, last: 0, lastOtherFailure: 0 };
    }
    const attempts = counter.current;
    const attempt = ++attempts.last;
    return {
      reportSuccess: () => settle(visit, attempt),
      reportActionError(error: unknown, context?: ActionFailureContext) {
        if (
          error instanceof ConnectError &&
          error.code === Code.Unauthenticated
        ) {
          // A newer attempt that failed for another reason keeps this older
          // failure from changing the notice. It still counts as a
          // completion, so an even older success does not override it.
          settle(visit, attempt, error, attempts.lastOtherFailure > attempt);
          return;
        }

        attempts.lastOtherFailure = Math.max(
          attempts.lastOtherFailure,
          attempt,
        );
        const message = errorMessage(error, { t: latestT });
        const text =
          context === undefined
            ? message
            : latestT(context.key, { ...context.values, error: message });
        if (billingReasonOf(error) !== undefined) {
          toast.error(text, {
            action: {
              label: latestT("common.openBilling"),
              href: ACCOUNTS_URL,
            },
          });
          return;
        }
        toast.error(text);
      },
    };
  }

  return {
    signInError: outcome?.visit === isCurrentVisit ? outcome.error : undefined,
    startAction,
  };
}

/** A loading placeholder for a list. */
export function Loading({ label }: { label?: string }) {
  const { t } = useI18n();
  return (
    <ListSkeleton className="loading" label={label ?? t("common.loading")} />
  );
}

/**
 * Text in which every occurrence of the billing site address is a link,
 * for server messages such as billing errors. The control plane always names
 * the production address, so a local console replaces it with its own.
 */
export function TextWithAccountsLink({ text }: { text: string }) {
  const parts = text
    .replaceAll(PRODUCTION_ACCOUNTS_URL, ACCOUNTS_URL)
    .split(ACCOUNTS_URL);
  return (
    <>
      {parts.map((part, i) => (
        <span key={i}>
          {i > 0 ? (
            <a href={ACCOUNTS_URL} target="_blank" rel="noreferrer">
              {ACCOUNTS_URL}
            </a>
          ) : null}
          {part}
        </span>
      ))}
    </>
  );
}

/**
 * The sign-in button of an `unauthenticated` notice. It reads the auth context
 * here and not in `ErrorNotice`, so that a notice for any other error (for
 * example the callback page's, which a test or a caller may mount without an
 * auth provider) does not need one.
 */
function SignInButton({ onSignIn }: { onSignIn?: () => void | Promise<void> }) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <>
      <Button
        type="button"
        variant={ButtonVariant.Secondary}
        pendingAnnouncement={t("common.loading")}
        onClick={onSignIn ?? auth.signIn}
      >
        {t("common.signInWithDelino")}
      </Button>
      <SignInFailureNotice />
    </>
  );
}

/**
 * The alert for a browser that blocks local storage. "Try again" reloads the
 * page. A page that holds state which the reload would lose (the invitation
 * secret) passes `onRetry` to keep that state first and reload itself.
 */
export function SignInStorageNotice({ onRetry }: { onRetry?: () => void }) {
  const { t } = useI18n();
  return (
    <>
      <p role="alert">{t("auth.storageUnavailable")}</p>
      <Button onClick={onRetry ?? (() => window.location.reload())}>
        {t("common.tryAgain")}
      </Button>
    </>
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
  return auth.signInFailed ? <p role="alert">{t("signIn.failed")}</p> : null;
}

/**
 * A failed request, with a retry button. A billing error shows its reason
 * with the billing link and never offers a retry, because it is terminal.
 * An `unauthenticated` error, from the server or from a token request that
 * failed, cannot succeed on a retry: the notice offers the sign-in instead.
 * The Logto SDK keeps reporting the user as signed in after a failed token
 * refresh, so the signed-out view never shows. `onSignIn` replaces the
 * default `auth.signIn()` for a page that must prepare the redirect first.
 * A `not_found`, `permission_denied` or `invalid_argument` error never offers
 * a retry either: the same request fails the same way, so the button would be
 * futile. `children` (for example a link out of the page) render after the
 * buttons. `subject` names the failed list in the alert, and `retryLabel`
 * overrides the retry button's accessible name when several notices share the
 * displayed text. `description` adds context before the error inside the alert
 * and describes the retry button.
 */
export function ErrorNotice({
  error,
  onRetry,
  onSignIn,
  subject,
  retryLabel,
  description,
  children,
}: {
  error: unknown;
  onRetry?: () => void | Promise<unknown>;
  onSignIn?: () => void | Promise<void>;
  subject?: string;
  retryLabel?: string;
  description?: string;
  children?: ReactNode;
}) {
  const i18n = useI18n();
  const descriptionId = useId();
  const billing = billingReasonOf(error) !== undefined;
  const retryFutile =
    error instanceof ConnectError &&
    (error.code === Code.NotFound ||
      error.code === Code.PermissionDenied ||
      error.code === Code.InvalidArgument);
  const unauthenticated =
    error instanceof ConnectError && error.code === Code.Unauthenticated;
  const message = <TextWithAccountsLink text={errorMessage(error, i18n)} />;
  return (
    <div className="notice notice-error" role="alert">
      <p>
        {description === undefined ? null : (
          <>
            <span id={descriptionId}>{description}</span>{" "}
          </>
        )}
        {subject === undefined
          ? message
          : i18n.rich("errors.subject", {
              subject: <strong>{subject}</strong>,
              error: message,
            })}
      </p>
      {unauthenticated ? (
        <SignInButton onSignIn={onSignIn} />
      ) : onRetry && !billing && !retryFutile ? (
        <Button
          variant={ButtonVariant.Secondary}
          pendingAnnouncement={i18n.t("common.loading")}
          aria-label={retryLabel}
          aria-describedby={
            description === undefined ? undefined : descriptionId
          }
          onClick={onRetry}
        >
          {i18n.t("common.tryAgain")}
        </Button>
      ) : null}
      {children}
    </div>
  );
}

/** The part of a React Query result that the boundary reads. */
export interface BoundaryQuery<T> {
  data: T | undefined;
  error: unknown;
  isPending: boolean;
  isFetching: boolean;
  refetch: () => unknown;
}

/**
 * Whether a query failure replaces the content with a full error notice:
 * there is no loaded data to show, or the error is terminal. A failed
 * refetch of loaded data with a transient error returns false, because
 * React Query keeps `data` next to the `error` and the content, with its
 * open dialogs and typed values, must stay mounted.
 */
export function showsFullError(query: BoundaryQuery<unknown>): boolean {
  if (query.error === null || query.error === undefined) return false;
  return query.data === undefined || isTerminalError(query.error);
}

/**
 * The non-blocking notice of a failed refetch of loaded data. The content
 * stays visible and may be out of date. The notice goes away on the next
 * successful fetch, because the query then clears its error.
 */
export function RefreshFailedNotice({
  query,
  subject,
  retryLabel,
}: {
  query: BoundaryQuery<unknown>;
  subject?: string;
  retryLabel?: string;
}) {
  const i18n = useI18n();
  const billing = billingReasonOf(query.error) !== undefined;
  const message = (
    <TextWithAccountsLink text={errorMessage(query.error, i18n)} />
  );
  return (
    <div className="notice notice-error" role="alert">
      <p>
        {i18n.rich("errors.refreshFailed", {
          error:
            subject === undefined
              ? message
              : i18n.rich("errors.subject", {
                  subject: <strong>{subject}</strong>,
                  error: message,
                }),
        })}
      </p>
      {billing ? null : (
        <Button
          variant={ButtonVariant.Secondary}
          disabled={query.isFetching}
          aria-label={retryLabel}
          onClick={() => void query.refetch()}
        >
          {i18n.t("common.tryAgain")}
        </Button>
      )}
    </div>
  );
}

/**
 * Renders the state of a query: a loading placeholder while the first load
 * runs, the full error notice when there is no data or the error is terminal
 * (see `showsFullError`), and otherwise the content. A failed refetch of
 * loaded data with a transient error renders the content with a
 * `RefreshFailedNotice` above it, so the content never unmounts.
 */
export function QueryBoundary<T>({
  query,
  loading,
  subject,
  retryLabel,
  children,
}: {
  query: BoundaryQuery<T>;
  loading: string;
  subject?: string;
  retryLabel?: string;
  children: (data: T) => ReactNode;
}) {
  const failed = query.error !== null && query.error !== undefined;
  if (query.isPending || (query.data === undefined && !failed)) {
    return <Loading label={loading} />;
  }
  if (showsFullError(query)) {
    return (
      <ErrorNotice
        error={query.error}
        onRetry={() => void query.refetch()}
        subject={subject}
        retryLabel={retryLabel}
      />
    );
  }
  return (
    <>
      {failed ? (
        <RefreshFailedNotice
          query={query}
          subject={subject}
          retryLabel={retryLabel}
        />
      ) : null}
      {children(query.data as T)}
    </>
  );
}

/** The objects of a list that `MorePagesNotice` names. */
export enum ListNoun {
  Organizations = "organizations",
  Devices = "devices",
  Members = "members",
  PendingInvitations = "pendingInvitations",
  EnrollmentTokens = "enrollmentTokens",
  ApiKeys = "apiKeys",
  Snapshots = "snapshots",
  Sandboxes = "sandboxes",
  Templates = "templates",
}

/** The texts of `MorePagesNotice`, one whole sentence per list. */
const MORE_PAGES_TEXT = {
  [ListNoun.Organizations]: {
    notShown: "morePages.organizations.notShown",
    loading: "morePages.organizations.loading",
  },
  [ListNoun.Devices]: {
    notShown: "morePages.devices.notShown",
    loading: "morePages.devices.loading",
  },
  [ListNoun.Members]: {
    notShown: "morePages.members.notShown",
    loading: "morePages.members.loading",
  },
  [ListNoun.PendingInvitations]: {
    notShown: "morePages.pendingInvitations.notShown",
    loading: "morePages.pendingInvitations.loading",
  },
  [ListNoun.EnrollmentTokens]: {
    notShown: "morePages.enrollmentTokens.notShown",
    loading: "morePages.enrollmentTokens.loading",
  },
  [ListNoun.ApiKeys]: {
    notShown: "morePages.apiKeys.notShown",
    loading: "morePages.apiKeys.loading",
  },
  [ListNoun.Snapshots]: {
    notShown: "morePages.snapshots.notShown",
    loading: "morePages.snapshots.loading",
  },
  [ListNoun.Sandboxes]: {
    notShown: "morePages.sandboxes.notShown",
    loading: "morePages.sandboxes.loading",
  },
  [ListNoun.Templates]: {
    notShown: "morePages.templates.notShown",
    loading: "morePages.templates.loading",
  },
} as const satisfies Record<
  ListNoun,
  { notShown: MessageKey; loading: MessageKey }
>;

/**
 * The state of the pages that a list has not loaded yet: a status while the
 * console follows the continuation token, and the error with a retry when a
 * later page failed. It renders nothing when the list is complete.
 *
 * `noun` names the listed objects.
 */
export function MorePagesNotice({
  noun,
  pages,
  subject,
  retryLabel,
}: {
  noun: ListNoun;
  pages: Pick<
    FollowedPages,
    "isIncomplete" | "isLoadingMore" | "loadMoreError" | "retryLoadMore"
  >;
  subject?: string;
  retryLabel?: string;
}) {
  const { t } = useI18n();
  const text = MORE_PAGES_TEXT[noun];
  if (pages.loadMoreError) {
    return (
      <>
        {pages.isLoadingMore ? (
          <p className="muted" role="status">
            {t(text.loading)}
          </p>
        ) : null}
        <ErrorNotice
          error={pages.loadMoreError}
          onRetry={pages.retryLoadMore}
          subject={subject}
          retryLabel={retryLabel}
          description={t(text.notShown)}
        />
      </>
    );
  }
  if (pages.isIncomplete) {
    return (
      <p className="muted" role="status">
        {t(text.loading)}
      </p>
    );
  }
  return null;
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
 * The horizontally scrolling wrapper of a table. The name and `tabIndex` make
 * the scroll region reachable and operable with the keyboard (arrow keys
 * scroll it once it has focus) and announce it to screen readers.
 */
export function TableRegion({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  return (
    <DataTableRegion className="table-wrap" aria-label={label}>
      {children}
    </DataTableRegion>
  );
}

const SANDBOX_BADGE: Partial<Record<SandboxState, BadgeVariant>> = {
  [SandboxState.RUNNING]: BadgeVariant.Success,
  [SandboxState.QUEUED]: BadgeVariant.Warning,
  [SandboxState.CREATING]: BadgeVariant.Warning,
  [SandboxState.DELETING]: BadgeVariant.Warning,
  [SandboxState.FAILED]: BadgeVariant.DangerSubtle,
  [SandboxState.UNREACHABLE]: BadgeVariant.DangerSubtle,
};

export function SandboxStateBadge({
  state,
  lastKnownState,
}: {
  state: SandboxState;
  lastKnownState?: SandboxState | undefined;
}) {
  const i18n = useI18n();
  // A last-known state that this client does not know shows no state.
  const lastKnownKey: MessageKey | undefined =
    lastKnownState === undefined
      ? undefined
      : labels.sandboxStateLastKnown[lastKnownState];
  const text =
    state === SandboxState.UNREACHABLE && lastKnownKey !== undefined
      ? i18n.t(lastKnownKey)
      : enumText(i18n, labels.sandboxState, state);
  return (
    <Badge variant={SANDBOX_BADGE[state] ?? BadgeVariant.Neutral}>{text}</Badge>
  );
}

/** A deadline value: its visible text and, when it shows one, its instant. */
export function DeadlineValue({ value }: { value: DeadlineText }) {
  return value.dateTime === undefined ? (
    <>{value.text}</>
  ) : (
    <time dateTime={value.dateTime}>{value.text}</time>
  );
}

export function DeviceStateBadge({ state }: { state: DeviceState }) {
  const i18n = useI18n();
  const variant =
    state === DeviceState.ONLINE
      ? BadgeVariant.Success
      : state === DeviceState.REMOVED
        ? BadgeVariant.DangerSubtle
        : BadgeVariant.Neutral;
  return (
    <Badge variant={variant}>{enumText(i18n, labels.deviceState, state)}</Badge>
  );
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
  const missing = secret !== undefined && secret.trim() === "";
  return (
    <DelinoSecretDialog
      title={title}
      description={missing ? t("secret.missing") : t("secret.description")}
      label={label}
      secret={secret}
      hint={hint}
      doneLabel={t("common.done")}
      copyLabel={t("secret.copy")}
      copiedMessage={t("secret.copied")}
      copyFailedMessage={t("secret.copyFailed")}
      pendingAnnouncement={t("common.loading")}
      onClose={onClose}
      onOpenChangeComplete={focusPageHeadingAfterClose}
      valueClassName="secret-value"
    />
  );
}

/**
 * Brings a focused control into view inside the scrolling dialog panel. The
 * UI SDK focuses the initial control and wraps keyboard focus with
 * `preventScroll: true`, so a tall dialog on a short viewport would leave the
 * focused control below the visible part of the panel.
 */
function revealFocusedControl(event: FocusEvent<HTMLDivElement>) {
  const target = event.target;
  // Sequential focus controls have a non-negative tab index. A container
  // focused with `tabIndex={-1}` has its own reveal rule, such as the sandbox
  // create explanation that scrolls to the start of the panel.
  if (!(target instanceof HTMLElement) || target.tabIndex < 0) return;
  // A control already inside the visible panel needs no scroll. In particular,
  // a pointer press focuses a visible control before release, and recentering
  // it here could move it away from the pointer and cancel the click.
  const panel = event.currentTarget.getBoundingClientRect();
  const control = target.getBoundingClientRect();
  const visible =
    control.height > 0 &&
    control.top >= panel.top &&
    control.bottom <= panel.bottom;
  if (!visible) {
    target.scrollIntoView({ block: "center" });
  }
}

/**
 * An explicit confirmation step for a destructive action. The cancel
 * button comes first and gets the focus; Escape closes the dialog.
 *
 * `onConfirm` receives the opening that started the request. A caller that
 * redirects after the request succeeds does so only while the opening is
 * current, so a request that settles after Escape, Cancel or a click outside
 * does not move the user away from the page they went to since.
 * Return false if the action could not start and the dialog should stay open.
 * `onClosed` runs once the dialog has finished closing, after the focus
 * fallback to the page heading.
 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  onConfirm,
  onOpenChange,
  onClosed,
}: {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  onConfirm: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  onClosed?: () => void;
}) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    // Adjust state while rendering: every time the dialog opens again it
    // starts without the notice of an earlier failure, including a failure
    // that arrived after the dialog was already closed, and without the
    // pending state of an earlier request.
    setWasOpen(open);
    setPending(false);
    if (open) setError(undefined);
  }
  const dialogOpening = useDialogOpening(open);
  const confirm = async () => {
    if (pending) return;
    const mine = dialogOpening.begin();
    setPending(true);
    // A retry removes the notice of the previous failure.
    setError(undefined);
    try {
      const result = await onConfirm(mine);
      if (result !== false && mine.isCurrent()) onOpenChange(false);
    } catch (e) {
      if (mine.isCurrent()) setError(e);
    } finally {
      if (mine.isCurrent()) setPending(false);
    }
  };
  return (
    <AlertDialog
      open={open}
      onOpenChangeComplete={(complete) => {
        focusPageHeadingAfterClose(complete);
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
      <AlertDialogContent onFocus={revealFocusedControl}>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription>{description}</AlertDialogDescription>
        {error !== undefined ? <ErrorNotice error={error} /> : null}
        <AlertDialogActions>
          <AlertDialogClose>{t("common.cancel")}</AlertDialogClose>
          <Button
            variant={ButtonVariant.Danger}
            disabled={pending}
            // Keep the focused confirmation in the keyboard order while the
            // request runs; the button ignores presses without a native
            // disabled attribute that would drop focus to the page body.
            focusableWhenDisabled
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
  formRef,
  onSubmit,
  onOpenChange,
  children,
  wide = false,
  submitDisabled = false,
  errorResetKey,
  revealError = false,
}: {
  open: boolean;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  formRef?: Ref<HTMLFormElement>;
  /** Disables the submit button, for example while there is nothing to submit. */
  submitDisabled?: boolean;
  /**
   * Clears a submission error when the form's current request changes. A
   * failure that arrives after that change belongs to the earlier request and
   * is not shown on the new one.
   */
  errorResetKey?: string;
  /**
   * Brings a new submission error notice into view and moves focus to it.
   * Use it when a long form can leave the notice below the visible part of the
   * dialog panel.
   */
  revealError?: boolean;
  /** A wider panel for forms with several fields per row. */
  wide?: boolean;
  /**
   * Sends the request of the form. `opening` is the opening that submitted
   * it. The caller changes what belongs to that opening (closing the form,
   * resetting its fields, showing a new secret or opening the new object's
   * page) only while `opening.isCurrent()`, so a request that settles after
   * Escape, Cancel or a click outside does not change the next opening.
   * Work that belongs to the data, such as cache invalidation, runs either
   * way.
   */
  onSubmit: (opening: DialogOpening) => Promise<unknown>;
  onOpenChange: (open: boolean) => void;
  /**
   * The form fields, or a function of `{ pending }` so a field that must not
   * change while the submission runs can pass it to its `disabled` state.
   */
  children: ReactNode | ((state: { pending: boolean }) => ReactNode);
}) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>();
  const errorNotice = useRef<HTMLDivElement>(null);
  const revealErrorNotice = useRef(false);
  const [shownErrorResetKey, setShownErrorResetKey] = useState(errorResetKey);
  const errorResetKeyRef = useRef(errorResetKey);
  errorResetKeyRef.current = errorResetKey;
  const [pending, setPending] = useState(false);
  const [wasOpen, setWasOpen] = useState(open);
  if (shownErrorResetKey !== errorResetKey) {
    setShownErrorResetKey(errorResetKey);
    setError(undefined);
  }
  if (open !== wasOpen) {
    // Adjust state while rendering: every time the dialog opens again it
    // starts without the notice of an earlier failure, including a failure
    // that arrived after the dialog was already closed, and without the
    // pending state of an earlier request.
    setWasOpen(open);
    setPending(false);
    if (open) setError(undefined);
  }
  const dialogOpening = useDialogOpening(open);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending || submitDisabled) return;
    const mine = dialogOpening.begin();
    setPending(true);
    setError(undefined);
    try {
      await onSubmit(mine);
    } catch (e) {
      // This closure holds the reset key of the submitted request. If an edit
      // changed the key while the request ran, the failure is outdated.
      if (mine.isCurrent() && errorResetKeyRef.current === errorResetKey) {
        revealErrorNotice.current = revealError;
        setError(e);
      }
    } finally {
      // A request of an ended opening must not clear the pending state of
      // the request that the current opening sent.
      if (mine.isCurrent()) setPending(false);
    }
  };
  useEffect(() => {
    if (!revealErrorNotice.current) return;
    revealErrorNotice.current = false;
    const notice = errorNotice.current;
    if (notice === null) return;
    // Center the notice so its message and the actions below it are visible.
    notice.focus({ preventScroll: true });
    notice.scrollIntoView({ block: "center" });
  }, [error]);
  return (
    <Dialog
      open={open}
      onOpenChangeComplete={focusPageHeadingAfterClose}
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
        onFocus={revealFocusedControl}
      >
        <DialogTitle>{title}</DialogTitle>
        {description ? (
          <DialogDescription>{description}</DialogDescription>
        ) : null}
        <form ref={formRef} className="form" onSubmit={submit} noValidate>
          {typeof children === "function" ? children({ pending }) : children}
          {error !== undefined ? (
            <div ref={errorNotice} className="form-error" tabIndex={-1}>
              <ErrorNotice error={error} />
            </div>
          ) : null}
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
    <DetailItem className="detail" term={term}>
      {children}
    </DetailItem>
  );
}

/** Shortens a UUID for display; the full value stays in the title. */
export function ShortId({ id }: { id: string }) {
  return <DelinoShortId id={id} className="id" />;
}
