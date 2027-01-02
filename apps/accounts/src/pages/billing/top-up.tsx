// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createContextValues,
} from "@connectrpc/connect";
import { createConnectQueryKey, useTransport } from "@connectrpc/connect-query";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  TopUpReplayRejectionSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  onlineManager,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  billingAccountLabel,
  sharedNameAccountIds,
} from "../../account-names.ts";
import {
  cancelPendingFirstRead,
  invalidateBillingAccountService,
  sendAllowedKey,
  SendNotAllowedError,
} from "../../api.ts";
import { useBillingAccount } from "../../components/shell.tsx";
import { ErrorNotice, useDialogSubmission } from "../../components/ui.tsx";
import {
  AMOUNT_INPUT_EXAMPLE_USD_MICROS,
  checkTopUpAmount,
  TOP_UP_MAX_USD_MICROS,
  TOP_UP_MIN_USD_MICROS,
} from "../../forms.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  formatCredits,
  paymentHint,
  toAmountInput,
  withAmountInputGuidance,
} from "../../money.ts";
import { useAllPages } from "../../paging.ts";
import { sameBillingAccountId, uuidV7 } from "../../uuid.ts";

// The server's 24-hour window starts when it records the top-up. Start the
// client window earlier, at the first submission, and never extend it on retry.
// The window ends at the earlier of two limits: 24 hours on the wall clock and
// 24 hours on the monotonic clock. Once the app observes the end of the window,
// it records that on the in-memory attempt, so a later backward wall-clock
// adjustment cannot reopen the retry.
const REPLAY_WINDOW_MS = 24 * 60 * 60 * 1000;

enum AttemptStatus {
  /** A first submission waits for the connection before it is sent. */
  Queued,
  /** A retry waits for the connection before it is sent. */
  RetryQueued,
  Pending,
  Unresolved,
  Accepted,
  Rejected,
}

interface TopUpAttempt {
  request: {
    billingAccountId: string;
    idempotencyKey: string;
    amountUsdMicros: bigint;
  };
  /** Wall-clock submission time. Used for display and the UUID v7 timestamp. */
  submittedAt: number;
  /** `performance.now()` at the first submission. Immune to wall-clock changes. */
  monotonicStart: number;
  status: AttemptStatus;
  /** The service has no top-up to replay, so this attempt cannot be retried. */
  replayUnavailable?: boolean;
  /** True after the app observed the end of this attempt's retry window. */
  retryWindowEnded?: boolean;
  /** The last failed request error, for the dialog's error notice. */
  error?: unknown;
  /** True when the app sends this attempt after reconnecting from offline. */
  autoSent?: boolean;
}

/** Milliseconds until the retry window ends; zero or less once it has ended. */
function replayTimeRemaining(attempt: TopUpAttempt): number {
  if (attempt.retryWindowEnded) return 0;
  return Math.min(
    attempt.submittedAt + REPLAY_WINDOW_MS - Date.now(),
    attempt.monotonicStart + REPLAY_WINDOW_MS - performance.now(),
  );
}

function queued(attempt: TopUpAttempt): boolean {
  return (
    attempt.status === AttemptStatus.Queued ||
    attempt.status === AttemptStatus.RetryQueued
  );
}

function unresolved(attempt: TopUpAttempt): boolean {
  return (
    queued(attempt) ||
    attempt.status === AttemptStatus.Pending ||
    attempt.status === AttemptStatus.Unresolved
  );
}

/** Subscribes to the connection state that React Query uses for requests. */
function useOnline(): boolean {
  return useSyncExternalStore(
    (notify) => onlineManager.subscribe(notify),
    () => onlineManager.isOnline(),
    () => true,
  );
}

/**
 * Short visible identifier for one attempt, from the random tail of its
 * idempotency key. Two attempts submitted in the same millisecond have
 * distinct tails.
 */
function attemptReference(idempotencyKey: string): string {
  return idempotencyKey.slice(-8).toUpperCase();
}

function isDefinitiveFailure(error: unknown, replay: boolean): boolean {
  if (!(error instanceof ConnectError)) return false;
  if (error.code === Code.FailedPrecondition) return true;
  // These codes can reject a first request before it reaches Paddle. If a
  // retry gets one of these codes, the first request could still have charged.
  return (
    !replay &&
    (error.code === Code.InvalidArgument ||
      error.code === Code.Unauthenticated ||
      error.code === Code.PermissionDenied ||
      error.code === Code.NotFound)
  );
}

