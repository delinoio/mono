// SPDX-License-Identifier: Apache-2.0
/**
 * An in-memory fake of the accounts-api user services for component tests.
 * It serves BillingAccountService, CreditService and BillingUsageService
 * through a Connect router transport, so pages run against real Connect
 * clients without a backend. It enforces the role table roughly like the
 * server so that tests can also check server-side errors.
 */
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  type Timestamp,
  TimestampSchema,
  timestampFromDate,
  timestampFromMs,
} from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import {
  AccountAppearance,
  type AccountDataExport,
  AccountDataExportStatus,
  type AccountPreferences,
  type AccountProfile,
  AccountService,
} from "@delino/accounts-protos/v1/account_pb";
import {
  type BillingAccountInvitation,
  type BillingAccountMember,
  BillingAccountRole,
  BillingAccountService,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  type AutoTopUpSettings,
  type CreditGrant,
  CreditService,
  type GetSubscriptionResponseSchema,
  type Invoice,
  type LedgerEntry,
  LedgerEntryKind,
  SubscriptionStatus,
  TopUpReplayRejectionReason,
  TopUpReplayRejectionSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingStatus,
  BillingStatusReason,
  BillingUsageService,
  type LinkedOrganization,
  Meter,
  OrganizationBillingStatusSchema,
  ProductBillingAction,
  ServiceId,
  type UsageSummaryRow,
} from "@delino/accounts-protos/v1/usage_pb";
import { type UtcMonth, utcMonthOf } from "../format.ts";
import { DELETION_DEBT_LIMIT_MICROS } from "../money.ts";
import { awaitDeferredCall, deliverReply } from "./form-submit-deferral.ts";

type Init<T> = Omit<T, "$typeName" | "$unknown">;

export const OWNER = "user-owner";
export const ADMIN = "user-admin";
export const VIEWER = "user-viewer";
export const OUTSIDER = "user-outsider";

/** The address of the seeded pending invitation, which `OUTSIDER` owns. */
export const OUTSIDER_EMAIL = "pending@example.com";

/** Folds ASCII letters only, like the server's invitation address match. */
const emailKey = (email: string) =>
  email.replace(/[A-Z]/g, (c) => c.toLowerCase());

export const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
export const INVITATION_TOKEN = "bai_valid-token";
const INVITATION_ID = "0193a1b2-0000-7000-8000-0000000000a1";
const MAX_INT64 = 9_223_372_036_854_775_807n;

const T0 = new Date("2026-11-01T00:00:00Z");
const ts = (date: Date = T0) => timestampFromDate(date);
const INVITATION_LIFETIME_MS = 7 * 24 * 60 * 60 * 1000;

function isPendingInvitation(
  { state, expireTime }: Init<BillingAccountInvitation>,
  now: Timestamp,
): boolean {
  return (
    state === InvitationState.PENDING &&
    expireTime !== undefined &&
    (expireTime.seconds > now.seconds ||
      (expireTime.seconds === now.seconds && expireTime.nanos > now.nanos))
  );
}

export interface FakeAccount {
  id: string;
  name: string;
  /**
   * The stored creation time, returned as `create_time`. `ListBillingAccounts`
   * orders by it and then by account ID, like the server. Every seeded
   * account defaults to the seed time.
   */
  createTime: Timestamp;
  deleted: boolean;
  members: Init<BillingAccountMember>[];
  invitations: Init<BillingAccountInvitation>[];
  balance: bigint;
  grants: Init<CreditGrant>[];
  ledger: Init<LedgerEntry>[];
  subscription: {
    status: SubscriptionStatus;
    cancelAtPeriodEnd: boolean;
    periodEnd?: Date;
  };
  autoTopUp: Init<AutoTopUpSettings>;
  alertThreshold: bigint;
  linked: Init<LinkedOrganization>[];
  usage: Init<UsageSummaryRow>[];
  invoices: Init<Invoice>[];
}

/** A recorded request, for assertions. */
export interface Call {
  method: string;
  request: Record<string, unknown>;
}

/** A malformed but successful `CreateBillingAccount` response. */
export enum CreateResponseFault {
  /** The response carries no account. */
  NoAccount = "no-account",
  /** The response carries an account whose ID is empty. */
  EmptyAccountId = "empty-account-id",
  /** The response carries an account whose ID contains only white space. */
  WhitespaceAccountId = "whitespace-account-id",
}

export interface FakeApi {
  /**
   * Makes the next `CreateBillingAccount` call create the account but answer
   * with a malformed response, once. The fault binds to the call that arrives
   * next, even when a deferral holds that call while a later call completes.
   */
  nextCreateResponseFault?: CreateResponseFault;
  /**
   * Makes the next accepted `CreateInvitation` call save the pending
   * invitation and then fail with this error, once, like an invitation email
   * whose send the server could not confirm.
   */
  nextInvitationFault?: ConnectError;
  /** The signed-in user; change it to switch roles. */
  userId: string;
  /**
   * The users who own a team organization. Account deletion is refused for
   * them, and their deletion status names no team.
   */
  teamOwnerIds: Set<string>;
  /**
   * Whether the signed-in user still has a linked personal organization for
   * billing. Account deletion is refused while it is linked.
   */
  personalBillingLinked: boolean;
  /**
   * The primary email address of each fixture user. `AcceptInvitation`
   * compares the signed-in user's address with the invitation address; a user
   * without an entry has no address and never matches.
   */
  userEmails: Map<string, string>;
  accounts: Map<string, FakeAccount>;
  /**
   * Adds a pending invitation row addressed to `email` and returns its ID.
   * Only a signed-in user with that address (ASCII case-insensitive) can
   * accept it.
   */
  addInvitationToken(
    token: string,
    accountId: string,
    role: BillingAccountRole,
    email: string,
  ): string;
  calls: Call[];
  /** Fails the next call of a method with the given error once. */
  failNext: Map<string, ConnectError>;
  /**
   * Fails the next call of a method that carries a `page_token` (a
   * continuation page, never the first page) with the given error once.
   */
  failContinuation: Map<string, ConnectError>;
  /**
   * Makes the next `GetAutoTopUpSettings` or `GetAlertSettings` call of each
   * listed method answer without its settings record once, like an
   * incomplete read.
   */
  omitNextSettings: Set<string>;
  /** Omit the next reply's record. Updates still commit the submitted values. */
  omitNextAccountRecords: Set<
    "GetProfile" | "GetPreferences" | "UpdateProfile" | "UpdatePreferences"
  >;
  /**
   * Replaces the `next_page_token` of a `ListBillingAccounts` response, so
   * that a test can serve a chain whose tokens repeat. It receives the token
   * of the request and the token that the fake would return.
   */
  billingAccountsNextToken:
    ((requestToken: string, token: string) => string) | undefined;
  /**
   * Replaces the `next_page_token` of a `ListUsageSummary`,
   * `ListLedgerEntries` or `ListInvoices` response, like
   * `billingAccountsNextToken`, so that a test can serve a chain of the
   * show-more lists whose tokens repeat.
   */
  listNextToken: Map<
    "ListUsageSummary" | "ListLedgerEntries" | "ListInvoices",
    (requestToken: string, token: string) => string
  >;
  /**
   * Holds every call of a method until the promise settles, so that a test
   * can observe what the page does while a request is still in flight. Only
   * `DeleteAccount`, `GetBillingAccount`, `GetInvoiceUrl`, `ListBillingAccounts`,
   * `ListLedgerEntries`, `ListInvoices` and `ListUsageSummary` honor a gate. `AcceptInvitation` honors a gate
   * per invitation token, under the key `AcceptInvitation:<token>`, so that a
   * test can hold the request of one link while another link goes through.
   */
  gates: Map<string, Promise<unknown>>;
  /**
   * The fake API server's current time in milliseconds since the epoch. It
   * defaults to the seed time, so fixtures stay deterministic; a test that
   * advances the clock through invitations overrides it, for example with
   * `() => Date.now()` under fake timers.
   */
  now: () => number;
  accountProfile: Init<AccountProfile>;
  accountPreferences: Init<AccountPreferences>;
  accountLatestExport: Init<AccountDataExport> | undefined;
  accountDeleted: boolean;
  transport: ReturnType<typeof createRouterTransport>;
}

