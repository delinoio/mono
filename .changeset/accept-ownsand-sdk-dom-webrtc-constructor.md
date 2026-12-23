---
"ownsand-sdk": patch
---

Accept a standard DOM `RTCPeerConnection` constructor in the `webrtc` client option. The `send` signature of the data channel type now takes an `ArrayBuffer`-backed `Uint8Array`, and the session description type uses the W3C `RTCSdpType` values.
