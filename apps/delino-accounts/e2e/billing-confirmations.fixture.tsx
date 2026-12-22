// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  type Subscription,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { createRoot } from "react-dom/client";
import { createQueryClient, invalidateServices } from "../src/api.ts";
import { Accounts } from "../src/App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "../src/auth.tsx";
import { ACCOUNTS_CONFIG } from "../src/build-config.ts";
import { PaddleEnvironment } from "../src/config.ts";
import { createPaddleCheckout } from "../src/paddle.tsx";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  ADMIN,
  createFakeApi,
  OWNER,
  VIEWER,
} from "../src/testing/fake-api.ts";
import { deferNextCall } from "../src/testing/form-submit-deferral.ts";

const api = createFakeApi();
const queryClient = createQueryClient();
const accountQueryKey = createConnectQueryKey({
  schema: BillingAccountService.method.getBillingAccount,
  input: { billingAccountId: ACCOUNT_ID },
  cardinality: "finite",
});
const subscriptionQueryKey = createConnectQueryKey({
  schema: CreditService.method.getSubscription,
  input: { billingAccountId: ACCOUNT_ID },
  cardinality: "finite",
});
queryClient.setQueryDefaults(accountQueryKey, { retry: false });
queryClient.setQueryDefaults(subscriptionQueryKey, { retry: false });
const params = new URLSearchParams(window.location.search);
api.userId = params.has("owner")
  ? OWNER
  : params.has("viewer")
    ? VIEWER
    : ADMIN;
if (params.has("two-accounts")) addBillingAccounts(api, 1);
if (params.has("matching-members") || params.has("long-member-name")) {
  const members = api.accounts.get(ACCOUNT_ID)!.members;
  if (params.has("matching-members")) {
    for (const member of members) {
      if (member.userId === OWNER) continue;
      member.displayName = "Alex Taylor";
      member.role = BillingAccountRole.VIEWER;
    }
    members.push({
      billingAccountId: ACCOUNT_ID,
      userId: "unique-member",
      displayName: "Sam Rivera",
      role: BillingAccountRole.VIEWER,
    });
  } else {
    members.find((member) => member.userId === VIEWER)!.displayName =
      "LongMemberName".repeat(24);
  }
}

// The retry window is 24 hours long, so the fixture owns both clocks. Offsets
// let a test move the wall clock and the monotonic clock independently,
// including a backward wall-clock step. `freezeClocks()` stops both clocks from
// running, so a test can place the retry window's end at an exact millisecond:
// real elapsed time would otherwise make the remaining time skip past zero.
const DAY_MS = 24 * 60 * 60 * 1000;
let wallOffset = 0;
let monotonicOffset = 0;
let frozenWall: number | undefined;
let frozenMonotonic: number | undefined;
const realNow = Date.now.bind(Date);
const realPerformanceNow = performance.now.bind(performance);
Date.now = () => (frozenWall ?? realNow()) + wallOffset;
performance.now = () =>
  (frozenMonotonic ?? realPerformanceNow()) + monotonicOffset;

// Timers longer than one hour are the retry-expiry timers. Capture them so a
// test can check their delays, hold their callbacks and run them at a chosen
// moment, which may be earlier than the delay. The real timer is never started
// because it could not fire within the test.
const expiryTimers = new Map<number, { delay: number; run: () => void }>();
let nextExpiryTimer = 1_000_000_000;
const realSetTimeout = window.setTimeout.bind(window);
const realClearTimeout = window.clearTimeout.bind(window);
window.setTimeout = ((
  handler: TimerHandler,
  delay?: number,
  ...args: unknown[]
) => {
  if (
    typeof handler === "function" &&
    delay !== undefined &&
    delay > 60 * 60 * 1000
  ) {
    const id = nextExpiryTimer++;
    expiryTimers.set(id, { delay, run: () => handler(...args) });
    return id;
  }
  return realSetTimeout(handler, delay, ...args);
}) as typeof window.setTimeout;
window.clearTimeout = ((id?: number) => {
  if (id !== undefined && expiryTimers.delete(id)) return;
  realClearTimeout(id);
}) as typeof window.clearTimeout;

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