function seedAccount(): FakeAccount {
  return {
    id: ACCOUNT_ID,
    name: "Acme Robotics",
    createTime: ts(),
    deleted: false,
    members: [
      {
        billingAccountId: ACCOUNT_ID,
        userId: OWNER,
        role: BillingAccountRole.OWNER,
        displayName: "Olivia Owner",
        createTime: ts(),
      },
      {
        billingAccountId: ACCOUNT_ID,
        userId: ADMIN,
        role: BillingAccountRole.ADMIN,
        displayName: "Adam Admin",
        createTime: ts(),
      },
      {
        billingAccountId: ACCOUNT_ID,
        userId: VIEWER,
        role: BillingAccountRole.VIEWER,
        displayName: "Vera Viewer",
        createTime: ts(),
      },
    ],
    invitations: [
      {
        invitationId: INVITATION_ID,
        billingAccountId: ACCOUNT_ID,
        email: OUTSIDER_EMAIL,
        role: BillingAccountRole.VIEWER,
        state: InvitationState.PENDING,
        inviterUserId: OWNER,
        createTime: ts(),
        expireTime: timestampFromMs(T0.getTime() + INVITATION_LIFETIME_MS),
      },
    ],
    balance: 12_345_678n,
    grants: [
      {
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000g1",
        source: LedgerEntryKind.SUBSCRIPTION_CREDIT,
        originalUsdMicros: 10_000_000n,
        remainingUsdMicros: 2_345_678n,
        paddleTransactionId: "txn_sub1",
        createTime: ts(),
        expireTime: ts(new Date("2027-11-01T00:00:00Z")),
      },
      {
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000g2",
        source: LedgerEntryKind.MANUAL_TOP_UP,
        originalUsdMicros: 25_000_000n,
        remainingUsdMicros: 10_000_000n,
        paddleTransactionId: "txn_top1",
        createTime: ts(),
        expireTime: ts(new Date("2027-11-02T00:00:00Z")),
      },
    ],
    ledger: [
      {
        ledgerEntryId: "0193a1b2-0000-7000-8000-0000000000l2",
        billingAccountId: ACCOUNT_ID,
        kind: LedgerEntryKind.USAGE,
        amountUsdMicros: -123n,
        balanceAfterUsdMicros: 12_345_678n,
        createTime: ts(new Date("2026-11-03T00:00:00Z")),
        paddleTransactionId: "",
        creditGrantId: "",
        service: "ownsand",
        organizationId: "org-1",
        meter: "ownsand.relay_egress",
        windowStart: ts(new Date("2026-11-03T00:00:00Z")),
        quantity: 1_048_576n,
      },
      {
        ledgerEntryId: "0193a1b2-0000-7000-8000-0000000000l1",
        billingAccountId: ACCOUNT_ID,
        kind: LedgerEntryKind.SUBSCRIPTION_CREDIT,
        amountUsdMicros: 10_000_000n,
        balanceAfterUsdMicros: 12_345_801n,
        createTime: ts(),
        paddleTransactionId: "txn_sub1",
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000g1",
        service: "",
        organizationId: "",
        meter: "",
        quantity: 0n,
      },
    ],
    subscription: {
      status: SubscriptionStatus.ACTIVE,
      cancelAtPeriodEnd: false,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
    },
    autoTopUp: {
      enabled: false,
      thresholdUsdMicros: 0n,
      amountUsdMicros: 0n,
      monthlyCapUsdMicros: 0n,
      consecutiveFailures: 0,
      monthToDateUsdMicros: 0n,
    },
    alertThreshold: 10_000_000n,
    linked: [
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-1",
        organizationName: "Acme sandboxes",
        organizationSlug: "",
        linkTime: ts(),
        status: create(OrganizationBillingStatusSchema, {
          service: ServiceId.OWNSAND,
          organizationId: "org-1",
          billingAccountId: ACCOUNT_ID,
          status: BillingStatus.ALLOWED,
          reason: BillingStatusReason.NONE,
          sequence: 1n,
        }),
      },
    ],
    usage: [
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-1",
        meter: Meter.OWNSAND_RELAY_EGRESS,
        quantity: 1_048_576n,
        amountUsdMicros: 4_567n,
      },
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-1",
        meter: Meter.OWNSAND_CLASS_A_RPC,
        quantity: 12_000n,
        amountUsdMicros: 1_250_000n,
      },
    ],
    invoices: [
      {
        paddleTransactionId: "txn_top1",
        kind: LedgerEntryKind.MANUAL_TOP_UP,
        amountUsdMicros: 25_000_000n,
        createTime: ts(),
      },
    ],
  };
}

/**
 * The transaction ID that `StartSubscription` returns for the account. Each
 * account gets its own stable ID, so that a test can tell whether checkout
 * opened the transaction of the selected account or of another account. The
 * transaction suffix has the same length as a Paddle ID.
 */
function checkoutTransactionId(accountId: string): string {
  return `txn_${accountId.replaceAll("-", "").slice(-26)}`;
}

/** The hosted checkout page of `accountId`, which `StartSubscription` returns. */
export function checkoutUrl(accountId: string): string {
  return `https://accounts.delino.io/checkout?_ptxn=${checkoutTransactionId(accountId)}&account=${accountId}`;
}

/** The RPCs whose page tokens are opaque `(create_time, ID)` tuple cursors. */
enum TupleCursorMethod {
  ListBillingAccounts = "ListBillingAccounts",
  ListInvitations = "ListInvitations",
  ListLedgerEntries = "ListLedgerEntries",
  ListMembers = "ListMembers",
  ListInvoices = "ListInvoices",
  ListLinkedOrganizations = "ListLinkedOrganizations",
}

/** The sort key of a row that a tuple cursor lists. */
interface TupleKey {
  createTime: Timestamp | undefined;
  id: string;
}

/**
 * Orders times like the server's descending `create_time` listing: the later
 * second, then the later nanosecond comes first. A row without a time comes
 * last. A negative result means `left` is listed before `right`.
 */
function compareTimesNewestFirst(
  left: Timestamp | undefined,
  right: Timestamp | undefined,
): number {
  if (left === undefined && right !== undefined) return 1;
  if (left !== undefined && right === undefined) return -1;
  if (left !== undefined && right !== undefined) {
    if (left.seconds !== right.seconds) {
      return left.seconds > right.seconds ? -1 : 1;
    }
    if (left.nanos !== right.nanos) return right.nanos - left.nanos;
  }
  return 0;
}

/** Compares IDs in ascending order: a negative result lists `left` first. */
function compareIdsAscending(left: string, right: string): number {
  if (left === right) return 0;
  return left < right ? -1 : 1;
}

/**
 * Orders keys like the server's descending `(create_time, ID)` listing: the
 * later second, then the later nanosecond, then the greater ID comes first.
 * A row without a time comes last. A negative result means `left` is listed
 * before `right`.
 */
function compareTupleKeys(left: TupleKey, right: TupleKey): number {
  return (
    compareTimesNewestFirst(left.createTime, right.createTime) ||
    compareIdsAscending(right.id, left.id)
  );
}

/**
 * The order of each tuple cursor list. `ListBillingAccounts`, `ListMembers`
 * and `ListLinkedOrganizations` are oldest first by `(time, ID)`.
 * `ListInvitations` and `ListLedgerEntries` are newest first.
 *
 * `ListInvoices` is newest first too, but breaks a tie in time by ascending
 * transaction ID. The server breaks it by descending invoice ID, which a
 * fixture invoice does not carry: its Paddle transaction ID is the only
 * stable identity, and the ascending order keeps numbered fixtures such as
 * `txn_inv0001` and `txn_inv0002` listed in the order that they were added.
 */
const tupleOrders: Record<
  TupleCursorMethod,
  (left: TupleKey, right: TupleKey) => number
> = {
  [TupleCursorMethod.ListBillingAccounts]: (left, right) =>
    compareTupleKeys(right, left),
  [TupleCursorMethod.ListInvitations]: compareTupleKeys,
  [TupleCursorMethod.ListLedgerEntries]: compareTupleKeys,
  [TupleCursorMethod.ListMembers]: (left, right) =>
    compareTupleKeys(right, left),
  [TupleCursorMethod.ListInvoices]: (left, right) =>
    compareTimesNewestFirst(left.createTime, right.createTime) ||
    compareIdsAscending(left.id, right.id),
  [TupleCursorMethod.ListLinkedOrganizations]: (left, right) =>
    compareTupleKeys(right, left),
};

