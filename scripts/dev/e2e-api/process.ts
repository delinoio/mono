// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer } from "node:net";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";

export function listenForShutdown(controller: AbortController) {
  const signals: NodeJS.Signals[] = ["SIGINT", "SIGTERM"];
  if (process.platform !== "win32") signals.push("SIGHUP");
  const stop = () => controller.abort(new Error("Interrupted"));
  // A closed terminal can report write errors while cleanup is still running.
  // Abort on the first failure and preserve that reason throughout cleanup.
  const outputError = (error: Error) => controller.abort(error);
  for (const signal of signals) process.on(signal, stop);
  process.stdout.on("error", outputError);
  process.stderr.on("error", outputError);
  return () => {
    for (const signal of signals) process.off(signal, stop);
    process.stdout.off("error", outputError);
    process.stderr.off("error", outputError);
  };
}

export async function reservePort(resources: AsyncDisposableStack) {
  const server = createServer((socket) => socket.destroy());
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const release = async () => {
    if (server.listening) await server[Symbol.asyncDispose]();
  };
  resources.defer(release);
  const address = server.address();
  if (!address || typeof address === "string")
    throw new Error("No TCP address");
  return { origin: `http://127.0.0.1:${address.port}`, release };
}

export async function waitUntil(
  signal: AbortSignal,
  ready: () => Promise<boolean>,
) {
  for (;;) {
    signal.throwIfAborted();
    if (await ready()) return;
    await delay(150, undefined, { signal });
  }
}

export class Processes {
  readonly resources = new AsyncDisposableStack();
  readonly controller = new AbortController();
  readonly signal = this.controller.signal;

  start(
    command: string,
    args: string[],
    options: {
      cwd?: string;
      env?: NodeJS.ProcessEnv;
      mode: "fixture" | "service" | "command";
      input?: string;
      onLog?: (event: Record<string, unknown>) => void;
    },
  ) {
    this.signal.throwIfAborted();
    const { mode, cwd, env, input, onLog } = options;
    const child = spawn(command, args, {
      cwd,
      env,
      detached: true,
      stdio: [
        "pipe",
        mode === "fixture" || onLog ? "pipe" : "inherit",
        onLog ? "pipe" : "inherit",
      ],
    });
    if (onLog) {
      for (const input of [child.stdout!, child.stderr!]) {
        createInterface({ input }).on("line", (line) => {
          let event;
          try {
            event = JSON.parse(line);
          } catch {
            console.error(line);
            return;
          }
          if (event && typeof event === "object") onLog(event);
          if (process.env.E2E_API_LOGS === "1" || event?.level === "ERROR")
            console.error(line);
        });
      }
    }
    const closed = once(child, "close").then(([code, signal]) => {
      if (code !== 0)
        throw new Error(`${command} exited with ${signal ?? code}`);
    });
    let stopping = false;
    const fail = (error: Error) => {
      if (!stopping) this.controller.abort(error);
    };
    child.stdin!.on("error", fail);
    closed.then(() => {
      if (mode !== "command")
        fail(new Error(`${command} stopped unexpectedly`));
    }, fail);
    if (mode !== "fixture") child.stdin!.end(input);
    this.resources.defer(async () => {
      stopping = true;
      if (!child.pid || child.exitCode !== null || child.signalCode !== null)
        return;
      const kill = (signal: NodeJS.Signals) => {
        try {
          process.kill(-child.pid!, signal);
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== "ESRCH") throw error;
        }
      };
      if (mode === "fixture") child.stdin!.end();
      else kill("SIGTERM");
      const force = setTimeout(
        () => kill("SIGKILL"),
        mode === "fixture" ? 65_000 : 5000,
      );
      try {
        await closed;
      } catch (error) {
        if (mode === "fixture") throw error;
      } finally {
        clearTimeout(force);
      }
    });
    if (mode !== "command") return { closed, child };
    const interrupted = once(this.signal, "abort").then(() =>
      this.signal.throwIfAborted(),
    );
    return { closed: Promise.race([closed, interrupted]), child };
  }

  async fixture<Result>(binary: string, env: NodeJS.ProcessEnv) {
    const { child } = this.start(binary, [], { mode: "fixture", env });
    const lines = createInterface({ input: child.stdout! });
    const [line] = await once(lines, "line", {
      signal: AbortSignal.any([this.signal, AbortSignal.timeout(45_000)]),
    });
    return JSON.parse(line) as Result;
  }
}
