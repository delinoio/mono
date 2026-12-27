// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createContextValues,
} from "@connectrpc/connect";
import { createConnectQueryKey, useTransport } from "@connectrpc/connect-query";
import {
  CreditService,
  TopUpReplayRejectionSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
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
import { useEffect, useRef, useState } from "react";
import {
  cancelPendingFirstRead,
  invalidateServices,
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
  formatUsd,
  paymentHint,
  toAmountInput,
  withAmountInputGuidance,
} from "../../money.ts";
import { uuidV7 } from "../../uuid.ts";

// The server's 24-hour window starts when it records the top-up. Start the
// client window earlier, at the first submission, and never extend it on retry.
// The window ends at the earlier of two limits: 24 hours on the wall clock and
// 24 hours on the monotonic clock. The monotonic limit keeps a backward wall
// clock adjustment from extending the window.
const REPLAY_WINDOW_MS = 24 * 60 * 60 * 1000;

enum AttemptStatus {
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
  /**
   * The page where the customer confirms the payment for the bank. Nothing is
   * charged before that, and the attempt stays unresolved. The link signs the
   * customer in to Polar for one hour; a retry returns a new one.
   */
  paymentUrl?: string;
  /** The service has no top-up to replay, so this attempt cannot be retried. */
  replayUnavailable?: boolean;
}

/** Milliseconds until the retry window ends; zero or less once it has ended. */
function replayTimeRemaining(attempt: TopUpAttempt): number {
  return Math.min(
    attempt.submittedAt + REPLAY_WINDOW_MS - Date.now(),
    attempt.monotonicStart + REPLAY_WINDOW_MS - performance.now(),
  );
}

function unresolved(attempt: TopUpAttempt): boolean {
  return (
    attempt.status === AttemptStatus.Pending ||
    attempt.status === AttemptStatus.Unresolved
  );
}

function isDefinitiveFailure(error: unknown, replay: boolean): boolean {
  if (!(error instanceof ConnectError)) return false;
  if (error.code === Code.FailedPrecondition) return true;
  // These codes can reject a first request before it reaches Polar. If a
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

/** Retains submitted attempts for this billing overview, across dialog openings. */
export function TopUpActions({
  canPay,
  active,
  subscriptionLoaded,
  onAccepted,
}: {
  canPay: boolean;
  active: boolean;
  subscriptionLoaded: boolean;
  /**
   * Called once for each accepted charge, for a first submission and for a
   * retry, with the billing account that paid. A rejected or unresolved
   * attempt never calls it.
   */
  onAccepted?: (billingAccountId: string) => void;
}) {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const transport = useTransport();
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
  });
  const [attempts, setAttempts] = useState<TopUpAttempt[]>([]);
  const [dialog, setDialog] = useState<{
    opening: number;
    attemptKey?: string;
  }>();
  const opening = useRef(0);
  const recoverable = attempts.find(unresolved);
  if (!canPay && dialog !== undefined) setDialog(undefined);

  const show = (attemptKey?: string) => {
    setAttempts((current) => current.filter(unresolved));
    setDialog({ opening: ++opening.current, attemptKey });
  };
  const close = () => setDialog(undefined);

  const send = async (attempt: TopUpAttempt, replay: boolean) => {
    const key = attempt.request.idempotencyKey;
    setAttempts((current) =>
      replay
        ? current.map((item) =>
            item.request.idempotencyKey === key
              ? {
                  ...item,
                  status: AttemptStatus.Pending,
                  paymentUrl: undefined,
                }
              : item,
          )
        : [...current, attempt],
    );
    const finish = (
      status: AttemptStatus,
      paymentUrl?: string,
      replayUnavailable?: boolean,
    ) =>
      setAttempts((current) =>
        current.map((item) =>
          item.request.idempotencyKey === key
            ? { ...item, status, paymentUrl, replayUnavailable }
            : item,
        ),
      );
    let paymentUrl: string;
    try {
      ({ paymentUrl } = await topUp.mutateAsync({ attempt, replay }));
    } catch (error) {
      finish(
        isDefinitiveFailure(error, replay)
          ? AttemptStatus.Rejected
          : AttemptStatus.Unresolved,
        undefined,
        replayNotAvailable(error),
      );
      throw error;
    }
    if (paymentUrl !== "") {
      finish(AttemptStatus.Unresolved, paymentUrl);
      return false;
    }
    finish(AttemptStatus.Accepted);
    onAccepted?.(attempt.request.billingAccountId);
    // Invalidation reuses an in-flight first balance read, and its response
    // can predate this payment. Cancel that read for the paying account first
    // so the invalidation starts a new request. Other accounts are unaffected.
    const cancellation = cancelPendingFirstRead(queryClient, {
      queryKey: createConnectQueryKey({
        schema: CreditService.method.getBalance,
        transport,
        input: { billingAccountId: attempt.request.billingAccountId },
        cardinality: "finite",
      }),
      exact: true,
    });
    void (cancellation
      ? cancellation.then(() => invalidateServices(queryClient, CreditService))
      : invalidateServices(queryClient, CreditService));
    return true;
  };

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
              onShow={show}
              onClose={close}
              onSend={send}
              onConfirming={onAccepted}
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
  onShow,
  onClose,
  onSend,
  onConfirming,
}: {
  initialAttemptKey?: string;
  attempts: TopUpAttempt[];
  active: boolean;
  onShow: (attemptKey?: string) => void;
  onClose: () => void;
  /** Resolves to false when the customer must confirm the payment first. */
  onSend: (attempt: TopUpAttempt, replay: boolean) => Promise<boolean>;
  /** The customer opened the page that confirms the payment. */
  onConfirming?: (billingAccountId: string) => void;
}) {
  const i18n = useI18n();
  const { lang, t } = i18n;
  const currentI18n = useCurrentI18n(i18n);
  const { billingAccountId } = useBillingAccount();
  const [amount, setAmount] = useState(toAmountInput(TOP_UP_MIN_USD_MICROS));
  // The rejected input, not the message text, so that the dialog translates the
  // error with the current catalog.
  const [invalidAmount, setInvalidAmount] = useState<string>();
  const amountCheck =
    invalidAmount === undefined
      ? undefined
      : checkTopUpAmount(invalidAmount, i18n);
  const [attemptKey, setAttemptKey] = useState(initialAttemptKey);
  const { pending, error, submit } = useDialogSubmission(true);
  const attempt = attempts.find(
    (item) => item.request.idempotencyKey === attemptKey,
  );
  const [expired, setExpired] = useState(
    () => attempt !== undefined && replayTimeRemaining(attempt) <= 0,
  );
  const waitingForOutcome = attempt !== undefined && unresolved(attempt);
  // The effect reads the attempt through a ref so that a status change does
  // not restart the timer; only a different attempt does.
  const timedAttempt = useRef(attempt);
  timedAttempt.current = attempt;
  const attemptKeyInUse = attempt?.request.idempotencyKey;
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
    (waitingForOutcome &&
      (!retryClosed || attempt.status === AttemptStatus.Pending));
  const send = (next: TopUpAttempt) =>
    submit(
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
      (accepted) => {
        if (!accepted) return;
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

  const onSubmit = () => {
    if (pending || !canSubmit) return;
    if (attempt !== undefined) {
      if (replayTimeRemaining(attempt) <= 0) {
        setExpired(true);
        return;
      }
      return send(attempt);
    }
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
          <p role="status">{topUpStatus(attempt, expired, i18n)}</p>
        )}
        {/* The status already explains a retry that was not sent or that the
            service had nothing to replay for. */}
        {error !== undefined &&
        !notSent(error) &&
        !replayNotAvailable(error) ? (
          <ErrorNotice error={error} />
        ) : null}
        {attempt !== undefined
          ? attempts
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
                  })}
                </Button>
              ))
          : null}
        <DialogActions>
          <DialogClose>{t("common.cancel")}</DialogClose>
          {attempt !== undefined && active ? (
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              onClick={() => onShow()}
            >
              {t("topUp.additional")}
            </Button>
          ) : null}
          {attempt?.paymentUrl !== undefined && !expired ? (
            // Polar shows its own pages after the payment, so keep this one.
            <a
              className="dui-button"
              data-variant={ButtonVariant.Primary}
              data-size={ButtonSize.Medium}
              href={attempt.paymentUrl}
              target="_blank"
              rel="noopener noreferrer"
              onClick={() => onConfirming?.(attempt.request.billingAccountId)}
            >
              {t("topUp.confirmPayment")}
            </a>
          ) : null}
          {showSubmit ? (
            <Button
              type="submit"
              variant={
                attempt?.paymentUrl === undefined
                  ? ButtonVariant.Primary
                  : ButtonVariant.Secondary
              }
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
  const { lang, t } = i18n;
  switch (attempt.status) {
    case AttemptStatus.Pending:
      return t("topUp.pending");
    case AttemptStatus.Unresolved:
      if (attempt.replayUnavailable) return t("topUp.replayUnavailable");
      if (expired) return t("topUp.expired");
      if (attempt.paymentUrl === undefined) return t("topUp.unresolved");
      return t("topUp.confirmationNeeded", {
        amount: formatUsd(attempt.request.amountUsdMicros, lang),
      });
    case AttemptStatus.Accepted:
      return t("topUp.accepted", {
        amount: formatCredits(attempt.request.amountUsdMicros, i18n),
      });
    case AttemptStatus.Rejected:
      return t("topUp.rejected");
  }
}
