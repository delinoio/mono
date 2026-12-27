// SPDX-License-Identifier: Apache-2.0
import { type Backend, ErrorCode } from "../ipc.ts";
type Args = Record<string, unknown>;
type Handler = (args: Args) => unknown;

/** The Rust shell of a test. A command without a handler rejects. */
export class FakeBackend implements Backend {
  readonly calls: { command: string; args: Args }[] = [];
  readonly #handlers = new Map<string, Handler>(
    Object.entries(this.#defaults()),
  );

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
      sand_status: () => ({ configured: true, session: null }),
      sand_console: () => null,
      sand_open_external: () => null,
      sand_sign_out: () => null,
      byoa_dirs_read: () => [],
      byoa_dirs_add: ({ path }) => [String(path)],
      byoa_dirs_remove: () => [],
      telemetry_read: () => ({
        answered: true,
        analytics: false,
        errorReports: false,
      }),
      telemetry_record: () => null,
      telemetry_report: () => null,
    };
  }
}