const holdStage = params.get("checkout");
const checkout =
  holdStage === null
    ? undefined
    : createPaddleCheckout({
        clientToken: "test_fixture",
        environment: PaddleEnvironment.Sandbox,
      });
const openedTransactions: string[] = [];
const openedLocales: (string | null)[] = [];
// Holds every GetBalance read that starts after `holdBalanceReads()`, so a
// test can observe checkout opening while a post-start credit read is pending.
let balanceHold: ReturnType<typeof deferred<void>> | undefined;
let balanceReadStarted = deferred<void>();
// Set when a held read has resolved `balanceReadStarted`, so that only a used
// signal is replaced and no earlier waiter is left behind.
let balanceReadHeld = false;
// With `?first-balance=held`, the first GetBalance computes its response and
// then waits, like a slow read that started before a payment.
let holdFirstBalance = params.get("first-balance") === "held";
const firstBalanceStarted = deferred<void>();
const firstBalanceRelease = deferred<void>();
// Resolves once the held first read has returned to its caller, recording
// whether the caller had already aborted it by then.
const firstBalanceSettled = deferred<boolean>();
const responseReady = deferred<void>();
const releaseResponse = deferred<void>();
let scriptReady = deferred<HTMLScriptElement>();
let holdFirstStart = holdStage === "response";
let paddleInitializations = 0;
let paddleEvent:
  | ((event: {
      name: string;
      data?: { transaction_id: string };
      detail?: string;
    }) => void)
  | undefined;

function failCheckout() {
  paddleEvent?.({
    name: "checkout.error",
    detail: "Fixture Paddle error details",
  });
}
const transport: Transport = {
  ...api.transport,
  async unary(method, ...args) {
    if (
      method.parent.typeName === CreditService.typeName &&
      method.name === "GetBalance" &&
      balanceHold !== undefined
    ) {
      balanceReadHeld = true;
      balanceReadStarted.resolve();
      await balanceHold.promise;
    }
    const response = api.transport.unary(method, ...args);
    if (
      method.parent.typeName === CreditService.typeName &&
      method.name === "GetBalance" &&
      holdFirstBalance
    ) {
      holdFirstBalance = false;
      const read = await response;
      firstBalanceStarted.resolve();
      await firstBalanceRelease.promise;
      // The signal is the first call argument; read it before returning so the
      // test can tell a cancelled stale read from one that was still wanted.
      firstBalanceSettled.resolve(args[0]?.aborted === true);
      return read;
    }
    if (
      method.parent.typeName !== CreditService.typeName ||
      method.name !== "StartSubscription" ||
      !holdFirstStart
    ) {
      return response;
    }
    holdFirstStart = false;
    // A rejected start is held too, so `waitForStartResponse` always settles.
    // The caller receives the response or the error after the release.
    try {
      return await response;
    } finally {
      responseReady.resolve();
      await releaseResponse.promise;
    }
  },
};
if (checkout !== undefined) {
  api.accounts.get(ACCOUNT_ID)!.subscription = {
    status: params.has("pending")
      ? SubscriptionStatus.PENDING
      : SubscriptionStatus.NONE,
    cancelAtPeriodEnd: false,
  };
  if (params.has("second-account")) {
    addBillingAccounts(api, 1);
    for (const [id, account] of api.accounts) {
      if (id !== ACCOUNT_ID)
        account.subscription.status = SubscriptionStatus.NONE;
    }
  }
}
if (checkout !== undefined && holdStage !== "network") {
  const appendChild = document.head.appendChild.bind(document.head);
  document.head.appendChild = function <T extends Node>(node: T): T {
    if (
      node instanceof HTMLScriptElement &&
      node.src === "https://cdn.paddle.com/paddle/v2/paddle.js"
    ) {
      scriptReady.resolve(node);
      return node;
    }
    return appendChild(node);
  };
}

const initialLanguage = await loadInitialLanguage();
const root = createRoot(document.getElementById("root")!);
function render(userId: string | undefined) {
  root.render(
    <I18nProvider initial={initialLanguage}>
      <AuthContextProvider
        value={{ ...NOT_CONFIGURED, isAuthenticated: true, userId }}
      >
        <Accounts
          config={ACCOUNTS_CONFIG}
          transport={transport}
          queryClient={queryClient}
          checkout={checkout}
        />
      </AuthContextProvider>
    </I18nProvider>,
  );
}