/** Whether the transport stopped a retry because its window had closed. */
function notSent(error: unknown): boolean {
  return (
    error instanceof ConnectError && error.cause instanceof SendNotAllowedError
  );
}

/**
 * Whether the service answered a retry that it has no top-up to replay, for
 * example because the retry arrived after the replay window. The retry started
 * no charge, and the result of the first request stays unknown.
 */
function replayNotAvailable(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    error.code === Code.NotFound &&
    error.findDetails(TopUpReplayRejectionSchema).length > 0
  );
}

interface TopUpQueue {
  attempts: TopUpAttempt[];
  send: (attempt: TopUpAttempt, replay: boolean) => Promise<void>;
  queue: (attempt: TopUpAttempt, replay: boolean) => void;
  /** Drops accepted and rejected attempts when the dialog opens. */
  prune: () => void;
  /** Claims the acceptance notice of an attempt once per provider lifetime. */
  claimAccepted: (idempotencyKey: string) => boolean;
  /** Keeps the retry window ended for this attempt across clock changes. */
  markRetryWindowEnded: (idempotencyKey: string) => void;
}

const TopUpQueueContext = createContext<TopUpQueue | undefined>(undefined);

/**
 * Retains submitted top-up attempts for one billing account page and sends
 * queued attempts after reconnect, also while another billing section is open.
 */
export function TopUpQueueProvider({ children }: { children?: ReactNode }) {
  const queryClient = useQueryClient();
  const transport = useTransport();
  const online = useOnline();
  // connect-query's mutation cannot pass call options, so call the client.
  const topUp = useMutation({
    mutationFn: ({
      attempt,
      replay,
    }: {
      attempt: TopUpAttempt;
      replay: boolean;
    }) =>
      createClient(CreditService, transport).createTopUp(
        // The service measures the replay window when a retry arrives, so a
        // retry asks it never to start a new charge.
        { ...attempt.request, replayOnly: replay },
        {
          // Do not send a retry after the replay window: check again at the
          // time of sending. A first submission opens the window.
          contextValues: replay
            ? createContextValues().set(
                sendAllowedKey,
                () => replayTimeRemaining(attempt) > 0,
              )
            : undefined,
        },
      ),
    // The app queues an offline submission itself; React Query must not pause
    // the mutation and send it later without a visible state transition.
    networkMode: "always",
  });
  const [attempts, setAttempts] = useState<TopUpAttempt[]>([]);
  const notifiedAccepted = useRef(new Set<string>());
  const claimAccepted = useCallback((key: string) => {
    if (notifiedAccepted.current.has(key)) return false;
    notifiedAccepted.current.add(key);
    return true;
  }, []);
  const markRetryWindowEnded = useCallback((key: string) => {
    setAttempts((current) => {
      if (
        !current.some(
          (item) =>
            item.request.idempotencyKey === key && !item.retryWindowEnded,
        )
      ) {
        return current;
      }
      return current.map((item) =>
        item.request.idempotencyKey === key
          ? { ...item, retryWindowEnded: true }
          : item,
      );
    });
  }, []);

  const send = async (
    attempt: TopUpAttempt,
    replay: boolean,
    autoSent = false,
  ) => {
    const key = attempt.request.idempotencyKey;
    setAttempts((current) =>
      current.some((item) => item.request.idempotencyKey === key)
        ? current.map((item) =>
            item.request.idempotencyKey === key
              ? {
                  ...item,
                  status: AttemptStatus.Pending,
                  error: undefined,
                  replayUnavailable: undefined,
                  autoSent,
                }
              : item,
          )
        : [
            ...current,
            {
              ...attempt,
              status: AttemptStatus.Pending,
              error: undefined,
              replayUnavailable: undefined,
              autoSent,
            },
          ],
    );
    const finish = (
      status: AttemptStatus,
      error?: unknown,
      replayUnavailable?: boolean,
      retryWindowEnded = false,
    ) =>
      setAttempts((current) =>
        current.map((item) =>
          item.request.idempotencyKey === key
            ? {
                ...item,
                status,
                error: status === AttemptStatus.Accepted ? undefined : error,
                replayUnavailable,
                retryWindowEnded: retryWindowEnded || item.retryWindowEnded,
              }
            : item,
        ),
      );
    try {
      await topUp.mutateAsync({ attempt, replay });
    } catch (error) {
      finish(
        isDefinitiveFailure(error, replay)
          ? AttemptStatus.Rejected
          : AttemptStatus.Unresolved,
        error,
        replayNotAvailable(error),
        notSent(error),
      );
      throw error;
    }
    finish(AttemptStatus.Accepted);
    // Invalidation reuses an in-flight first balance read, and its response
    // can predate this payment. Cancel that read for the paying account first
    // so the invalidation starts a new request. The invalidation refreshes
    // only the paying account, so another account's active reads, including
    // an invoice continuation, keep their in-flight requests.
    const cancellation = cancelPendingFirstRead(queryClient, {
      queryKey: createConnectQueryKey({
        schema: CreditService.method.getBalance,
        transport,
        input: { billingAccountId: attempt.request.billingAccountId },
        cardinality: "finite",
      }),
      exact: true,
    });
    const billingAccountId = attempt.request.billingAccountId;
    void (cancellation
      ? cancellation.then(() =>
          invalidateBillingAccountService(
            queryClient,
            CreditService,
            billingAccountId,
          ),
        )
      : invalidateBillingAccountService(
          queryClient,
          CreditService,
          billingAccountId,
        ));
  };

  const queue = (attempt: TopUpAttempt, replay: boolean) => {
    const key = attempt.request.idempotencyKey;
    const status = replay ? AttemptStatus.RetryQueued : AttemptStatus.Queued;
    setAttempts((current) =>
      current.some((item) => item.request.idempotencyKey === key)
        ? current.map((item) =>
            item.request.idempotencyKey === key
              ? {
                  ...item,
                  status,
                  error: undefined,
                  autoSent: false,
                }
              : item,
          )
        : [
            ...current,
            {
              ...attempt,
              status,
              error: undefined,
              autoSent: false,
            },
          ],
    );
  };

  const sendingQueued = useRef(new Set<string>());
  useEffect(() => {
    if (!online) return;
    const next = attempts.find(queued);
    if (next === undefined) return;
    const key = next.request.idempotencyKey;
    if (sendingQueued.current.has(key)) return;
    sendingQueued.current.add(key);
    const replay = next.status === AttemptStatus.RetryQueued;
    void (async () => {
      try {
        if (replay && replayTimeRemaining(next) <= 0) {
          setAttempts((current) =>
            current.map((item) =>
              item.request.idempotencyKey === key
                ? {
                    ...item,
                    status: AttemptStatus.Unresolved,
                    retryWindowEnded: true,
                  }
                : item,
            ),
          );
          return;
        }
        await send(next, replay, true);
      } catch {
        // `send` stores the failed outcome and error on the attempt; the
        // dialog or the reopened review selection shows them.
      } finally {
        sendingQueued.current.delete(key);
      }
    })();
  }, [online, attempts]);

  return (
    <TopUpQueueContext.Provider
      value={{
        attempts,
        send,
        queue,
        prune: () => setAttempts((current) => current.filter(unresolved)),
        claimAccepted,
        markRetryWindowEnded,
      }}
    >
      {children}
    </TopUpQueueContext.Provider>
  );
}

