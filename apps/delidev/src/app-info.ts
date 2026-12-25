// SPDX-License-Identifier: Apache-2.0
import { call } from "./ipc.ts";

// Mirrors `WebviewRuntime` in `src-tauri/src/app_info.rs`.
export enum WebviewRuntime {
  Cef = "cef",
  Wry = "wry",
}

// Mirrors `PlatformFamily` in `src-tauri/src/app_info.rs`.
export enum PlatformFamily {
  Desktop = "desktop",
  Mobile = "mobile",
}

// Mirrors `AppInfo` in `src-tauri/src/app_info.rs`.
export interface AppInfo {
  version: string;
  runtime: WebviewRuntime;
  platform: PlatformFamily;
  os: string;
}

export function loadAppInfo(): Promise<AppInfo> {
  return call<AppInfo>("app_info");
}
