// SPDX-License-Identifier: Apache-2.0

/**
 * Results of the commands, as docs/apps-delidev-services-contract.md defines
 * them. Enum values can grow, so a screen handles a value that it does not
 * know.
 */
import type { CommandFailure } from "./ipc.ts";

export enum ServiceId {
  Sentry = "sentry",
  Glitchtip = "glitchtip",
  Grafana = "grafana",
  Cloudflare = "cloudflare",
  Posthog = "posthog",
  Supabase = "supabase",
  SearchConsole = "search_console",
  Firebase = "firebase",
}

export enum SignInMethod {
  Token = "token",
  Browser = "browser",
  DeviceAuthorization = "device-authorization",
}

export enum ServerRequirement {
  None = "none",
  Region = "region",
  Url = "url",
  RegionOrUrl = "region-or-url",
}

export enum Region {
  Us = "us",
  Eu = "eu",
}

export enum Access {
  Read = "read",
  ReadWrite = "read-write",
}

export enum VaultState {
  Ready = "ready",
  Damaged = "damaged",
  KeyMissing = "key-missing",
  UnsupportedVersion = "unsupported-version",
  SecureStorageUnavailable = "secure-storage-unavailable",
  StorageFailed = "storage-failed",
}

export type Server =
  | { type: "region"; region: Region }
  | { type: "url"; url: string; acceptInsecureHttp: boolean };

export interface ServiceInfo {
  serviceId: ServiceId;
  server: ServerRequirement;
  signInMethods: { method: SignInMethod; available: boolean }[];
}

export interface Connection {
  id: string;
  serviceId: ServiceId;
  displayName: string;
  server: Server | null;
  credentialState: "stored" | "missing";
  signInMethod: SignInMethod | null;
  access: Access | null;
  notificationAccess: boolean | null;
  /** Changes with the credential. It has no other meaning. */
  credentialRevision: string | null;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface SignIn {
  id: string;
  method: SignInMethod;
  userCode: string | null;
  expiresAtMs: number;
}

/** Data of a service, or the last successful data and the failure. */
export interface ServiceData<T> {
  data: T | null;
  fetchedAtMs: number | null;
  failure: CommandFailure | null;
}

export interface Page<T> {
  items: T[];
  nextPage: number | null;
}