function useTopUpQueue(): TopUpQueue {
  const value = useContext(TopUpQueueContext);
  if (value === undefined) {
    throw new Error("useTopUpQueue needs a top-up queue provider");
  }
  return value;
}

/**
 * The billing accounts that the app already loaded for the Home preview, the
 * billing list or the switcher. Reading the cached list lets the top-up
 * dialog compare names with the loaded accounts without a list read of its
 * own.
 */
function useLoadedBillingAccounts() {
  return useAllPages(
    BillingAccountService.method.listBillingAccounts,
    {},
    (page) => ({
      items: page.billingAccounts,
      nextPageToken: page.nextPageToken,
    }),
    (account) => account.billingAccountId,
    {
      enabled: false,
      refetchOnMount: false,
      refetchOnReconnect: false,
      refetchOnWindowFocus: false,
    },
  ).items;
}

/** Top-up controls and dialog for the billing overview. */
export function TopUpActions({
  canPay,
  active,
  recheckActive,
  subscriptionLoaded,
  onAccepted,
}: {
  canPay: boolean;
  active: boolean;
  /**
   * Checks the effective billing standing at the time of a new charge and
   * updates the rendered state when a recorded deadline has passed.
   */
  recheckActive: () => boolean;
  subscriptionLoaded: boolean;
  /**
   * Called once for each accepted charge, for a first submission and for a
   * retry, with the billing account that paid. A rejected or unresolved
   * attempt never calls it.
   */
  onAccepted?: (billingAccountId: string) => void;
}) {
  const i18n = useI18n();
  const { t } = i18n;
  const currentI18n = useCurrentI18n(i18n);
  const {
    attempts,
    send,
    queue: queueAttempt,
    prune,
    claimAccepted,
    markRetryWindowEnded,
  } = useTopUpQueue();
  const [dialog, setDialog] = useState<{
    opening: number;
    attemptKey?: string;
  }>();
  const opening = useRef(0);
  const recoverable = attempts.find(unresolved);
  if (!canPay && dialog !== undefined) setDialog(undefined);

  const show = (attemptKey?: string) => {
    // Only a new draft needs active standing; reviewing an unresolved attempt
    // never starts a new charge.
    if (attemptKey === undefined && !recheckActive()) return;
    prune();
    setDialog({ opening: ++opening.current, attemptKey });
  };
  const close = () => setDialog(undefined);

  const queue = (attempt: TopUpAttempt, replay: boolean) => {
    const key = attempt.request.idempotencyKey;
    queueAttempt(attempt, replay);
    // The open dialog now shows this attempt, so its acceptance can close it.
    setDialog((current) =>
      current === undefined ? current : { ...current, attemptKey: key },
    );
  };

  useEffect(() => {
    for (const attempt of attempts) {
      if (attempt.status !== AttemptStatus.Accepted) continue;
      if (!claimAccepted(attempt.request.idempotencyKey)) continue;
      onAccepted?.(attempt.request.billingAccountId);
    }
  }, [attempts, onAccepted, claimAccepted]);

  useEffect(() => {
    const key = dialog?.attemptKey;
    if (key === undefined) return;
    const accepted = attempts.find(
      (attempt) =>
        attempt.request.idempotencyKey === key &&
        attempt.autoSent === true &&
        attempt.status === AttemptStatus.Accepted,
    );
    if (accepted === undefined) return;
    setDialog(undefined);
    const current = currentI18n.current;
    toast.success(
      current.t("topUp.accepted", {
        amount: formatCredits(accepted.request.amountUsdMicros, current),
      }),
    );
  }, [attempts, dialog, currentI18n]);

  if (!canPay) return null;
  return (
    <>
      <div className="actions">
        <Button
          disabled={!active && recoverable === undefined}
          onClick={() => show(recoverable?.request.idempotencyKey)}
        >
          {t("balance.topUp")}
        </Button>
        {!active && subscriptionLoaded ? (
          <span className="muted">{t("balance.topUpNeedsSubscription")}</span>
        ) : null}
      </div>
      <Dialog
        open={dialog !== undefined}
        onOpenChange={(open) => !open && close()}
      >
        <DialogContent>
          <DialogTitle>{t("topUp.title")}</DialogTitle>
          {dialog !== undefined ? (
            <TopUpForm
              key={dialog.opening}
              initialAttemptKey={dialog.attemptKey}
              attempts={attempts}
              active={active}
              recheckActive={recheckActive}
              onShow={show}
              onClose={close}
              onSend={send}
              onQueue={queue}
              onRetryWindowEnded={markRetryWindowEnded}
            />
          ) : null}
        </DialogContent>
      </Dialog>
    </>
  );
}

