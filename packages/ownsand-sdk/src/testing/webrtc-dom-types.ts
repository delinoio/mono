// SPDX-License-Identifier: Apache-2.0
// Compile-time check that a standard DOM `RTCPeerConnection` constructor is
// assignable to the public WebRTC injection option. `pnpm typecheck` compiles
// this file with the DOM library. The file has no runtime behavior.
import type { OwnSandClientOptions } from "../client.ts";

type WebRtcOption = NonNullable<OwnSandClientOptions["webrtc"]>;

export const domConstructor: WebRtcOption = {
  RTCPeerConnection,
};