/** The tuple key of a member: join time and user ID. */
const memberKey = ({
  createTime,
  userId,
}: Init<BillingAccountMember>): TupleKey => ({ createTime, id: userId });

/** The tuple key of an invoice: creation time and Paddle transaction ID. */
const invoiceKey = ({
  createTime,
  paddleTransactionId,
}: Init<Invoice>): TupleKey => ({ createTime, id: paddleTransactionId ?? "" });

/**
 * The tuple key of a link: link time and the service with the organization
 * ID, which identify a link within one billing account.
 */
const linkedOrganizationKey = ({
  linkTime,
  service,
  organizationId,
}: Init<LinkedOrganization>): TupleKey => ({
  createTime: linkTime,
  id: `${service ?? ServiceId.UNSPECIFIED}:${organizationId ?? ""}`,
});

/**
 * The decoded content of a tuple cursor, bound to its RPC and scope: the
 * caller's user ID for `ListBillingAccounts`, else the billing account ID.
 */
interface TupleCursor {
  method: TupleCursorMethod;
  scope: string;
  /** Decimal Unix seconds, or `null` for a row without a time. */
  seconds: string | null;
  nanos: number;
  id: string;
}

const invalidPageToken = () =>
  new ConnectError("invalid page token", Code.InvalidArgument);

const utf8Decoder = new TextDecoder("utf-8", { fatal: true });

/** Encodes a cursor as unsigned base64url JSON, like the server tokens. */
function encodeCursor(cursor: TupleCursor | UsageCursor): string {
  const bytes = new TextEncoder().encode(JSON.stringify(cursor));
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

/** Encodes the cursor that continues strictly after the row with `key`. */
function tupleCursorAfter(
  { createTime, id }: TupleKey,
  method: TupleCursorMethod,
  scope: string,
): string {
  return encodeCursor({
    method,
    scope,
    seconds: createTime === undefined ? null : createTime.seconds.toString(),
    nanos: createTime?.nanos ?? 0,
    id,
  });
}

/** Decodes the JSON object that a cursor token carries. */
function decodeCursorObject(token: string): Record<string, unknown> {
  let value: unknown;
  try {
    if (!/^[A-Za-z0-9_-]+$/.test(token)) throw invalidPageToken();
    const binary = atob(token.replace(/-/g, "+").replace(/_/g, "/"));
    const bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0));
    value = JSON.parse(utf8Decoder.decode(bytes));
  } catch {
    throw invalidPageToken();
  }
  if (typeof value !== "object" || value === null) throw invalidPageToken();
  return value as Record<string, unknown>;
}

/**
 * Decodes a tuple cursor and checks that it belongs to the RPC and the
 * scope of the request. Any value that does not decode, and a
 * token of another RPC or scope, is `InvalidArgument`.
 */
function decodeTupleCursor(
  token: string,
  method: TupleCursorMethod,
  scope: string,
): TupleKey {
  const cursor: Partial<Record<keyof TupleCursor, unknown>> =
    decodeCursorObject(token);
  if (
    cursor.method !== method ||
    cursor.scope !== scope ||
    typeof cursor.id !== "string" ||
    cursor.id === "" ||
    cursor.id.includes("\u0000") ||
    typeof cursor.nanos !== "number" ||
    !Number.isInteger(cursor.nanos) ||
    cursor.nanos < 0 ||
    cursor.nanos > 999_999_999 ||
    (cursor.seconds !== null &&
      (typeof cursor.seconds !== "string" ||
        !/^\d{1,18}$/.test(cursor.seconds)))
  ) {
    throw invalidPageToken();
  }
  return {
    createTime:
      cursor.seconds === null
        ? undefined
        : create(TimestampSchema, {
            seconds: BigInt(cursor.seconds as string),
            nanos: cursor.nanos,
          }),
    id: cursor.id,
  };
}

/** Resolves the requested page size like the server: 50 by default, 200 at most. */
function pageSizeOf(req: { pageSize: number }): number {
  if (req.pageSize < 0) {
    throw new ConnectError(
      "page_size must not be negative",
      Code.InvalidArgument,
    );
  }
  return req.pageSize > 0 ? Math.min(req.pageSize, 200) : 50;
}

/**
 * Lists `rows` in the order of `method` (see `tupleOrders`) and returns one
 * page. The token names the last returned row's key, bound to the RPC and
 * scope, and the next page holds the rows strictly after that key in the order
 * of this request. A change to the rows between requests (an insertion ahead
 * of the key, or a removal of an earlier row or of the key's own row) therefore
 * neither repeats nor skips a later row, and a new page size continues at the
 * next row. The last page has an empty token. The caller passes only the rows
 * that the request may see, so eligibility is decided per request.
 */
function paginateByTuple<T>(
  rows: readonly T[],
  keyOf: (row: T) => TupleKey,
  req: { pageSize: number; pageToken: string },
  method: TupleCursorMethod,
  scope: string,
): { page: T[]; nextPageToken: string } {
  const size = pageSizeOf(req);
  const anchor =
    req.pageToken === ""
      ? undefined
      : decodeTupleCursor(req.pageToken, method, scope);
  const compare = tupleOrders[method];
  const ordered = rows.toSorted((left, right) =>
    compare(keyOf(left), keyOf(right)),
  );
  const rest =
    anchor === undefined
      ? ordered
      : ordered.filter((row) => compare(keyOf(row), anchor) > 0);
  const page = rest.slice(0, size);
  if (rest.length <= size) return { page, nextPageToken: "" };
  return {
    page,
    nextPageToken: tupleCursorAfter(
      keyOf(page[page.length - 1]),
      method,
      scope,
    ),
  };
}

/**
 * The sort key of a usage summary row: the stable service identifier, the
 * organization ID and the stable meter identifier, like the server's
 * `(service, organization_id, meter)` key.
 */
type UsageKey = readonly [service: string, organization: string, meter: string];

/** The decoded content of a `ListUsageSummary` cursor. */
interface UsageCursor {
  method: "ListUsageSummary";
  /** The billing account ID and the UTC month, like the server's scope. */
  scope: string;
  key: UsageKey;
}

/** Compares two usage keys in UTF-8 byte order, component by component. */
function compareUsageKeys(left: UsageKey, right: UsageKey): number {
  return (
    compareUtf8Bytes(left[0], right[0]) ||
    compareUtf8Bytes(left[1], right[1]) ||
    compareUtf8Bytes(left[2], right[2])
  );
}

function usageKeyOf(row: Init<UsageSummaryRow>): UsageKey {
  const service = USAGE_SERVICE_IDS.get(row.service);
  const meter = USAGE_METER_IDS.get(row.meter);
  if (
    !service ||
    !meter?.startsWith(`${service}.`) ||
    !/^[ -~]{1,128}$/.test(row.organizationId)
  ) {
    throw new ConnectError("invalid stored usage summary key", Code.Internal);
  }
  return [service, row.organizationId, meter];
}

/**
 * Decodes a `ListUsageSummary` cursor and checks that it belongs to the scope
 * of the request. Any value that does not decode, and a token of another
 * RPC, billing account or month, is `InvalidArgument`.
 */
function decodeUsageCursor(token: string, scope: string): UsageKey {
  const cursor = decodeCursorObject(token);
  const { key } = cursor;
  if (
    cursor.method !== "ListUsageSummary" ||
    cursor.scope !== scope ||
    !Array.isArray(key) ||
    key.length !== 3 ||
    !key.every((part) => typeof part === "string") ||
    !/^[ -~]{1,128}$/.test(key[1]) ||
    !key[2].startsWith(`${key[0]}.`) ||
    ![...USAGE_METER_IDS.values()].includes(key[2])
  ) {
    throw invalidPageToken();
  }
  return [key[0], key[1], key[2]];
}

/**
 * Pages the sorted usage summary `rows` like the server. The token names the
 * last returned row's `(service, organization, meter)` key, bound to the
 * billing account and the month, and the next page holds the rows strictly
 * after that key. A change to the rows between requests (a key added ahead
 * of the cursor, or a removal of an earlier row or of the cursor's own row)
 * therefore neither repeats nor skips a later row, and a new page size
 * continues at the next row. The last page has an empty token.
 */