let resume: ReturnType<typeof deferNextCall> | undefined;
let roleUpdate: ReturnType<typeof deferNextCall>;
let memberRead: ReturnType<typeof deferNextCall>;
const topUps: ReturnType<typeof deferNextCall>[] = [];
function installPaddle(
  firstLaunch: "loaded" | "deferred" | "error" = "loaded",
) {
  Object.assign(window, {
    PaddleBillingV1: {
      Environment: { set() {} },
      Initialize(options: { eventCallback: typeof paddleEvent }) {
        paddleInitializations++;
        paddleEvent = options.eventCallback;
      },
      Checkout: {
        open({
          transactionId,
          settings,
        }: {
          transactionId: string;
          settings?: { locale?: string };
        }) {
          openedTransactions.push(transactionId);
          openedLocales.push(settings?.locale ?? null);
          const outcome =
            openedTransactions.length === 1 ? firstLaunch : "loaded";
          if (outcome === "error") failCheckout();
          if (outcome === "loaded") {
            paddleEvent?.({
              name: "checkout.loaded",
              data: { transaction_id: transactionId },
            });
          }
        },
      },
    },
  });
}

const fixture = {
  waitForStartResponse() {
    return responseReady.promise;
  },
  releaseStartResponse() {
    releaseResponse.resolve();
  },
  /**
   * Holds reads until `releaseBalanceReads()`. A call while a hold is active
   * changes nothing, so held reads and their waiters keep their handles.
   */
  holdBalanceReads() {
    if (balanceHold !== undefined) return;
    balanceHold = deferred<void>();
    if (balanceReadHeld) {
      balanceReadHeld = false;
      balanceReadStarted = deferred<void>();
    }
  },
  async waitForHeldBalanceRead() {
    await balanceReadStarted.promise;
  },
  releaseBalanceReads() {
    balanceHold?.resolve();
    balanceHold = undefined;
  },
  waitForFirstBalanceRead() {
    return firstBalanceStarted.promise;
  },
  releaseFirstBalanceRead() {
    firstBalanceRelease.resolve();
  },
  /**
   * Resolves after the released first read has returned and the page has
   * rendered two frames, so a stale response that the client admitted would
   * already be on screen. The value tells whether the client had aborted it.
   */
  async waitForFirstBalanceSettled() {
    const aborted = await firstBalanceSettled.promise;
    await new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
    );
    return aborted;
  },
  /** The server credits the payment, as the verified webhook does. */
  creditPayment() {
    api.accounts.get(ACCOUNT_ID)!.balance += 10_000_000n;
    return null;
  },
  async waitForPaddleScript() {
    await scriptReady.promise;
  },
  installPaddle,
  async loadPaddle(firstLaunch?: Parameters<typeof installPaddle>[0]) {
    const script = await scriptReady.promise;
    installPaddle(firstLaunch);
    script.dispatchEvent(new Event("load"));
  },
  async failPaddle() {
    const script = await scriptReady.promise;
    scriptReady = deferred<HTMLScriptElement>();
    script.dispatchEvent(new Event("error"));
  },
  failNextSubscriptionStart() {
    deferNextCall(api, "StartSubscription").fail(
      new ConnectError("down", Code.Unavailable),
    );
  },
  failCheckout,
  warnCheckout() {
    paddleEvent?.({ name: "checkout.warning" });
  },
  closeCheckout() {
    paddleEvent?.({ name: "checkout.closed" });
  },
  completeCheckout() {
    paddleEvent?.({ name: "checkout.completed" });
  },
  checkoutState() {
    return {
      openedTransactions,
      openedLocales,
      paddleInitializations,
      balanceReads: api.calls.filter(({ method }) => method === "GetBalance")
        .length,
    };
  },
  holdResume() {
    resume = deferNextCall(api, "ResumeSubscription");
  },
  releaseResume() {
    resume?.release();
    resume = undefined;
  },
  resolveCallerId() {
    render(api.userId);
  },
  setRoles(roles: Partial<Record<string, BillingAccountRole>>) {
    for (const member of api.accounts.get(ACCOUNT_ID)!.members) {
      const role = roles[member.userId];
      if (role !== undefined) member.role = role;
    }
    return invalidateServices(queryClient, BillingAccountService);
  },
  failAccountRefresh() {
    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("down", Code.Unavailable),
    );
    return queryClient.refetchQueries({ queryKey: accountQueryKey });
  },
  setSubscription(next: Pick<Subscription, "status" | "cancelAtPeriodEnd">) {
    Object.assign(api.accounts.get(ACCOUNT_ID)!.subscription, next);
    return queryClient.refetchQueries({ queryKey: subscriptionQueryKey });
  },
  failSubscriptionRefresh() {
    api.failNext.set(
      "GetSubscription",
      new ConnectError("down", Code.Unavailable),
    );
    return queryClient.refetchQueries({ queryKey: subscriptionQueryKey });
  },
  failNextTopUp() {
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("Paddle is unavailable", Code.Unavailable),
    );
  },
  holdTopUp() {
    topUps.push(deferNextCall(api, "CreateTopUp"));
    return topUps.length - 1;
  },
  settleTopUp(index: number, ambiguous = false) {
    if (ambiguous) {
      topUps[index]!.fail(
        new ConnectError("Paddle is unavailable", Code.Unavailable),
      );
    } else {
      topUps[index]!.release();
    }
    return null;
  },
  advanceTopUpClock() {
    return fixture.moveClocks({ wall: DAY_MS, monotonic: DAY_MS });
  },
  /**
   * Stops both clocks at their current readings. Only `moveClocks` moves them
   * afterwards. Call it before submitting so the submission time is the frozen
   * reading and the retry window ends at an exact offset from it.
   */
  freezeClocks() {
    frozenWall ??= realNow();
    // A whole number keeps the remaining time, and so the captured timer
    // delays, free of floating-point error.
    frozenMonotonic ??= Math.floor(realPerformanceNow());
    return null;
  },
  /** Shifts the wall clock and the monotonic clock independently, in ms. */
  moveClocks({ wall, monotonic }: { wall: number; monotonic: number }) {
    wallOffset += wall;
    monotonicOffset += monotonic;
    return null;
  },
  /** Runs the pending long timers that a mounted dialog scheduled to expire. */
  runExpiryTimers() {
    const due = [...expiryTimers];
    expiryTimers.clear();
    for (const [, { run }] of due) run();
    return due.length;
  },
  /** The delays, in ms, that the pending long timers were scheduled with. */
  expiryTimerDelays() {
    return Array.from(expiryTimers.values(), ({ delay }) => delay);
  },
  balanceReadCount() {
    return api.calls.filter(({ method }) => method === "GetBalance").length;
  },
  topUpRequests() {
    return api.calls
      .filter((call) => call.method === "CreateTopUp")
      .map(({ request }) => ({
        billingAccountId: String(request.billingAccountId),
        amount: String(request.amountUsdMicros),
        key: String(request.idempotencyKey),
      }));
  },
  holdRoleUpdate() {
    roleUpdate = deferNextCall(api, "UpdateMemberRole");
    return null;
  },
  settleRoleUpdate(fail = false) {
    if (fail)
      roleUpdate.fail(
        new ConnectError("Role update failed", Code.InvalidArgument),
      );
    else roleUpdate.release();
    return null;
  },
  holdMemberRead() {
    memberRead = deferNextCall(api, "ListMembers");
    return null;
  },
  releaseMemberRead() {
    memberRead.release();
    return null;
  },
  memberReadCount() {
    return api.calls.filter(({ method }) => method === "ListMembers").length;
  },
  memberRoleRequests() {
    return api.calls
      .filter(({ method }) => method === "UpdateMemberRole")
      .map(({ request }) => ({
        billingAccountId: String(request.billingAccountId),
        userId: String(request.userId),
        role: Number(request.role),
      }));
  },
  actionRequests(method: string) {
    return api.calls
      .filter((call) => call.method === method)
      .map(({ request }) => ({
        billingAccountId: String(request.billingAccountId),
        userId: request.userId === undefined ? null : String(request.userId),
      }));
  },
};

declare global {
  interface Window {
    billingConfirmations: typeof fixture;
  }
}

window.billingConfirmations = fixture;
window.history.replaceState(null, "", `/billing/${ACCOUNT_ID}`);
render(params.has("defer-identity") ? undefined : api.userId);
