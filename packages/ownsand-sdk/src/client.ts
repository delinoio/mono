// SPDX-License-Identifier: Apache-2.0
import { clone, create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  type Client,
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { type Clock, systemClock } from "./clock.ts";
import {
  ActivityRegistry,
  createApiTransport,
  type Credential,
  type Env,
  EnvVar,
  processEnv,
  resolveApiOrigin,
  resolveCredential,
} from "./connection.ts";
import {
  classifyFailure,
  FailureClass,
  OwnSandConfigError,
  OwnSandCredentialError,
  OwnSandError,
  retryAfterMs,
} from "./errors.ts";
import type { SandboxSourceInput } from "./sandbox-source.ts";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import type {
  Arch,
  DataPathTransport,
  HostOs,
  NetworkMode,
  SandboxPriority,
} from "@delino/ownsand-protos/v1/common_pb";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import {
  type CreateSandboxRequest,
  CreateSandboxRequestSchema,
  type CreateSandboxResponse,
  PlacementSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type Snapshot,
  SnapshotService,
  type Template,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  type CreateWarmPoolRequestSchema,
  type UpdateWarmPoolRequestSchema,
  type ListWarmPoolsRequestSchema,
  type ListWarmPoolsResponse,
  type WarmPool,
  WarmPoolService,
} from "@delino/ownsand-protos/v1/warm_pool_pb";
import { assertTransportAvailable } from "./datapath.ts";
import type { Logger } from "./logger.ts";
import { abortable } from "./operations/common.ts";
import {
  type PeerConnectionConstructor,
  runtimePeerConnection,
} from "./p2p/webrtc.ts";
import { RelayClients } from "./relay/clients.ts";
import { type OperationContext } from "./relay/context.ts";
import { backoffMs, FixedBudget } from "./relay/recovery.ts";
import { Sandbox } from "./sandbox.ts";
import { canonicalizeUuidV7, UuidV7Generator } from "./uuidv7.ts";
import {
  durationFromMs,
  validateLabels,
  validateNetworkMode,
  validatePlacement,
  validateQueue,
  validateResources,
  validateSandboxSource,
  validateTtl,
} from "./validate.ts";

export interface OwnSandClientOptions {
  /** API origin. Default: https://ownsand.api.delino.io. */
  origin?: string;
  /** An organization or personal API key. */
  apiKey?: string;
  /** A function that returns a current Logto access token. */
  accessToken?: () => string | Promise<string>;
  /** Default organization. Uses `OWNSAND_ORG` when omitted or empty. */
  organizationId?: string;
  /** Forces a data path transport, for example for tests. */
  transport?: DataPathTransport;
  /**
   * WebRTC implementation for the peer-to-peer data path. Default: the
   * runtime's `RTCPeerConnection`, if any. `false` disables peer-to-peer.
   */
  webrtc?: { RTCPeerConnection: PeerConnectionConstructor } | false;
  /** Optional logger. The SDK logs nothing without one. */
  logger?: Logger;
  /** Fetch implementation. Default: the global fetch. */
  fetch?: typeof globalThis.fetch;
  /** Time source. Default: the system clock. */
  clock?: Clock;
  /** Environment. Default: the process environment. */
  env?: Env;
}

export type { SandboxSourceInput } from "./sandbox-source.ts";

export interface CreateSandboxInput {
  source: SandboxSourceInput;
  /**
   * Sandbox resources. `memoryMib` and `diskGib` each accept a safe integer
   * `number` or a `bigint`. `memoryMib` accepts up to the signed `int64`
   * maximum, and `diskGib` accepts up to 8589934591 GiB. `vcpuCount` is an
   * `int32` and takes a `number`.
   */
  resources: {
    vcpuCount: number;
    memoryMib: number | bigint;
    diskGib: number | bigint;
  };
  /**
   * Idle TTL in milliseconds. Required; there is no default. At most
   * `maxTtl`, or at most 7 days without `maxTtl`.
   */
  idleTtl: number;
  /**
   * Maximum TTL in milliseconds, at most 7 days. Without it, the sandbox has
   * no maximum lifetime: it ends only by a delete, its idle TTL, the removal
   * of its device, the deletion of its organization or a failure.
   */
  maxTtl?: number | undefined;
  /** Scheduling priority. Defaults to NORMAL. */
  priority?: SandboxPriority | undefined;
  /** Positive queue wait in milliseconds, up to 24 hours. Omit for immediate placement only. */
  maxQueueWait?: number | undefined;
  placement?: { deviceId?: string; hostOs?: HostOs; arch?: Arch };
  network?: NetworkMode;
  labels?: Record<string, string>;
  organizationId?: string;
  signal?: AbortSignal;
  /**
   * Receives the `CreateSandboxRequest` once, after validation and before
   * the first call, with the organization and the idempotency key that every
   * retry reuses. A caller that loses the response keeps it for
   * `GetSandboxByCreateRequest`. Treat it as read-only. The callback may
   * return a promise: `createSandbox` waits for it to settle before it sends
   * the first request, and the callback runs at most once, also across
   * retries. If the callback throws or its promise rejects, the create fails
   * with that error before any request. If `signal` aborts while the promise
   * is pending, the create fails with the abort reason before any request.
   * This is the `signal` that the input had when `createSandbox` was called:
   * a later change of the property, also in the callback, has no effect.
   */
  onCreateRequest?: (request: CreateSandboxRequest) => void | PromiseLike<void>;
}

/**
 * The OwnSand client: the public services with idiomatic names and sandbox
 * handles with the data path.
 */
export class OwnSandClient {
  readonly origin: string;
  readonly organizationId: string | undefined;
  readonly organizations: Pick<
    Client<typeof OrganizationService>,
    "getOrganization" | "listOrganizations"
  >;
  readonly devices: Client<typeof DeviceService>;
  readonly apiKeys: Client<typeof ApiKeyService>;
  readonly sandboxes: Client<typeof SandboxService>;
  readonly warmPools: Client<typeof WarmPoolService>;
  readonly snapshots: Client<typeof SnapshotService>;
  readonly dataPath: Client<typeof DataPathService>;
  readonly relay: Client<typeof RelayService>;
  /**
   * Billing status, usage and the billing account link. Payments, top-ups
   * and billing account management stay on https://accounts.delino.io.
   */
  readonly billing: Client<typeof BillingService>;
  readonly #clock: Clock;
  readonly #ids: UuidV7Generator;
  readonly #activity = new ActivityRegistry();
  readonly #logger: Logger | undefined;
  readonly #Peer: PeerConnectionConstructor | undefined;
  readonly #forced: DataPathTransport | undefined;
  /** `RelayService` clients by canonical relay origin. */
  readonly #relays: RelayClients;

  constructor(options: OwnSandClientOptions = {}) {
    const env = options.env ?? processEnv();
    if (options.apiKey !== undefined && options.accessToken !== undefined) {
      throw new OwnSandConfigError("pass either apiKey or accessToken");
    }
    const explicit: Credential | undefined =
      options.apiKey !== undefined
        ? { apiKey: options.apiKey }
        : options.accessToken !== undefined
          ? { accessToken: options.accessToken }
          : undefined;
    const credential = resolveCredential(explicit, env);
    this.origin = resolveApiOrigin(options.origin);
    const org = options.organizationId || env[EnvVar.Organization];
    this.organizationId = org === "" ? undefined : org;
    this.#clock = options.clock ?? systemClock;
    this.#ids = new UuidV7Generator(() => this.#clock.wallNow());
    this.#logger = options.logger;
    this.#forced = options.transport;
    this.#Peer =
      options.webrtc === false
        ? undefined
        : (options.webrtc?.RTCPeerConnection ?? runtimePeerConnection());
    const fetch = options.fetch ?? globalThis.fetch.bind(globalThis);
    // Every transport shares the credential, fetch, logger, activity
    // registry and clock; only the origin differs. Each transport sends the
    // credential only to its own origin.
    const transportFor = (origin: string): Transport =>
      createApiTransport({
        origin,
        credential,
        organizationId: this.organizationId,
        fetch,
        logger: options.logger,
        activity: this.#activity,
        now: () => this.#clock.now(),
      });
    const transport = transportFor(this.origin);
    const { getOrganization, listOrganizations } = createClient(
      OrganizationService,
      transport,
    );
    this.organizations = { getOrganization, listOrganizations };
    this.devices = createClient(DeviceService, transport);
    this.apiKeys = createClient(ApiKeyService, transport);
    this.sandboxes = createClient(SandboxService, transport);
    this.warmPools = createClient(WarmPoolService, transport);
    this.snapshots = createClient(SnapshotService, transport);
    this.dataPath = createClient(DataPathService, transport);
    this.relay = createClient(RelayService, transport);
    this.billing = createClient(BillingService, transport);
    this.#relays = new RelayClients(this.origin, this.relay, transportFor);
  }

  #org(override: string | undefined): string {
    const org = override || this.organizationId;
    if (org === undefined || org === "") {
      throw new OwnSandConfigError(
        `no organization: set organizationId or ${EnvVar.Organization}`,
      );
    }
    return org;
  }

  /** Returns a handle for an existing sandbox. */
  sandbox(
    sandboxId: string,
    options: { organizationId?: string } = {},
  ): Sandbox {
    return this.#handle(
      sandboxId,
      this.#org(options.organizationId),
      undefined,
    );
  }

  #handle(
    sandboxId: string,
    organizationId: string,
    info: Sandbox["info"],
  ): Sandbox {
    assertTransportAvailable(this.#forced, this.#Peer);
    const ctx: OperationContext = {
      clock: this.#clock,
      ids: this.#ids,
      dataPath: this.dataPath,
      apiOrigin: this.origin,
      relayFor: (origin) => this.#relays.get(origin),
      sandboxes: this.sandboxes,
      activity: this.#activity,
      logger: this.#logger,
      organizationId,
      // A UUID v7 in either hex case is stored in lowercase, the spelling of
      // the control plane and the agent; any other value is kept as given
      // and request validation reports it.
      sandboxId: canonicalizeUuidV7(sandboxId),
    };
    return new Sandbox(ctx, this.snapshots, this.#Peer, this.#forced, info);
  }

  /**
   * Creates a sandbox. It validates the source, TTLs, resources, labels,
   * network mode and placement filters before the request, generates one
   * idempotency key for this create and reuses it for every retry after a lost
   * response. Normally the sandbox starts in
   * `CREATING`. A replay of the same idempotency key returns the sandbox in its
   * current state, which can be `RUNNING`, `PAUSED`, `FAILED` or `DELETED`.
   * So does a create that the control plane ended during reconciliation,
   * before it sent the create to the device. Use `waitUntilStable` on the
   * handle and check for `RUNNING`
   * before you use the sandbox. A forced `PEER_TO_PEER` transport
   * without a WebRTC implementation fails with an `OwnSandConfigError`
   * before any request, because the handle could not be built after it.
   */
  async createSandbox(input: CreateSandboxInput): Promise<Sandbox> {
    // Read the caller's signal once. The caller owns `input` and can reuse it
    // for another create, so reading `input.signal` again after an await
    // could apply a later call's signal to this create.
    const callerSignal = input.signal;
    assertTransportAvailable(this.#forced, this.#Peer);
    validateTtl(input.idleTtl, input.maxTtl);
    const { priority, maxQueueWait } = input;
    validateQueue(priority, maxQueueWait);
    validateResources(input.resources);
    validateLabels(input.labels);
    const source = validateSandboxSource(input.source);
    const network = input.network;
    validateNetworkMode(network);
    // Detach the placement from the caller. `create` keeps a typed message by
    // reference, so a later caller change to it would change the body of every
    // retry that re-encodes this request under the same idempotency key.
    // `create` converts a plain object, and `clone` copies a typed message with
    // its unknown fields. An absent placement stays absent and an empty one
    // stays an empty message. The check below reads this copy, the one that is
    // sent.
    const placement =
      input.placement === undefined
        ? undefined
        : clone(PlacementSchema, create(PlacementSchema, input.placement));
    validatePlacement(placement);
    const organizationId = this.#org(input.organizationId);
    const request = create(CreateSandboxRequestSchema, {
      organizationId,
      idempotencyKey: this.#ids.next(),
      source: { source },
      resources: {
        vcpuCount: input.resources.vcpuCount,
        memoryMib: BigInt(input.resources.memoryMib),
        diskGib: BigInt(input.resources.diskGib),
      },
      priority,
      maxQueueWait:
        maxQueueWait === undefined ? undefined : durationFromMs(maxQueueWait),
      idleTtl: durationFromMs(input.idleTtl),
      maxTtl:
        input.maxTtl === undefined ? undefined : durationFromMs(input.maxTtl),
      placement,
      network: network === undefined ? undefined : { mode: network },
      labels: { ...input.labels },
    });
    const hookResult = input.onCreateRequest?.(request);
    if (hookResult !== undefined) {
      // A hook that returns a promise (or another thenable) finishes before
      // the first request. `abortable` also consumes a later rejection, so it
      // is never unhandled, and ends the wait if the caller aborts.
      await abortable(Promise.resolve(hookResult), callerSignal);
    }
    // The retry window of the contract: it starts with the first retried
    // failure, lasts 60 seconds (`FixedBudget`) and also bounds each retry in
    // flight. `lastFailure` is what the create returns when the
    // window ends.
    let budget: FixedBudget | undefined;
    let lastFailure: unknown;
    for (let attempt = 0; ; attempt++) {
      // A caller abort stays terminal and sends no further call.
      callerSignal?.throwIfAborted();
      // The back-off can wake later than planned (a suspended process or a
      // starved event loop), after the window ended. The window then allows
      // no further call: the create returns the last failure.
      if (budget !== undefined && budget.remainingMs() <= 0) {
        throw lastFailure;
      }
      const bound = new AbortController();
      const stopBound = new AbortController();
      let signal = callerSignal;
      if (budget !== undefined) {
        // Cancel the retry with a timer, not with a Connect request timeout.
        this.#clock
          .sleep(Math.max(0, budget.remainingMs()), stopBound.signal)
          .then(
            () => bound.abort(),
            () => {},
          );
        signal =
          callerSignal === undefined
            ? bound.signal
            : AbortSignal.any([callerSignal, bound.signal]);
      }
      let result: { response: CreateSandboxResponse } | { error: unknown };
      try {
        const pending = this.sandboxes.createSandbox(request, { signal });
        // Bound the whole attempt, including response decoding, by the caller
        // abort and, in a retry, the window, even if a custom fetch ignores
        // cancellation.
        result = {
          response: await abortable(pending, signal),
        };
      } catch (error) {
        result = { error };
      } finally {
        stopBound.abort();
      }
      callerSignal?.throwIfAborted();
      // Check the clock in case the retry timer callback has not run.
      if (
        bound.signal.aborted ||
        (budget !== undefined && budget.remainingMs() <= 0)
      ) {
        throw lastFailure;
      }
      if ("response" in result) {
        const { sandbox } = result.response;
        if (sandbox === undefined) {
          throw new OwnSandError("CreateSandbox returned no sandbox");
        }
        // An empty ID would make every later call on the handle send an empty
        // sandbox ID, which the service rejects as invalid.
        if (sandbox.sandboxId === "") {
          throw new OwnSandError(
            "CreateSandbox returned a sandbox without an ID",
          );
        }
        return this.#handle(sandbox.sandboxId, organizationId, sandbox);
      }
      const { error } = result;
      const failure = createFailureOf(error);
      if (failure === undefined) {
        throw error;
      }
      budget ??= new FixedBudget(this.#clock);
      // A rate limit waits at least as long as the server asks.
      const delay =
        failure === FailureClass.ResourceExhausted
          ? Math.max(backoffMs(attempt), retryAfterMs(error))
          : backoffMs(attempt);
      if (delay >= budget.remainingMs()) {
        throw error;
      }
      lastFailure = error;
      await this.#clock.sleep(delay, callerSignal);
    }
  }

  async createWarmPool(
    input: MessageInitShape<typeof CreateWarmPoolRequestSchema>,
  ): Promise<WarmPool> {
    const res = await this.warmPools.createWarmPool({
      ...input,
      organizationId: this.#org(input.organizationId),
    });
    return required(res.warmPool, "warmPool");
  }

  async getWarmPool(
    warmPoolId: string,
    organizationId?: string,
  ): Promise<WarmPool> {
    const res = await this.warmPools.getWarmPool({
      warmPoolId,
      organizationId: this.#org(organizationId),
    });
    return required(res.warmPool, "warmPool");
  }

  async listWarmPools(
    input: MessageInitShape<typeof ListWarmPoolsRequestSchema> = {},
  ): Promise<ListWarmPoolsResponse> {
    return this.warmPools.listWarmPools({
      ...input,
      organizationId: this.#org(input.organizationId),
    });
  }

  async updateWarmPool(
    input: MessageInitShape<typeof UpdateWarmPoolRequestSchema>,
  ): Promise<WarmPool> {
    const res = await this.warmPools.updateWarmPool({
      ...input,
      organizationId: this.#org(input.organizationId),
    });
    return required(res.warmPool, "warmPool");
  }

  async deleteWarmPool(
    warmPoolId: string,
    organizationId?: string,
  ): Promise<void> {
    await this.warmPools.deleteWarmPool({
      warmPoolId,
      organizationId: this.#org(organizationId),
    });
  }

  async getSnapshot(
    snapshotId: string,
    organizationId?: string,
  ): Promise<Snapshot> {
    const res = await this.snapshots.getSnapshot({
      organizationId: this.#org(organizationId),
      snapshotId,
    });
    return required(res.snapshot, "snapshot");
  }

  async deleteSnapshot(
    snapshotId: string,
    organizationId?: string,
  ): Promise<void> {
    await this.snapshots.deleteSnapshot({
      organizationId: this.#org(organizationId),
      snapshotId,
    });
  }

  /** Starts an export to R2. It returns at once with `EXPORTING`. */
  async exportSnapshot(
    snapshotId: string,
    organizationId?: string,
  ): Promise<Snapshot> {
    const res = await this.snapshots.exportSnapshot({
      organizationId: this.#org(organizationId),
      snapshotId,
    });
    return required(res.snapshot, "snapshot");
  }

  async createTemplate(
    snapshotId: string,
    name: string,
    organizationId?: string,
  ): Promise<Template> {
    const res = await this.snapshots.createTemplate({
      organizationId: this.#org(organizationId),
      snapshotId,
      name,
    });
    return required(res.template, "template");
  }

  async deleteTemplate(
    templateId: string,
    organizationId?: string,
  ): Promise<void> {
    await this.snapshots.deleteTemplate({
      organizationId: this.#org(organizationId),
      templateId,
    });
  }
}

/**
 * Classifies a failed `CreateSandbox` call: the class of a failure that a
 * retry with the same idempotency key can resolve, or `undefined` for a
 * failure that ends the create. A bare `OwnSandError` (a local failure such
 * as an empty response) and a terminal class, including a billing error and a
 * local credential failure, end it. `deadline_exceeded` is a lost response of
 * a create, so it is retried here although the shared relay classification
 * treats it as terminal.
 */
function createFailureOf(error: unknown): FailureClass | undefined {
  if (error instanceof OwnSandError && !(error instanceof ConnectError)) {
    return undefined;
  }
  const failure = classifyFailure(error);
  if (failure !== FailureClass.Terminal) {
    return failure;
  }
  return error instanceof ConnectError &&
    error.code === Code.DeadlineExceeded &&
    !(error.cause instanceof OwnSandCredentialError)
    ? FailureClass.Interruption
    : undefined;
}

function required<T>(value: T | undefined, name: string): T {
  if (value === undefined) {
    throw new OwnSandError(`the response carried no ${name}`);
  }
  return value;
}
