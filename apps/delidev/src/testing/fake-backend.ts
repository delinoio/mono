// SPDX-License-Identifier: Apache-2.0
import { type Backend, ErrorCode } from "../ipc.ts";
import {
  type Connection,
  Region,
  ServerRequirement,
  type ServiceData,
  ServiceId,
  type ServiceInfo,
  SignInMethod,
  VaultState,
} from "../types.ts";

type Args = Record<string, unknown>;
type Handler = (args: Args) => unknown;

/** The Rust shell of a test. A command without a handler rejects. */
export class FakeBackend implements Backend {
  readonly calls: { command: string; args: Args }[] = [];
  connections: Connection[];
  readonly #handlers: Map<string, Handler>;

  constructor(
    connections: Connection[] = [],
    handlers: Record<string, Handler> = {},
  ) {
    this.connections = connections;
    this.#handlers = new Map(
      Object.entries({ ...this.#defaults(), ...handlers }),
    );
  }

  on(command: string, handler: Handler): this {
    this.#handlers.set(command, handler);
    return this;
  }

  async call(command: string, args: Args = {}): Promise<unknown> {
    this.calls.push({ command, args });
    const handler = this.#handlers.get(command);
    if (!handler) throw { code: ErrorCode.Internal };
    return handler(args);
  }

  /** The arguments of every call of a command. */
  argsOf(command: string): Args[] {
    return this.calls
      .filter((entry) => entry.command === command)
      .map((entry) => entry.args);
  }

  #defaults(): Record<string, Handler> {
    return {
      app_info: () => ({
        version: "0.0.1",
        runtime: "cef",
        platform: "desktop",
        os: "linux",
      }),
      vault_status: () => VaultState.Ready,
      services_list: () => allServices,
      connections_list: () => this.connections,
      connection_create: ({ input }) => {
        const { serviceId, displayName, server } = input as Connection;
        const created = connection(serviceId, displayName, { server });
        this.connections = [...this.connections, created];
        return created;
      },
      connection_update: ({ connectionId, changes }) => {
        const { credential: _, ...rest } = changes as Partial<Connection> & {
          credential?: unknown;
        };
        this.connections = this.connections.map((entry) =>
          entry.id === connectionId ? { ...entry, ...rest } : entry,
        );
        return this.connections.find((entry) => entry.id === connectionId);
      },
      connection_delete: ({ connectionId }) => {
        const deleted = this.connections.find(({ id }) => id === connectionId);
        this.connections = this.connections.filter(
          ({ id }) => id !== connectionId,
        );
        return deleted;
      },
      sign_in_cancel: () => null,
      link_open: () => null,
      telemetry_read: () => ({
        answered: true,
        analytics: false,
        errorReports: false,
      }),
      telemetry_record: () => null,
      telemetry_report: () => null,
      notifications_list: () => [],
      notification_texts_set: () => null,
      relay_read: () => ({
        url: "https://relay.test/",
        acceptInsecureHttp: false,
        isDefault: true,
        connection: "idle",
        failure: null,
      }),
      sync_read: () => ({
        available: false,
        state: "off",
        account: null,
        copyExists: null,
        lastSyncedAtMs: null,
        failure: null,
      }),
    };
  }
}

const token = { method: SignInMethod.Token, available: true };
const signIn = (method: SignInMethod) => ({ method, available: true });

export const allServices: ServiceInfo[] = [
  {
    serviceId: ServiceId.Sentry,
    server: ServerRequirement.Region,
    signInMethods: [signIn(SignInMethod.DeviceAuthorization), token],
  },
  {
    serviceId: ServiceId.Glitchtip,
    server: ServerRequirement.Url,
    signInMethods: [token],
  },
  {
    serviceId: ServiceId.Grafana,
    server: ServerRequirement.Url,
    signInMethods: [token],
  },
  {
    serviceId: ServiceId.Cloudflare,
    server: ServerRequirement.None,
    signInMethods: [signIn(SignInMethod.Browser), token],
  },
  {
    serviceId: ServiceId.Posthog,
    server: ServerRequirement.RegionOrUrl,
    signInMethods: [token],
  },
  {
    serviceId: ServiceId.Supabase,
    server: ServerRequirement.None,
    signInMethods: [token],
  },
  {
    serviceId: ServiceId.SearchConsole,
    server: ServerRequirement.None,
    signInMethods: [signIn(SignInMethod.Browser)],
  },
  {
    serviceId: ServiceId.Firebase,
    server: ServerRequirement.None,
    signInMethods: [signIn(SignInMethod.Browser)],
  },
];

let nextId = 0;

export function connection(
  serviceId: ServiceId,
  displayName: string,
  fields: Partial<Connection> = {},
): Connection {
  nextId += 1;
  return {
    id: `019b0000-0000-7000-8000-${String(nextId).padStart(12, "0")}`,
    serviceId,
    displayName,
    server:
      serviceId === ServiceId.Sentry
        ? { type: "region", region: Region.Us }
        : null,
    credentialState: "stored",
    signInMethod: SignInMethod.Token,
    access: null,
    notificationAccess: null,
    credentialRevision: "1",
    createdAtMs: 0,
    updatedAtMs: 0,
    ...fields,
  };
}

/** A successful answer of a service. */
export function fresh<T>(data: T): ServiceData<T> {
  return { data, fetchedAtMs: Date.now(), failure: null };
}

/** The last successful data after a failed request. */
export function stale<T>(
  data: T | null,
  code: string,
  fetchedAtMs = Date.now() - 3_600_000,
): ServiceData<T> {
  return {
    data,
    fetchedAtMs: data === null ? null : fetchedAtMs,
    failure: { code },
  };
}