function TopUpForm({
  initialAttemptKey,
  attempts,
  active,
  recheckActive,
  onShow,
  onClose,
  onSend,
  onQueue,
  onRetryWindowEnded,
}: {
  initialAttemptKey?: string;
  attempts: TopUpAttempt[];
  active: boolean;
  recheckActive: () => boolean;
  onShow: (attemptKey?: string) => void;
  onClose: () => void;
  onSend: (attempt: TopUpAttempt, replay: boolean) => Promise<void>;
  onQueue: (attempt: TopUpAttempt, replay: boolean) => void;
  onRetryWindowEnded: (idempotencyKey: string) => void;
}) {
  const i18n = useI18n();
  const { lang, t } = i18n;
  const currentI18n = useCurrentI18n(i18n);
  const online = useOnline();
  const queueing = useRef(false);
  useEffect(() => {
    if (online) queueing.current = false;
  }, [online]);
  const { billingAccountId, name } = useBillingAccount();
  const loadedAccounts = useLoadedBillingAccounts();
  const accountLabel = billingAccountLabel({ billingAccountId, name });
  // Compare the current account with the accounts the app already loaded so
  // that a namesake gets the account ID at the point of payment.
  const nameShared = sharedNameAccountIds([
    ...loadedAccounts.filter(
      (account) =>
        !sameBillingAccountId(account.billingAccountId, billingAccountId),
    ),
    { billingAccountId, name },
  ]).has(billingAccountId);
  const [amount, setAmount] = useState(toAmountInput(TOP_UP_MIN_USD_MICROS));
  // The rejected input, not the message text, so that the dialog translates the
  // error with the current catalog.
  const [invalidAmount, setInvalidAmount] = useState<string>();
  const amountCheck =
    invalidAmount === undefined
      ? undefined
      : checkTopUpAmount(invalidAmount, i18n);
  const [attemptKey, setAttemptKey] = useState(initialAttemptKey);
  const { pending, error, submit, clearError } = useDialogSubmission(true);
  const attempt = attempts.find(
    (item) => item.request.idempotencyKey === attemptKey,
  );
  const shownError = error ?? attempt?.error;
  const [expired, setExpired] = useState(
    () => attempt !== undefined && replayTimeRemaining(attempt) <= 0,
  );
  const waitingForOutcome = attempt !== undefined && unresolved(attempt);
  // Submitting replaces the amount field or disables the retry button, and
  // Review replaces the Review button. Each leaves the focus on the document
  // body, outside the dialog, so move it to the status of the shown attempt.
  const statusRef = useRef<HTMLParagraphElement>(null);
  const shownAttemptKey = attempt?.request.idempotencyKey;
  const shownAttemptStatus = attempt?.status;
  useLayoutEffect(() => {
    if (shownAttemptKey === undefined) return;
    const status = statusRef.current;
    if (status === null) return;
    const active = status.ownerDocument.activeElement;
    if (
      active !== null &&
      active !== status.ownerDocument.body &&
      !active.matches(":disabled")
    ) {
      return;
    }
    status.focus({ preventScroll: true });
  }, [shownAttemptKey, shownAttemptStatus, pending]);
  // The effect reads the attempt through a ref so that a status change does
  // not restart the timer; only a different attempt does.
  const timedAttempt = useRef(attempt);
  timedAttempt.current = attempt;
  const attemptKeyInUse = attempt?.request.idempotencyKey;
  useEffect(() => {
    if (expired && attemptKeyInUse !== undefined) {
      onRetryWindowEnded(attemptKeyInUse);
    }
  }, [attemptKeyInUse, expired, onRetryWindowEnded]);
  useEffect(() => {
    if (attemptKeyInUse === undefined || expired || !waitingForOutcome) return;
    const expire = () => {
      const current = timedAttempt.current;
      if (current === undefined) return;
      const remaining = replayTimeRemaining(current);
      if (remaining <= 0) setExpired(true);
      else timer = window.setTimeout(expire, remaining);
    };
    let timer: number | undefined;
    expire();
    return () => window.clearTimeout(timer);
  }, [attemptKeyInUse, expired, waitingForOutcome]);

  const replay = attempt !== undefined;
  // No further retry of this attempt: its window ended, or the service has no
  // top-up to replay.
  const retryClosed = expired || attempt?.replayUnavailable === true;
  const canSubmit =
    attempt === undefined
      ? active
      : attempt.status === AttemptStatus.Unresolved && !retryClosed;
  const showSubmit =
    attempt === undefined ||
    (!queued(attempt) &&
      waitingForOutcome &&
      (!retryClosed || attempt.status === AttemptStatus.Pending));
  const send = (next: TopUpAttempt) => {
    if (!online) {
      // Queue the unsent request so closing the dialog cannot hide it.
      if (queueing.current) return;
      queueing.current = true;
      clearError();
      setAttemptKey(next.request.idempotencyKey);
      onQueue(next, replay);
      return;
    }
    return submit(
      async () => {
        setAttemptKey(next.request.idempotencyKey);
        try {
          return await onSend(next, replay);
        } catch (error) {
          // The expiry timer can be late, for example after a wall-clock jump.
          if (notSent(error)) setExpired(true);
          throw error;
        }
      },
      () => {
        onClose();
        const { t } = currentI18n.current;
        toast.success(
          t("topUp.accepted", {
            amount: formatCredits(
              next.request.amountUsdMicros,
              currentI18n.current,
            ),
          }),
        );
      },
    );
  };

  const onSubmit = () => {
    if (pending || !canSubmit) return;
    if (attempt !== undefined) {
      if (replayTimeRemaining(attempt) <= 0) {
        setExpired(true);
        return;
      }
      return send(attempt);
    }
    if (!recheckActive()) return;
    const checked = checkTopUpAmount(amount);
    if (!checked.ok) {
      setInvalidAmount(amount);
      return;
    }
    setInvalidAmount(undefined);
    const submittedAt = Date.now();
    const monotonicStart = performance.now();
    const idempotencyKey = uuidV7(submittedAt);
    return send({
      request: {
        billingAccountId,
        idempotencyKey,
        amountUsdMicros: checked.value,
      },
      submittedAt,
      monotonicStart,
      status: AttemptStatus.Pending,
    });
  };

  return (
    <>
      <p className="top-up-account">
        <span>{t("topUp.account", { name: accountLabel })}</span>
        {nameShared ? (
          <span className="muted account-id">
            {t("billingAccounts.accountId", { id: billingAccountId })}
          </span>
        ) : null}
      </p>
      <DialogDescription>
        {attempt === undefined
          ? withAmountInputGuidance(
              t("topUp.description", {
                min: formatCredits(TOP_UP_MIN_USD_MICROS, i18n),
                max: formatCredits(TOP_UP_MAX_USD_MICROS, i18n),
              }),
              AMOUNT_INPUT_EXAMPLE_USD_MICROS,
              i18n,
            )
          : t("topUp.submittedAmount", {
              amount: formatCredits(attempt.request.amountUsdMicros, i18n),
            })}
      </DialogDescription>
      <form
        className="form"
        noValidate
        onSubmit={(event) => {
          event.preventDefault();
          void onSubmit();
        }}
      >
        {attempt === undefined ? (
          <TextField
            label={t("topUp.amount")}
            value={amount}
            onChange={(event) => setAmount(event.target.value)}
            error={amountCheck?.ok === false ? amountCheck.error : undefined}
            autoFocus
            inputMode="numeric"
            description={paymentHint(amount, i18n)}
            autoComplete="off"
          />
        ) : (
          <p role="status" tabIndex={-1} ref={statusRef}>
            {topUpStatus(attempt, expired, i18n)}
          </p>
        )}
        {attempt === undefined && !active ? (
          <p className="muted" role="status">
            {t("balance.topUpNeedsSubscription")}
          </p>
        ) : null}
        {/* The status already explains a retry that was not sent or that the
            service had nothing to replay for. */}
        {shownError !== undefined &&
        !notSent(shownError) &&
        !replayNotAvailable(shownError) ? (
          <ErrorNotice error={shownError} />
        ) : null}
        {attempts
          .filter((item) => item !== attempt && unresolved(item))
          .map(({ request, submittedAt }) => (
            <Button
              key={request.idempotencyKey}
              type="button"
              variant={ButtonVariant.Secondary}
              onClick={() => onShow(request.idempotencyKey)}
            >
              {t("topUp.review", {
                amount: formatCredits(request.amountUsdMicros, i18n),
                time: new Intl.DateTimeFormat(lang, {
                  dateStyle: "medium",
                  timeStyle: "medium",
                }).format(submittedAt),
                reference: attemptReference(request.idempotencyKey),
              })}
            </Button>
          ))}
        <DialogActions>
          <DialogClose>
            {attempt !== undefined && queued(attempt)
              ? t("topUp.close")
              : t("common.cancel")}
          </DialogClose>
          {attempt !== undefined && active ? (
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              onClick={() => onShow()}
            >
              {t("topUp.additional")}
            </Button>
          ) : null}
          {showSubmit ? (
            <Button
              type="submit"
              variant={ButtonVariant.Primary}
              disabled={pending || !canSubmit}
            >
              {t(replay ? "topUp.retry" : "topUp.submit")}
            </Button>
          ) : null}
        </DialogActions>
      </form>
    </>
  );
}

function topUpStatus(
  attempt: TopUpAttempt,
  expired: boolean,
  i18n: ReturnType<typeof useI18n>,
): string {
  const { t } = i18n;
  switch (attempt.status) {
    case AttemptStatus.Queued:
      return t("topUp.queued");
    case AttemptStatus.RetryQueued:
      return expired ? t("topUp.expired") : t("topUp.queued");
    case AttemptStatus.Pending:
      return t("topUp.pending");
    case AttemptStatus.Unresolved:
      if (attempt.replayUnavailable) return t("topUp.replayUnavailable");
      if (expired) return t("topUp.expired");
      return t("topUp.unresolved");
    case AttemptStatus.Accepted:
      return t("topUp.accepted", {
        amount: formatCredits(attempt.request.amountUsdMicros, i18n),
      });
    case AttemptStatus.Rejected:
      return t("topUp.rejected");
  }
}