function paginateUsage(
  rows: readonly Init<UsageSummaryRow>[],
  req: { pageSize: number; pageToken: string },
  scope: string,
): { page: Init<UsageSummaryRow>[]; nextPageToken: string } {
  const size = pageSizeOf(req);
  const anchor =
    req.pageToken === "" ? undefined : decodeUsageCursor(req.pageToken, scope);
  const rest =
    anchor === undefined
      ? rows
      : rows.filter((row) => compareUsageKeys(usageKeyOf(row), anchor) > 0);
  const page = rest.slice(0, size);
  if (rest.length <= size) return { page, nextPageToken: "" };
  const last = usageKeyOf(page[page.length - 1]!);
  return {
    page,
    nextPageToken: encodeCursor({
      method: "ListUsageSummary",
      scope,
      key: last,
    }),
  };
}

/** The live billing accounts in which the current user is a member. */
function visibleAccounts(api: FakeApi): FakeAccount[] {
  return [...api.accounts.values()].filter(
    (account) =>
      !account.deleted &&
      account.members.some((member) => member.userId === api.userId),
  );
}

/**
 * The page token that `ListBillingAccounts` issues after the first `count`
 * visible accounts. A test uses it to name a page of the list, for example to
 * make `billingAccountsNextToken` repeat a token.
 */
export function billingAccountsPageToken(api: FakeApi, count: number): string {
  const method = TupleCursorMethod.ListBillingAccounts;
  const last = visibleAccounts(api).toSorted(tupleOrders[method])[count - 1];
  if (last === undefined) {
    throw new Error(`fewer than ${count} visible billing accounts`);
  }
  return tupleCursorAfter(last, method, api.userId);
}

/**
 * Mirrors accounts-api: cancelling or resuming a subscription is allowed only
 * while it is ACTIVE or PAST_DUE. The role check runs first, like the server.
 */
function requireChangeableSubscription(account: FakeAccount): void {
  const { status } = account.subscription;
  if (
    status !== SubscriptionStatus.ACTIVE &&
    status !== SubscriptionStatus.PAST_DUE
  ) {
    throw new ConnectError(
      "the subscription is not active",
      Code.FailedPrecondition,
    );
  }
}

const PAYMENT_ROLES = new Set([
  BillingAccountRole.OWNER,
  BillingAccountRole.ADMIN,
]);

/**
 * Rejects every role an invitation or a role change may not grant. Like the
 * production service, only ADMIN and VIEWER are grantable; ownership moves
 * through transferOwnership.
 */
function grantableRole(role: BillingAccountRole): BillingAccountRole {
  if (role !== BillingAccountRole.ADMIN && role !== BillingAccountRole.VIEWER) {
    throw new ConnectError(
      "role must be ADMIN or VIEWER",
      Code.InvalidArgument,
    );
  }
  return role;
}

