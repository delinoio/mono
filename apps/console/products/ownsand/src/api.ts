// SPDX-License-Identifier: Apache-2.0
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { isMessage, type DescService } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createContextKey,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import type { QueryClient } from "@tanstack/react-query";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import {
  BillingReason,
  ErrorDetailSchema,
  PlacementFailureReason,
  SandboxState,
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import { GetDeviceResponseSchema } from "@delino/ownsand-protos/v1/device_pb";
import { GetOrganizationResponseSchema } from "@delino/ownsand-protos/v1/organization_pb";
import {
  GetSandboxResponseSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { createAccessTokenInterceptor } from "delino-auth/connect";
import {
  cancelUncachedList,
  supersedeContinuationFailures,
} from "./pagination.ts";

export { createQueryClient } from "../../../src/shared/query-client.ts";

/**
 * The ListOrganizations request of the console. The control plane returns 50
 * organizations for an empty request, so every surface sends this one input
 * to read pages of the documented maximum of 200 and to share one React
 * Query key. `useOrganizations` follows the continuation tokens.
 */
export const LIST_ORGANIZATIONS_REQUEST = {
  pageSize: 200,
  pageToken: "",
} as const;

// Reject incomplete details before React Query can cache them as successes.
const requireDetail: Interceptor = (next) => async (request) => {
  const response = await next(request);
  if (response.stream) return response;

  const message = response.message;
  if (
    (isMessage(message, GetSandboxResponseSchema) &&
      message.sandbox === undefined) ||
    (isMessage(message, GetDeviceResponseSchema) &&
      message.device === undefined) ||
    (isMessage(message, GetOrganizationResponseSchema) &&
      message.organization === undefined)
  ) {
    throw new ConnectError(
      `${response.method.name} omitted its detail`,
      Code.Internal,
    );
  }
  return response;
};

/**
 * The last moment at which a request may still be dispatched, on the wall
 * clock and on the monotonic clock. The earlier of the two applies, so a
 * clock change cannot extend it.
 */
export interface DispatchDeadline {
  readonly wallMs: number;
  readonly monotonicMs: number;
}

/** Milliseconds until the deadline; zero or negative once it has passed. */
export function dispatchDeadlineRemainingMs(
  deadline: DispatchDeadline,
): number {
  return Math.min(
    deadline.wallMs - Date.now(),
    deadline.monotonicMs - performance.now(),
  );
}

/**
 * Context value that a caller sets on a request that must not be dispatched
 * after a deadline. The auth interceptor rechecks it once the access token
 * is ready, because reading or refreshing the token can take arbitrarily
 * long after the caller checked the deadline.
 */
export const dispatchDeadlineKey = createContextKey<
  DispatchDeadline | undefined
>(undefined, { description: "latest dispatch time of a request" });

/**
 * The Connect transport of the console: binary Connect protocol to the
 * absolute API origin, with the Logto access token of the signed-in user.
 */
export function createApiTransport(
  origin: string,
  getAccessToken: () => Promise<string | undefined>,
): Transport {
  const auth = createAccessTokenInterceptor(origin, getAccessToken, (req) => {
    const deadline = req.contextValues.get(dispatchDeadlineKey);
    if (deadline !== undefined && dispatchDeadlineRemainingMs(deadline) <= 0) {
      // Nothing was sent: the caller learns that its window closed while the
      // token was prepared.
      throw new ConnectError(
        "the request deadline passed before dispatch",
        Code.DeadlineExceeded,
      );
    }
  });
  return createConnectTransport({
    baseUrl: origin,
    useBinaryFormat: true,
    interceptors: [auth, requireDetail],
  });
}

/**
 * How often a page refetches while a sandbox or snapshot it shows is in an
 * asynchronous state. The control plane returns from create, delete,
 * snapshot and export before the agent finishes, and the console has no
 * subscription, so it polls until the state settles.
 */
export const POLL_INTERVAL_MS = 3_000;

/** Whether a sandbox state changes without a user action. */
export function sandboxSettling(sandbox: {
  state: SandboxState;
  lastKnownState?: SandboxState;
}): boolean {
  return (
    sandbox.state === SandboxState.QUEUED ||
    sandbox.state === SandboxState.CREATING ||
    sandbox.state === SandboxState.DELETING ||
    (sandbox.state === SandboxState.UNREACHABLE &&
      sandbox.lastKnownState === SandboxState.DELETING)
  );
}

/** Whether a sandbox has ended and released its allocation. */
export function sandboxEnded(sandbox: { state: SandboxState }): boolean {
  return (
    sandbox.state === SandboxState.DELETED ||
    sandbox.state === SandboxState.FAILED
  );
}

/** Whether a snapshot or its export changes without a user action. */
export function snapshotSettling(snapshot: {
  state: SnapshotState;
  exportState: SnapshotExportState;
}): boolean {
  return (
    snapshot.state === SnapshotState.CREATING ||
    snapshot.state === SnapshotState.DELETING ||
    snapshot.exportState === SnapshotExportState.EXPORTING
  );
}

/**
 * Cancels pending uncached `ListSandboxes` first-page reads for the
 * organization, including filtered lists. Call it before invalidating
 * `SandboxService` after a successful lifecycle change: invalidation reuses a
 * pending read without cached data, so its older result would replace the
 * refreshed list.
 */
export function cancelUncachedSandboxLists(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
): Promise<void> {
  return cancelUncachedList(
    queryClient,
    createConnectQueryKey({
      schema: SandboxService.method.listSandboxes,
      cardinality: "infinite",
      transport,
      input: { organizationId },
    }),
    { exact: false },
  );
}

/** Invalidates every cached query of the given services. */
export function invalidateServices(
  queryClient: QueryClient,
  ...services: DescService[]
): Promise<void> {
  return Promise.all(
    services.map((schema) => {
      const queryKey = createConnectQueryKey({
        schema,
        cardinality: undefined,
      });
      supersedeContinuationFailures(queryClient, queryKey);
      return queryClient.invalidateQueries({ queryKey });
    }),
  ).then(() => undefined);
}

/**
 * The billing reason of an RPC error that billing enforcement rejected: a
 * `resource_exhausted` error with an `ErrorDetail` whose `billing_reason`
 * is set. A `resource_exhausted` error without one is a rate limit or a
 * capacity error and returns undefined. Callers never retry a billing
 * error.
 */
export function billingReasonOf(error: unknown): BillingReason | undefined {
  if (!(error instanceof ConnectError)) return undefined;
  if (error.code !== Code.ResourceExhausted) return undefined;
  for (const detail of error.findDetails(ErrorDetailSchema)) {
    if (detail.billingReason !== BillingReason.UNSPECIFIED) {
      return detail.billingReason;
    }
  }
  return undefined;
}

/**
 * Whether the control plane refused a request before any reservation because
 * no device can run the sandbox now: an `unavailable` error with an
 * `ErrorDetail` whose `placement_failure_reason` says so. Such a request
 * created no sandbox. An `unavailable` error without the reason (a proxy
 * error, a lost reply or an older control plane) says nothing about that.
 */
export function isNoDeviceAvailable(error: unknown): error is ConnectError {
  return (
    error instanceof ConnectError &&
    error.code === Code.Unavailable &&
    error
      .findDetails(ErrorDetailSchema)
      .some(
        (detail) =>
          detail.placementFailureReason ===
          PlacementFailureReason.NO_DEVICE_AVAILABLE,
      )
  );
}

/**
 * Reads the billing status again after any query or mutation of the client
 * fails with a billing reason, so the billing banner shows the phase that
 * rejected the call. Returns the function that stops watching.
 */
export function watchBillingErrors(queryClient: QueryClient): () => void {
  const statusKey = createConnectQueryKey({
    schema: BillingService.method.getBillingStatus,
    cardinality: undefined,
  });
  const refresh = (error: unknown, organizationId: string | undefined) => {
    if (billingReasonOf(error) === undefined) return;
    // A status read that is still in flight and has no cached data would be
    // reused by the invalidation below, so a response that the server
    // computed before the rejection could hide the blocked banner. Cancel it
    // so invalidation starts a fresh read. A cached status keeps its data and
    // is refetched by the invalidation alone. Scope the cancellation to the
    // failing request's organization when it is known. Organization ids are
    // UUIDs that the API accepts in either letter case, so compare them
    // case-insensitively.
    void queryClient
      .cancelQueries({
        queryKey: statusKey,
        exact: false,
        fetchStatus: "fetching",
        predicate: (query) =>
          query.state.data === undefined &&
          (organizationId === undefined ||
            statusKeyOrganization(query.queryKey)?.toLowerCase() ===
              organizationId.toLowerCase()),
      })
      .finally(() => {
        void queryClient.invalidateQueries({ queryKey: statusKey });
      });
  };
  const stopQueries = queryClient.getQueryCache().subscribe((event) => {
    if (event.type === "updated" && event.action.type === "error") {
      refresh(event.action.error, organizationIdOf(event.query.queryKey));
    }
  });
  const stopMutations = queryClient.getMutationCache().subscribe((event) => {
    if (event.type === "updated" && event.action.type === "error") {
      refresh(
        event.action.error,
        organizationIdOf(event.mutation.state.variables),
      );
    }
  });
  return () => {
    stopQueries();
    stopMutations();
  };
}

/** The organization id of a request message or a Connect query key. */
function organizationIdOf(source: unknown): string | undefined {
  if (Array.isArray(source)) return statusKeyOrganization(source);
  if (typeof source !== "object" || source === null) return undefined;
  const value = (source as { organizationId?: unknown }).organizationId;
  return typeof value === "string" && value !== "" ? value : undefined;
}

/** The organization id in the input of a Connect query key. */
function statusKeyOrganization(key: readonly unknown[]): string | undefined {
  const part = key[1];
  if (typeof part !== "object" || part === null) return undefined;
  return organizationIdOf((part as { input?: unknown }).input);
}
