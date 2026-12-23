// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { encodeMessages, FrameDecoder } from "../codec.ts";
import {
  type DataFrame,
  DataFrameKind,
  DataFrameSchema,
} from "@delino/ownsand-protos/v1/data_frame_pb";
import type {
  DataChannelLike,
  PeerConnectionConfig,
  PeerConnectionConstructor,
  PeerConnectionLike,
  SessionDescriptionLike,
} from "../p2p/webrtc.ts";
import type { VirtualClock } from "./virtual-clock.ts";

type Listener = (event: unknown) => void;

class Emitter {
  readonly #listeners = new Map<string, Set<Listener>>();

  addEventListener(type: string, listener: Listener): void {
    let set = this.#listeners.get(type);
    if (!set) {
      set = new Set();
      this.#listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: Listener): void {
    this.#listeners.get(type)?.delete(listener);
  }

  emit(type: string, event: unknown = {}): void {
    for (const listener of [...(this.#listeners.get(type) ?? [])]) {
      listener(event);
    }
  }
}

/** The peer connection methods that a test can hold pending. */
export type HoldableMethod =
  "createOffer" | "setLocalDescription" | "setRemoteDescription";

/** The fake agent side of a data channel. */
export interface FakeAgentPeer {
  /** Sends a frame to the SDK. */
  send(frame: MessageInitShape<typeof DataFrameSchema>): void;
  /** Sends a session-end frame and closes the channel. */
  endSession(reason: number): void;
  /** Closes the channel without a session-end frame. */
  fail(): void;
  /** Emits a data channel error, then closes the channel (once). */
  failWithError(): void;
}

export type FakeAgent = (frame: DataFrame, peer: FakeAgentPeer) => void;

export interface FakeWebRtcOptions {
  /** Never open the data channel (an ICE failure). */
  neverOpen?: boolean;
  /** Virtual time that ICE gathering takes (default 100 ms). */
  gatherMs?: number;
  /**
   * Virtual time from `setRemoteDescription` to the open event (default
   * 50 ms). Zero opens the channel before `setRemoteDescription` resolves.
   */
  openDelayMs?: number;
  /** Opens the channel while the offer is created, before the answer. */
  openBeforeAnswer?: boolean;
  /**
   * Methods whose calls stay pending until `FakeWebRtc.release` for that
   * method. A released call then runs its normal behavior, so a test can model
   * a WebRTC stack that answers late, after the setup was cancelled.
   */
  hold?: readonly HoldableMethod[];
}

/** Test control over the send buffer of a fake data channel. */
export interface FakeChannelControl {
  /**
   * The channel state, such as `closed` after the connection closed. A test
   * sets it to model a channel that is closing before its close event.
   */
  readyState: string;
  /** The reported send buffer size; a test sets it to model back-pressure. */
  bufferedAmount: number;
  /**
   * Makes each send throw this error before the message is recorded, as an
   * `RTCDataChannel` does with an `OperationError`; undefined sends normally.
   */
  sendError: Error | undefined;
  /**
   * The number of sends on an open channel, including those that `sendError`
   * refused. A message that reached the fake peer is one that `afterSend` saw.
   */
  readonly sendAttempts: number;
  /** Runs after each message that the SDK sent, before the next one. */
  afterSend: (bytes: Uint8Array) => void;
  /**
   * Delivers `data` to the SDK as the `data` of a message event, as the agent
   * would. The fake agent always sends an `ArrayBuffer` of this realm; a test
   * uses this to send another binary type, a binary value of another realm or
   * a value that is not binary.
   */
  receive(data: unknown): void;
  /**
   * Makes `close()` end the channel without a `close` event. The WebRTC
   * specification says that closing the peer connection closes its channels
   * without the usual close procedure, so a real channel can skip the event.
   */
  suppressCloseEvent: boolean;
  /** Sets `bufferedAmount` and emits `bufferedamountlow`, as a drained buffer. */
  drain(bufferedAmount?: number): void;
}

/** Records of every fake peer connection. */
export interface FakeWebRtc {
  RTCPeerConnection: PeerConnectionConstructor;
  connections: {
    config: PeerConnectionConfig;
    label: string;
    ordered: boolean;
  }[];
  /** Frames that the SDK sent, in order. */
  frames: DataFrame[];
  peers: FakeAgentPeer[];
  /** One control per data channel, in creation order. */
  channels: FakeChannelControl[];
  /** The number of calls of `method` that wait for `release`. */
  held(method: HoldableMethod): number;
  /** Lets every held call of `method` continue, and the later ones too. */
  release(method: HoldableMethod): void;
  /**
   * Sets `iceConnectionState` of the latest peer connection and emits
   * `iceconnectionstatechange`, as a WebRTC stack does.
   */
  emitIceState(state: string): void;
  /** Peer connections that `close()` was called on. */
  closedConnections: number;
}

class FakeChannel
  extends Emitter
  implements DataChannelLike, FakeChannelControl
{
  readyState = "connecting";
  binaryType = "blob";
  bufferedAmount = 0;
  bufferedAmountLowThreshold = 0;
  readonly label: string;
  sendError: Error | undefined;
  sendAttempts = 0;
  suppressCloseEvent = false;
  onSend: (bytes: Uint8Array) => void = () => {};
  afterSend: (bytes: Uint8Array) => void = () => {};

  constructor(label: string) {
    super();
    this.label = label;
  }

  send(data: Uint8Array<ArrayBuffer>): void {
    if (this.readyState !== "open") throw new Error("channel not open");
    this.sendAttempts++;
    if (this.sendError !== undefined) throw this.sendError;
    this.onSend(data);
    this.afterSend(data);
  }

  receive(data: unknown): void {
    if (this.readyState === "open") this.emit("message", { data });
  }

  drain(bufferedAmount = 0): void {
    this.bufferedAmount = bufferedAmount;
    this.emit("bufferedamountlow");
  }

  close(): void {
    if (this.readyState === "closed") return;
    this.readyState = "closed";
    if (this.suppressCloseEvent) return;
    queueMicrotask(() => this.emit("close"));
  }
}

/** Builds a fake WebRTC implementation that talks to a fake agent. */
export function fakeWebRtc(
  clock: VirtualClock,
  agent: FakeAgent,
  options: FakeWebRtcOptions = {},
): FakeWebRtc {
  const record: FakeWebRtc = {
    RTCPeerConnection: undefined as never,
    connections: [],
    frames: [],
    peers: [],
    channels: [],
    closedConnections: 0,
    emitIceState: (state) => {
      const pc = latestConnection;
      if (pc === undefined) throw new Error("no peer connection");
      pc.iceConnectionState = state;
      pc.emit("iceconnectionstatechange");
    },
    held: (method) => holds.get(method)?.waiting ?? 0,
    release: (method) => {
      const hold = holds.get(method);
      if (hold !== undefined) {
        hold.released = true;
        hold.waiting = 0;
        hold.open();
      }
    },
  };
  const holds = new Map<
    HoldableMethod,
    {
      released: boolean;
      waiting: number;
      gate: Promise<void>;
      open: () => void;
    }
  >();
  for (const method of options.hold ?? []) {
    const { promise: gate, resolve: open } = Promise.withResolvers<void>();
    holds.set(method, { released: false, waiting: 0, gate, open });
  }
  /** Waits for the release of `method` when a test holds it. */
  const held = async (method: HoldableMethod): Promise<void> => {
    const hold = holds.get(method);
    if (hold !== undefined) {
      if (!hold.released) hold.waiting++;
      await hold.gate;
    }
  };
  let latestConnection:
    { iceConnectionState: string; emit(t: string): void } | undefined;
  class FakePeerConnection extends Emitter implements PeerConnectionLike {
    iceGatheringState = "new";
    iceConnectionState = "new";
    localDescription: SessionDescriptionLike | null = null;
    channel: FakeChannel | undefined;
    readonly #config: PeerConnectionConfig;

    constructor(config: PeerConnectionConfig) {
      super();
      this.#config = config;
      latestConnection = this;
    }

    createDataChannel(
      label: string,
      init: { ordered: boolean },
    ): DataChannelLike {
      const channel = new FakeChannel(label);
      this.channel = channel;
      record.channels.push(channel);
      record.connections.push({
        config: this.#config,
        label,
        ordered: init.ordered,
      });
      const decoder = new FrameDecoder();
      const peer: FakeAgentPeer = {
        send: (frame) => {
          for (const message of encodeMessages(
            create(DataFrameSchema, frame),
          )) {
            const copy = message.slice().buffer;
            queueMicrotask(() => {
              if (channel.readyState === "open") {
                channel.emit("message", { data: copy });
              }
            });
          }
        },
        endSession: (reason) => {
          peer.send({
            streamId: 1n,
            kind: DataFrameKind.SESSION_END,
            payload: { case: "sessionEnd", value: { reason } },
          });
          queueMicrotask(() => queueMicrotask(() => channel.close()));
        },
        fail: () => channel.close(),
        failWithError: () => {
          channel.emit("error");
          // close() is idempotent, so an error listener that already closed the
          // channel does not produce a second close event.
          channel.close();
        },
      };
      record.peers.push(peer);
      channel.onSend = (bytes) => {
        const { frames, error } = decoder.push(bytes);
        for (const frame of frames) {
          record.frames.push(frame);
          queueMicrotask(() => agent(frame, peer));
        }
        if (error !== undefined) {
          queueMicrotask(() => channel.close());
        }
      };
      return channel;
    }

    async createOffer(): Promise<SessionDescriptionLike> {
      await held("createOffer");
      if (options.openBeforeAnswer && !options.neverOpen && this.channel) {
        const channel = this.channel;
        queueMicrotask(() => {
          if (channel.readyState !== "connecting") return;
          channel.readyState = "open";
          channel.emit("open");
        });
      }
      return { type: "offer", sdp: "v=0 fake-offer" };
    }

    async setLocalDescription(d: SessionDescriptionLike): Promise<void> {
      await held("setLocalDescription");
      this.localDescription = d;
      this.iceGatheringState = "gathering";
      void clock.sleep(options.gatherMs ?? 100).then(() => {
        this.iceGatheringState = "complete";
        this.localDescription = {
          type: "offer",
          sdp: "v=0 fake-offer with candidates",
        };
        this.emit("icegatheringstatechange");
      });
    }

    async setRemoteDescription(): Promise<void> {
      await held("setRemoteDescription");
      if (options.neverOpen) return;
      const open = () => {
        if (this.channel && this.channel.readyState === "connecting") {
          this.channel.readyState = "open";
          this.channel.emit("open");
        }
      };
      const delay = options.openDelayMs ?? 50;
      if (delay === 0) {
        // A zero delay must not go through the virtual clock: a zero-length
        // timer still waits for the clock to advance, but the documented
        // contract is that the channel is open when this call resolves.
        open();
        return;
      }
      void clock.sleep(delay).then(open);
    }

    close(): void {
      record.closedConnections++;
      this.channel?.close();
    }
  }
  record.RTCPeerConnection = FakePeerConnection;
  return record;
}