/** Assigns seeded usage to the given UTC month or the current month of each request. */
export function createFakeApi({
  subscriptionResponse,
  usageMonth,
}: {
  subscriptionResponse?: MessageInitShape<typeof GetSubscriptionResponseSchema>;
  usageMonth?: UtcMonth;
} = {}): FakeApi {
  const fixedUsageMonth =
    usageMonth === undefined ? undefined : { ...usageMonth };
  const invitationTokens = new Map([
    [INVITATION_TOKEN, { accountId: ACCOUNT_ID, invitationId: INVITATION_ID }],
  ]);
  const api = {
    userId: OWNER,
    teamOwnerIds: new Set<string>(),
    personalBillingLinked: false,
    userEmails: new Map([
      [OWNER, "owner@example.com"],
      [ADMIN, "admin@example.com"],
      [VIEWER, "viewer@example.com"],
      [OUTSIDER, OUTSIDER_EMAIL],
    ]),
    accounts: new Map([[ACCOUNT_ID, seedAccount()]]),
    calls: [] as Call[],
    failNext: new Map<string, ConnectError>(),
    failContinuation: new Map<string, ConnectError>(),
    omitNextSettings: new Set<string>(),
    omitNextAccountRecords: new Set(),
    billingAccountsNextToken: undefined,
    listNextToken: new Map(),
    gates: new Map<string, Promise<unknown>>(),
    accountProfile: {
      userId: OWNER,
      displayName: "Alex Kim",
      username: "alexkim",
      avatarUrl: "",
      primaryEmail: "alex@delino.io",
      emailVerified: true,
      createTime: ts(new Date("2025-03-12T00:00:00Z")),
      updateTime: ts(),
    },
    accountPreferences: {
      language: "en",
      timeZone: "Asia/Seoul",
      appearance: AccountAppearance.SYSTEM,
      billingAndAccountNoticesEnabled: true,
      productUpdatesEnabled: false,
      updateTime: ts(),
    },
    now: () => T0.getTime(),
    accountLatestExport: undefined,
    accountDeleted: false,
  } as FakeApi;
  let nextId = 100;
  const newId = () =>
    `0193a1b2-0000-7000-8000-${String(nextId++).padStart(12, "0")}`;

  const createInvitationRow = (
    billingAccountId: string,
    email: string,
    role: BillingAccountRole,
    inviterUserId = api.userId,
  ): Init<BillingAccountInvitation> => {
    const nowMs = api.now();
    return {
      invitationId: newId(),
      billingAccountId,
      email,
      role,
      state: InvitationState.PENDING,
      inviterUserId,
      createTime: timestampFromMs(nowMs),
      expireTime: timestampFromMs(nowMs + INVITATION_LIFETIME_MS),
    };
  };
  // Like the production service, a member change revokes the unexpired pending
  // invitations of a member who can no longer manage them.
  const revokeInviterInvitations = (
    account: FakeAccount,
    inviterUserId: string,
  ) => {
    const now = timestampFromMs(api.now());
    for (const invitation of account.invitations) {
      if (
        invitation.inviterUserId === inviterUserId &&
        isPendingInvitation(invitation, now)
      ) {
        invitation.state = InvitationState.REVOKED;
      }
    }
  };
  api.addInvitationToken = (token, accountId, role, email) => {
    const account = api.accounts.get(accountId)!;
    const invitation = createInvitationRow(accountId, email, role, OWNER);
    account.invitations.unshift(invitation);
    invitationTokens.set(token, {
      accountId,
      invitationId: invitation.invitationId,
    });
    return invitation.invitationId;
  };

  const record = (method: string, request: object) => {
    api.calls.push({ method, request: { ...request } });
    const continuation = api.failContinuation.get(method);
    if (
      continuation !== undefined &&
      "pageToken" in request &&
      request.pageToken !== ""
    ) {
      api.failContinuation.delete(method);
      throw continuation;
    }
    const failure = api.failNext.get(method);
    if (failure !== undefined) {
      api.failNext.delete(method);
      throw failure;
    }
  };
  /**
   * The `CreateTopUp` idempotency keys that the fake accepted, by billing
   * account. Kept outside `FakeAccount` so the seeded account shape is
   * unchanged.
   */
  const acceptedTopUpKeys = new Map<string, Set<string>>();
  let dataExportInFlight = false;
  const member = (account: FakeAccount) =>
    account.members.find((m) => m.userId === api.userId);
  const load = (id: string, roles?: Set<BillingAccountRole>) => {
    const account = api.accounts.get(id);
    const self = account && !account.deleted ? member(account) : undefined;
    if (account === undefined || self === undefined) {
      throw new ConnectError("billing account not found", Code.NotFound);
    }
    if (roles !== undefined && !roles.has(self.role)) {
      throw new ConnectError("permission denied", Code.PermissionDenied);
    }
    return { account, self };
  };
  const view = (account: FakeAccount) => ({
    billingAccountId: account.id,
    name: account.name,
    callerRole: member(account)?.role ?? BillingAccountRole.UNSPECIFIED,
    createTime: account.createTime,
  });
  const subscription = (account: FakeAccount) => ({
    status: account.subscription.status,
    cancelAtPeriodEnd: account.subscription.cancelAtPeriodEnd,
    currentPeriodEnd:
      account.subscription.periodEnd === undefined
        ? undefined
        : ts(account.subscription.periodEnd),
    priceUsdMicros: 10_000_000n,
  });

  api.transport = createRouterTransport(({ service }) => {
    service(AccountService, {
      async getProfile(req) {
        record("GetProfile", req);
        await awaitDeferredCall(api, "GetProfile");
        if (api.omitNextAccountRecords.delete("GetProfile")) return {};
        return deliverReply(api, "GetProfile", {
          profile: {
            ...api.accountProfile,
            userId: api.userId,
          },
        });
      },
      async updateProfile(req) {
        record("UpdateProfile", req);
        await api.gates.get("UpdateProfile");
        await awaitDeferredCall(api, "UpdateProfile");
        api.accountProfile = {
          ...api.accountProfile,
          userId: api.userId,
          displayName: req.displayName.trim(),
          username: req.username.trim(),
          avatarUrl: req.avatarUrl.trim(),
          updateTime: ts(),
        };
        if (api.omitNextAccountRecords.delete("UpdateProfile")) return {};
        return deliverReply(api, "UpdateProfile", {
          profile: api.accountProfile,
        });
      },
      async getPreferences(req) {
        record("GetPreferences", req);
        await api.gates.get("GetPreferences");
        await awaitDeferredCall(api, "GetPreferences");
        if (api.omitNextAccountRecords.delete("GetPreferences")) return {};
        return deliverReply(api, "GetPreferences", {
          preferences: api.accountPreferences,
        });
      },
      async updatePreferences(req) {
        record("UpdatePreferences", req);
        await api.gates.get("UpdatePreferences");
        await awaitDeferredCall(api, "UpdatePreferences");
        api.accountPreferences = {
          language: req.language,
          timeZone: req.timeZone,
          appearance: req.appearance,
          billingAndAccountNoticesEnabled: req.billingAndAccountNoticesEnabled,
          productUpdatesEnabled: req.productUpdatesEnabled,
          updateTime: ts(),
        };
        if (api.omitNextAccountRecords.delete("UpdatePreferences")) return {};
        return deliverReply(api, "UpdatePreferences", {
          preferences: api.accountPreferences,
        });
      },
      async getAccountDeletionStatus(req) {
        record("GetAccountDeletionStatus", req);
        const blockers = [...api.accounts.values()]
          .filter(
            (account) =>
              !account.deleted &&
              account.members.some(
                (m) =>
                  m.userId === api.userId &&
                  m.role === BillingAccountRole.OWNER,
              ),
          )
          .map((account) => ({
            billingAccountId: account.id,
            name: account.name,
          }));
        return {
          canDelete:
            blockers.length === 0 &&
            !api.teamOwnerIds.has(api.userId) &&
            !api.personalBillingLinked,
          blockingBillingAccounts: blockers,
          personalBillingLinked: api.personalBillingLinked,
          latestExport: api.accountLatestExport,
        };
      },
      async requestDataExport(req) {
        record("RequestDataExport", req);
        // Model the active delivery lease: an overlapping request fails with
        // unavailable instead of replacing the pending export.
        if (dataExportInFlight) {
          throw new ConnectError(
            "a data export is already in progress; try again in a moment",
            Code.Unavailable,
          );
        }
        dataExportInFlight = true;
        try {
          await api.gates.get("RequestDataExport");
          await awaitDeferredCall(api, "RequestDataExport");
          api.accountLatestExport = {
            exportId: newId(),
            status: AccountDataExportStatus.COMPLETED,
            createTime: ts(),
          };
          return { export: api.accountLatestExport };
        } finally {
          dataExportInFlight = false;
        }
      },
      async deleteAccount(req) {
        record("DeleteAccount", req);
        await api.gates.get("DeleteAccount");
        const ownsAny = [...api.accounts.values()].some(
          (account) =>
            !account.deleted &&
            account.members.some(
              (m) =>
                m.userId === api.userId && m.role === BillingAccountRole.OWNER,
            ),
        );
        if (ownsAny) {
          throw new ConnectError(
            "transfer ownership or delete all owned billing accounts before deleting your account",
            Code.FailedPrecondition,
          );
        }
        if (api.teamOwnerIds.has(api.userId)) {
          throw new ConnectError(
            "transfer or delete owned teams before deleting the account",
            Code.FailedPrecondition,
          );
        }
        if (api.personalBillingLinked) {
          throw new ConnectError(
            "unlink product billing first",
            Code.FailedPrecondition,
          );
        }
        api.accountDeleted = true;
        return {};
      },
    });
    service(BillingAccountService, {
      async createBillingAccount(req) {
        record("CreateBillingAccount", req);
        // Bind the armed fault to this call when it arrives, before a
        // deferral can hold it: a later call that finishes first must not
        // consume a fault that was armed for this one.
        const fault = api.nextCreateResponseFault;
        api.nextCreateResponseFault = undefined;
        await awaitDeferredCall(api, "CreateBillingAccount");
        const id = newId();
        const account = seedAccount();
        Object.assign(account, {
          id,
          name: req.name,
          members: [
            {
              billingAccountId: id,
              userId: api.userId,
              role: BillingAccountRole.OWNER,
              displayName: "",
              createTime: ts(),
            },
          ],
          invitations: [],
          balance: 0n,
          grants: [],
          ledger: [],
          subscription: {
            status: SubscriptionStatus.NONE,
            cancelAtPeriodEnd: false,
          },
          linked: [],
          usage: [],
          invoices: [],
        });
        api.accounts.set(id, account);
        if (fault === CreateResponseFault.NoAccount) return {};
        if (fault === CreateResponseFault.EmptyAccountId) {
          return { billingAccount: { ...view(account), billingAccountId: "" } };
        }
        if (fault === CreateResponseFault.WhitespaceAccountId) {
          return {
            billingAccount: { ...view(account), billingAccountId: "   " },
          };
        }
        return { billingAccount: view(account) };
      },
      async getBillingAccount(req) {
        record("GetBillingAccount", req);
        await awaitDeferredCall(api, "GetBillingAccount");
        await api.gates.get("GetBillingAccount");
        return deliverReply(api, "GetBillingAccount", {
          billingAccount: view(load(req.billingAccountId).account),
        });
      },
      async listBillingAccounts(req) {
        record("ListBillingAccounts", req);
        await awaitDeferredCall(api, "ListBillingAccounts");
        await api.gates.get("ListBillingAccounts");
        // Like the server, order by the stored creation time and then by
        // account ID, both ascending, whatever the order in which the fixture
        // inserted the accounts, and continue after the last returned
        // `(create_time, ID)` key.
        const { page, nextPageToken } = paginateByTuple(
          visibleAccounts(api),
          (account) => account,
          req,
          TupleCursorMethod.ListBillingAccounts,
          api.userId,
        );
        return deliverReply(api, "ListBillingAccounts", {
          billingAccounts: page.map(view),
          nextPageToken:
            api.billingAccountsNextToken?.(req.pageToken, nextPageToken) ??
            nextPageToken,
        });
      },
      async updateBillingAccount(req) {
        record("UpdateBillingAccount", req);
        await awaitDeferredCall(api, "UpdateBillingAccount");
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        account.name = req.name;
        return { billingAccount: view(account) };
      },
      async deleteBillingAccount(req) {
        record("DeleteBillingAccount", req);
        await awaitDeferredCall(api, "DeleteBillingAccount");
        const { account } = load(
          req.billingAccountId,
          new Set([BillingAccountRole.OWNER]),
        );
        if (
          account.balance <= -DELETION_DEBT_LIMIT_MICROS ||
          account.linked.length > 0
        ) {
          throw new ConnectError(
            "the billing account owes $0.01 or more or has linked organizations",
            Code.FailedPrecondition,
          );
        }
        account.deleted = true;
        return {};
      },
      async createInvitation(req) {
        record("CreateInvitation", req);
        await awaitDeferredCall(api, "CreateInvitation");
        // The production handler validates the request fields before any
        // membership or role check, so a viewer or a nonmember sending an
        // ungrantable role gets InvalidArgument.
        const role = grantableRole(req.role);
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        // Like the server, reject a repeat address while an earlier invitation
        // to it is pending, before an ID is allocated or a row inserted.
        const now = timestampFromMs(api.now());
        const key = emailKey(req.email);
        if (
          account.invitations.some(
            (existing) =>
              isPendingInvitation(existing, now) &&
              emailKey(existing.email) === key,
          )
        ) {
          throw new ConnectError(
            "a pending invitation for this email address already exists",
            Code.AlreadyExists,
          );
        }
        const invitation = createInvitationRow(account.id, req.email, role);
        account.invitations.unshift(invitation);
        const fault = api.nextInvitationFault;
        if (fault !== undefined) {
          api.nextInvitationFault = undefined;
          throw fault;
        }
        return { invitation };
      },
      async listInvitations(req) {
        record("ListInvitations", req);
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        const now = timestampFromMs(api.now());
        const pending = account.invitations.filter((invitation) =>
          isPendingInvitation(invitation, now),
        );
        // Eligibility is per request: the cursor names the last returned
        // row, which need not stay pending for the next page.
        const { page, nextPageToken } = paginateByTuple(
          pending,
          (invitation) => ({
            createTime: invitation.createTime,
            id: invitation.invitationId,
          }),
          req,
          TupleCursorMethod.ListInvitations,
          account.id,
        );
        return deliverReply(api, "ListInvitations", {
          invitations: page,
          nextPageToken,
        });
      },
      revokeInvitation(req) {
        record("RevokeInvitation", req);
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        const invitation = account.invitations.find(
          (i) => i.invitationId === req.invitationId,
        );
        if (invitation === undefined) {
          throw new ConnectError("invitation not found", Code.NotFound);
        }
        if (!isPendingInvitation(invitation, timestampFromMs(api.now()))) {
          throw new ConnectError(
            "the invitation is no longer valid",
            Code.FailedPrecondition,
          );
        }
        invitation.state = InvitationState.REVOKED;
        return { invitation };
      },
      async acceptInvitation(req) {
        record("AcceptInvitation", req);
        await api.gates.get(`AcceptInvitation:${req.invitationToken}`);
        const token = invitationTokens.get(req.invitationToken);
        if (token === undefined) {
          throw new ConnectError("invitation not found", Code.NotFound);
        }
        const account = api.accounts.get(token.accountId)!;
        // Reject before changing the membership or invitation state.
        if (account.deleted) {
          throw new ConnectError(
            "the invitation is no longer valid",
            Code.FailedPrecondition,
          );
        }
        const invitation = account.invitations.find(
          (i) => i.invitationId === token.invitationId,
        );
        if (invitation === undefined) {
          throw new ConnectError("invitation not found", Code.NotFound);
        }
        if (!isPendingInvitation(invitation, timestampFromMs(api.now()))) {
          throw new ConnectError(
            "the invitation is no longer valid",
            Code.FailedPrecondition,
          );
        }
        // The server checks the recipient after the pending check and before
        // any change, so a mismatch leaves the invitation and members as is.
        const callerEmail = api.userEmails.get(api.userId);
        if (
          callerEmail === undefined ||
          emailKey(callerEmail) !== emailKey(invitation.email)
        ) {
          throw new ConnectError(
            "the invitation was sent to another email address",
            Code.PermissionDenied,
          );
        }
        if (member(account) !== undefined) {
          throw new ConnectError(
            "you are already a member of this billing account",
            Code.AlreadyExists,
          );
        }
        const joined = {
          billingAccountId: account.id,
          userId: api.userId,
          role: invitation.role,
          displayName: "",
          createTime: ts(),
        };
        account.members.push(joined);
        invitation.state = InvitationState.ACCEPTED;
        return { billingAccount: view(account), member: joined };
      },
      async listMembers(req) {
        record("ListMembers", req);
        await awaitDeferredCall(api, "ListMembers");
        const { account } = load(req.billingAccountId);
        const { page, nextPageToken } = paginateByTuple(
          account.members,
          memberKey,
          req,
          TupleCursorMethod.ListMembers,
          account.id,
        );
        return { members: page, nextPageToken };
      },
      async updateMemberRole(req) {
        record("UpdateMemberRole", req);
        await awaitDeferredCall(api, "UpdateMemberRole");
        // The production handler validates the request fields before any
        // membership or role check, so a viewer or a nonmember sending an
        // ungrantable role gets InvalidArgument.
        const role = grantableRole(req.role);
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        const target = account.members.find((m) => m.userId === req.userId);
        if (target === undefined) {
          throw new ConnectError("member not found", Code.NotFound);
        }
        // Like the production service, protection follows the current role,
        // so it also covers an owner made by transferOwnership.
        if (target.role === BillingAccountRole.OWNER) {
          throw new ConnectError(
            "the owner's role cannot be changed; transfer the ownership instead",
            Code.FailedPrecondition,
          );
        }
        if (target.role === role) {
          return { member: target };
        }
        target.role = role;
        if (role !== BillingAccountRole.ADMIN) {
          revokeInviterInvitations(account, target.userId);
        }
        return { member: target };
      },
      async removeMember(req) {
        record("RemoveMember", req);
        await awaitDeferredCall(api, "RemoveMember");
        const { account, self } = load(req.billingAccountId);
        if (req.userId !== api.userId && !PAYMENT_ROLES.has(self.role)) {
          throw new ConnectError("permission denied", Code.PermissionDenied);
        }
        const target = account.members.find((m) => m.userId === req.userId);
        if (target === undefined) {
          throw new ConnectError("member not found", Code.NotFound);
        }
        if (target.role === BillingAccountRole.OWNER) {
          throw new ConnectError(
            "the owner cannot be removed; transfer the ownership first",
            Code.FailedPrecondition,
          );
        }
        account.members = account.members.filter(
          (m) => m.userId !== req.userId,
        );
        revokeInviterInvitations(account, req.userId);
        return {};
      },
      async transferOwnership(req) {
        record("TransferOwnership", req);
        await awaitDeferredCall(api, "TransferOwnership");
        // The production handler validates the request-only self-target field
        // before any membership or role check, so a nonowner naming
        // themselves gets InvalidArgument, not PermissionDenied.
        if (req.userId === api.userId) {
          throw new ConnectError(
            "user_id must name another member",
            Code.InvalidArgument,
          );
        }
        const { account, self } = load(
          req.billingAccountId,
          new Set([BillingAccountRole.OWNER]),
        );
        const target = account.members.find((m) => m.userId === req.userId);
        if (target === undefined) {
          throw new ConnectError("member not found", Code.NotFound);
        }
        target.role = BillingAccountRole.OWNER;
        self.role = BillingAccountRole.ADMIN;
        return { billingAccount: view(account) };
      },
    });
    service(CreditService, {
      async getBalance(req) {
        record("GetBalance", req);
        await api.gates.get("GetBalance");
        const { account } = load(req.billingAccountId);
        return {
          balanceUsdMicros: account.balance,
          creditGrants: account.grants,
        };
      },
      async listLedgerEntries(req) {
        record("ListLedgerEntries", req);
        await api.gates.get("ListLedgerEntries");
        const { account } = load(req.billingAccountId);
        const { page, nextPageToken } = paginateByTuple(
          account.ledger,
          (entry) => ({
            createTime: entry.createTime,
            id: entry.ledgerEntryId,
          }),
          req,
          TupleCursorMethod.ListLedgerEntries,
          account.id,
        );
        return {
          ledgerEntries: page,
          nextPageToken:
            api.listNextToken.get("ListLedgerEntries")?.(
              req.pageToken,
              nextPageToken,
            ) ?? nextPageToken,
        };
      },
      getSubscription(req) {
        record("GetSubscription", req);
        const { account } = load(req.billingAccountId);
        return subscriptionResponse ?? { subscription: subscription(account) };
      },
      async startSubscription(req) {
        record("StartSubscription", req);
        await awaitDeferredCall(api, "StartSubscription");
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        // Mirror accounts-api: an existing subscription cannot be restarted.
        if (
          account.subscription.status === SubscriptionStatus.ACTIVE ||
          account.subscription.status === SubscriptionStatus.PAST_DUE
        ) {
          throw new ConnectError(
            "the billing account already has a subscription",
            Code.AlreadyExists,
          );
        }
        account.subscription = {
          status: SubscriptionStatus.PENDING,
          cancelAtPeriodEnd: false,
        };
        return {
          paddleTransactionId: checkoutTransactionId(account.id),
          checkoutUrl: checkoutUrl(account.id),
          subscription: subscription(account),
        };
      },
      cancelSubscription(req) {
        record("CancelSubscription", req);
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        requireChangeableSubscription(account);
        account.subscription.cancelAtPeriodEnd = true;
        return { subscription: subscription(account) };
      },
      async resumeSubscription(req) {
        record("ResumeSubscription", req);
        await awaitDeferredCall(api, "ResumeSubscription");
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        requireChangeableSubscription(account);
        account.subscription.cancelAtPeriodEnd = false;
        return { subscription: subscription(account) };
      },
      async createTopUp(req) {
        // accounts-api records a top-up before it charges it, so a call that
        // ends `unavailable` here leaves one that a retry can replay.
        const recordTopUp = () => {
          const { account } = load(req.billingAccountId, PAYMENT_ROLES);
          const accepted =
            acceptedTopUpKeys.get(account.id) ?? new Set<string>();
          // Mirrors accounts-api: a key that the service already recorded
          // replays its outcome without a subscription check, so a retry still
          // succeeds after the subscription ends. Only a new charge needs
          // ACTIVE.
          if (accepted.has(req.idempotencyKey)) return;
          // A replay-only retry never starts a new charge.
          if (req.replayOnly) {
            throw new ConnectError(
              "there is no top-up to replay",
              Code.NotFound,
              undefined,
              [
                {
                  desc: TopUpReplayRejectionSchema,
                  value: { reason: TopUpReplayRejectionReason.NOT_AVAILABLE },
                },
              ],
            );
          }
          if (account.subscription.status !== SubscriptionStatus.ACTIVE) {
            throw new ConnectError(
              "the subscription is not active",
              Code.FailedPrecondition,
            );
          }
          accepted.add(req.idempotencyKey);
          acceptedTopUpKeys.set(account.id, accepted);
        };
        try {
          record("CreateTopUp", req);
          await awaitDeferredCall(api, "CreateTopUp");
        } catch (error) {
          if (ConnectError.from(error).code === Code.Unavailable) recordTopUp();
          throw error;
        }
        recordTopUp();
        return {};
      },
      async getAutoTopUpSettings(req) {
        record("GetAutoTopUpSettings", req);
        await awaitDeferredCall(api, "GetAutoTopUpSettings");
        const { account } = load(req.billingAccountId);
        if (api.omitNextSettings.delete("GetAutoTopUpSettings")) return {};
        return { settings: account.autoTopUp };
      },
      async updateAutoTopUpSettings(req) {
        record("UpdateAutoTopUpSettings", req);
        await awaitDeferredCall(api, "UpdateAutoTopUpSettings");
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        const s = req.settings!;
        account.autoTopUp = {
          ...account.autoTopUp,
          enabled: s.enabled,
          thresholdUsdMicros: s.thresholdUsdMicros,
          amountUsdMicros: s.amountUsdMicros,
          monthlyCapUsdMicros: s.monthlyCapUsdMicros,
        };
        return { settings: account.autoTopUp };
      },
      async getAlertSettings(req) {
        record("GetAlertSettings", req);
        await awaitDeferredCall(api, "GetAlertSettings");
        const { account } = load(req.billingAccountId);
        if (api.omitNextSettings.delete("GetAlertSettings")) return {};
        return {
          settings: { lowBalanceThresholdUsdMicros: account.alertThreshold },
        };
      },
      async updateAlertSettings(req) {
        record("UpdateAlertSettings", req);
        await awaitDeferredCall(api, "UpdateAlertSettings");
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        account.alertThreshold = req.settings!.lowBalanceThresholdUsdMicros;
        return {
          settings: { lowBalanceThresholdUsdMicros: account.alertThreshold },
        };
      },
      async listInvoices(req) {
        record("ListInvoices", req);
        await api.gates.get("ListInvoices");
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        const { page, nextPageToken } = paginateByTuple(
          account.invoices,
          invoiceKey,
          req,
          TupleCursorMethod.ListInvoices,
          account.id,
        );
        return {
          invoices: page,
          nextPageToken:
            api.listNextToken.get("ListInvoices")?.(
              req.pageToken,
              nextPageToken,
            ) ?? nextPageToken,
        };
      },
      async getInvoiceUrl(req) {
        record("GetInvoiceUrl", req);
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        // Like the production lookup, answer not_found for a transaction
        // that the requested account does not hold, even when the caller
        // also manages the account that holds it. Check before the gate so
        // that a wrong pair never waits for delivery.
        if (
          !account.invoices.some(
            (invoice) =>
              invoice.paddleTransactionId === req.paddleTransactionId,
          )
        ) {
          throw new ConnectError("invoice not found", Code.NotFound);
        }
        // Hold the authorized response so access can change before delivery.
        await awaitDeferredCall(api, "GetInvoiceUrl");
        await api.gates.get("GetInvoiceUrl");
        return {
          invoiceUrl: `https://sandbox-invoice.paddle.test/${req.paddleTransactionId}.pdf`,
        };
      },
    });
    service(BillingUsageService, {
      listLinkedOrganizations(req) {
        record("ListLinkedOrganizations", req);
        const { account } = load(req.billingAccountId);
        const { page, nextPageToken } = paginateByTuple(
          account.linked,
          linkedOrganizationKey,
          req,
          TupleCursorMethod.ListLinkedOrganizations,
          account.id,
        );
        return { linkedOrganizations: page, nextPageToken };
      },
      async setProductBilling(req) {
        record("SetProductBilling", req);
        await awaitDeferredCall(api, "SetProductBilling");
        const link = req.action === ProductBillingAction.LINK;
        if (!link && req.action !== ProductBillingAction.UNLINK) {
          throw new ConnectError(
            "link or unlink required",
            Code.InvalidArgument,
          );
        }
        if (req.organizationSlug === "" || req.organizationSlug.length > 63) {
          throw new ConnectError(
            "organization slug required",
            Code.InvalidArgument,
          );
        }
        const { account } = load(req.billingAccountId, PAYMENT_ROLES);
        const sharedServices = [
          ServiceId.SANDRUN,
          ServiceId.SANDFLOW,
          ServiceId.GATEWAY,
          ServiceId.OWNSAND,
        ] as const;
        if (link) {
          const organizationId = `directory-${req.organizationSlug}`;
          for (const service of sharedServices) {
            if (
              account.linked.some(
                (org) =>
                  org.service === service &&
                  org.organizationSlug === req.organizationSlug,
              )
            ) {
              continue;
            }
            const linkTime = ts(new Date(T0.getTime() + account.linked.length));
            account.linked.push({
              service,
              organizationId,
              organizationName: req.organizationSlug,
              organizationSlug: req.organizationSlug,
              linkTime,
              status: create(OrganizationBillingStatusSchema, {
                service,
                organizationId,
                billingAccountId: account.id,
                status: BillingStatus.ALLOWED,
                reason: BillingStatusReason.NONE,
                sequence: 1n,
              }),
            });
          }
          return {};
        }
        const shared = new Set<ServiceId>(sharedServices);
        account.linked = account.linked.filter(
          (org) =>
            org.organizationSlug !== req.organizationSlug ||
            !shared.has(org.service ?? ServiceId.UNSPECIFIED),
        );
        return {};
      },
      async listUsageSummary(req) {
        record("ListUsageSummary", req);
        await api.gates.get("ListUsageSummary");
        const { account } = load(req.billingAccountId);
        if (req.year < 2000 || req.year > 9999) {
          throw new ConnectError(
            "year must be 2000 to 9999",
            Code.InvalidArgument,
          );
        }
        if (req.month < 1 || req.month > 12) {
          throw new ConnectError("month must be 1 to 12", Code.InvalidArgument);
        }
        const { year, month } = fixedUsageMonth ?? utcMonthOf(new Date());
        // Sort a copy: tests mutate the stored fixture rows in place.
        const rows =
          req.year === year && req.month === month
            ? groupUsageSummaryRows(account.usage)
            : [];
        // The server sums the whole month and caps the total to fit int64.
        const totalAmountUsdMicros = rows.reduce(
          (sum, row) => cappedSum(sum, row.amountUsdMicros),
          0n,
        );
        const { page, nextPageToken } = paginateUsage(
          rows,
          req,
          `${account.id}/${String(req.year).padStart(4, "0")}-${String(req.month).padStart(2, "0")}`,
        );
        return {
          rows: page,
          totalAmountUsdMicros,
          nextPageToken:
            api.listNextToken.get("ListUsageSummary")?.(
              req.pageToken,
              nextPageToken,
            ) ?? nextPageToken,
        };
      },
    });
  });
  return api;
}

/** The numbered id and name that the list helpers below generate. */
export const numbered = (n: number) => String(n).padStart(4, "0");

/**
 * Adds billing accounts that the signed-in user (`api.userId` when called)
 * owns, named `Account 0001` and so on, after the seeded account. They hold
 * no members, invitations or linked organizations beyond that owner. Each
 * holds its own copy of the seeded ledger, keyed to its own account id.
 */
export function addBillingAccounts(api: FakeApi, count: number) {
  for (let n = 1; n <= count; n++) {
    const id = `0193a1b2-0001-7000-8000-${String(n).padStart(12, "0")}`;
    const seeded = seedAccount();
    api.accounts.set(id, {
      ...seeded,
      id,
      name: `Account ${numbered(n)}`,
      // Re-key the copied ledger so that it names this account and shares no
      // entry id with the seeded account or another generated account.
      ledger: seeded.ledger.map((entry) => ({
        ...entry,
        billingAccountId: id,
        ledgerEntryId: `${id}-${entry.ledgerEntryId.slice(-2)}`,
      })),
      members: [
        {
          billingAccountId: id,
          userId: api.userId,
          role: BillingAccountRole.OWNER,
          displayName: "Olivia Owner",
          createTime: ts(),
        },
      ],
      invitations: [],
      linked: [],
    });
  }
}

/** Adds viewers named `Member 0001` and so on, who join after the seed time. */
export function addMembers(account: FakeAccount, count: number) {
  for (let n = 1; n <= count; n++) {
    account.members.push({
      billingAccountId: account.id,
      userId: `user-${numbered(n)}`,
      role: BillingAccountRole.VIEWER,
      displayName: `Member ${numbered(n)}`,
      // Added members join after the seeded ones, so they are listed last.
      createTime: ts(new Date(T0.getTime() + 1)),
    });
  }
}

/** Adds pending invitations for `invitee-0001@example.com` and so on. */
export function addInvitations(account: FakeAccount, count: number) {
  for (let n = 1; n <= count; n++) {
    account.invitations.push({
      invitationId: `0193a1b2-0002-7000-8000-${String(n).padStart(12, "0")}`,
      billingAccountId: account.id,
      email: `invitee-${numbered(n)}@example.com`,
      role: BillingAccountRole.VIEWER,
      state: InvitationState.PENDING,
      inviterUserId: OWNER,
      createTime: ts(),
      expireTime: timestampFromMs(T0.getTime() + INVITATION_LIFETIME_MS),
    });
  }
}

/**
 * Adds linked organizations named `<prefix> 0001` and so on. Each one is
 * linked one millisecond after the previous one, and the first one after the
 * seeded link, so that `ListLinkedOrganizations` lists them in the order of
 * addition after the seeded link, like the server's link order.
 */
export function addLinkedOrganizations(
  account: FakeAccount,
  count: number,
  prefix = "Org",
) {
  for (let n = 1; n <= count; n++) {
    account.linked.push({
      service: ServiceId.OWNSAND,
      organizationId: `${prefix.toLowerCase()}-${numbered(n)}`,
      organizationName: `${prefix} ${numbered(n)}`,
      organizationSlug: "",
      linkTime: ts(new Date(T0.getTime() + n)),
      status: create(OrganizationBillingStatusSchema, {
        service: ServiceId.OWNSAND,
        organizationId: `${prefix.toLowerCase()}-${numbered(n)}`,
        billingAccountId: account.id,
        status: BillingStatus.ALLOWED,
        reason: BillingStatusReason.NONE,
        sequence: 1n,
      }),
    });
  }
}

/**
 * Appends November 2 usage entries in ascending ID order. ListLedgerEntries
 * sorts these entries together with the other ledger entries. Each entry
 * deducts 1 micro-USD.
 */
export function addLedgerEntries(account: FakeAccount, count: number) {
  for (let n = 1; n <= count; n++) {
    account.ledger.push({
      ledgerEntryId: `0193a1b2-0003-7000-8000-${String(n).padStart(12, "0")}`,
      billingAccountId: account.id,
      kind: LedgerEntryKind.USAGE,
      amountUsdMicros: -1n,
      balanceAfterUsdMicros: account.balance,
      createTime: ts(new Date("2026-11-02T00:00:00Z")),
      paddleTransactionId: "",
      creditGrantId: "",
      service: "ownsand",
      organizationId: `org-${numbered(n)}`,
      meter: "ownsand.relay_egress",
      windowStart: ts(new Date("2026-11-02T00:00:00Z")),
      quantity: 1n,
    });
  }
}

/** Adds invoices for the transactions `txn_inv0001` and so on. */
export function addInvoices(account: FakeAccount, count: number) {
  for (let n = 1; n <= count; n++) {
    account.invoices.push({
      paddleTransactionId: `txn_inv${numbered(n)}`,
      kind: LedgerEntryKind.MANUAL_TOP_UP,
      amountUsdMicros: 1_000_000n,
      createTime: ts(new Date("2026-10-15T00:00:00Z")),
    });
  }
}

const USAGE_SERVICE_IDS: ReadonlyMap<ServiceId, string> = new Map([
  [ServiceId.OWNSAND, "ownsand"],
  [ServiceId.SANDRUN, "sandrun"],
  [ServiceId.SANDFLOW, "sandflow"],
  [ServiceId.GATEWAY, "gateway"],
]);

const USAGE_METER_IDS: ReadonlyMap<Meter, string> = new Map([
  [Meter.OWNSAND_RELAY_EGRESS, "ownsand.relay_egress"],
  [Meter.OWNSAND_R2_STORAGE, "ownsand.r2_storage"],
  [Meter.OWNSAND_CLASS_A_RPC, "ownsand.class_a_rpc"],
  [Meter.OWNSAND_CLASS_B_RPC, "ownsand.class_b_rpc"],
  [Meter.SANDRUN_CI_JOB, "sandrun.ci_job"],
  [Meter.SANDFLOW_STEP, "sandflow.step"],
  [Meter.SANDFLOW_R2_STORAGE, "sandflow.r2_storage"],
  [Meter.GATEWAY_INFERENCE, "gateway.inference"],
]);

const utf8Encoder = new TextEncoder();

/** Compares strings by their UTF-8 bytes, like the production `COLLATE "C"`. */
function compareUtf8Bytes(left: string, right: string): number {
  const a = utf8Encoder.encode(left);
  const b = utf8Encoder.encode(right);
  const shared = Math.min(a.length, b.length);
  for (let i = 0; i < shared; i++) {
    if (a[i] !== b[i]) return a[i]! - b[i]!;
  }
  return a.length - b.length;
}

/** Group reports before pagination and keep the stored fixtures unchanged. */
function groupUsageSummaryRows(
  rows: readonly Init<UsageSummaryRow>[],
): Init<UsageSummaryRow>[] {
  const grouped: Init<UsageSummaryRow>[] = [];
  const ordered = rows.toSorted((left, right) =>
    compareUsageKeys(usageKeyOf(left), usageKeyOf(right)),
  );
  for (const row of ordered) {
    const last = grouped.at(-1);
    const key = usageKeyOf(row);
    if (!last || compareUsageKeys(usageKeyOf(last), key) !== 0) {
      grouped.push({ ...row });
      continue;
    }
    last.quantity = cappedSum(last.quantity, row.quantity);
    last.amountUsdMicros = cappedSum(last.amountUsdMicros, row.amountUsdMicros);
  }
  return grouped;
}

function cappedSum(a: bigint, b: bigint): bigint {
  const sum = a + b;
  return sum > MAX_INT64 ? MAX_INT64 : sum;
}

/**
 * Adds usage summary rows for the organizations `usage-org-0001` and so on,
 * after the seeded rows. Each row bills 1 micro-USD by default.
 */
export function addUsageRows(
  account: FakeAccount,
  count: number,
  amountUsdMicros = 1n,
) {
  for (let n = 1; n <= count; n++) {
    account.usage.push({
      service: ServiceId.OWNSAND,
      organizationId: `usage-org-${numbered(n)}`,
      meter: Meter.OWNSAND_RELAY_EGRESS,
      quantity: 1n,
      amountUsdMicros,
    });
  }
}
