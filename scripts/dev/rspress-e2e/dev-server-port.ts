// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
import { createServer, type Server } from "node:net";
import { setTimeout as delay } from "node:timers/promises";
import { expect } from "e2e";
import { rspressBin } from "./rspress-bin.ts";

// Fixed-port tests of the development servers of the two Rspress sites, which
// keep the same `strictPort` configuration.
//
// The repository root, which resolves the imports of this directory, does not
// depend on `@e2e-dev/web`, so each suite passes its own `describe` and `test`.
interface SuiteRegistrar {
  describe: (name: string, body: () => void) => unknown;
  test: (name: string, body: () => Promise<void> | void) => unknown;
}

const LOOPBACK_HOST = "127.0.0.1";
const BIND_TIMEOUT_MS = 1_000;
const BIND_RETRY_MS = 50;
const EXIT_TIMEOUT_MS = 60_000;

interface DevServerResult {
  exitCode: number | null;
  output: string;
}

const listen = (port: number): Promise<Server> =>
  new Promise((resolve, reject) => {
    const holder = createServer();
    holder.once("error", reject);
    holder.listen(port, LOOPBACK_HOST, () => {
      holder.off("error", reject);
      resolve(holder);
    });
  });

interface OccupyDependencies {
  listen: (port: number) => Promise<Server>;
  now: () => number;
  sleep: (milliseconds: number) => Promise<void>;
}

const defaultOccupyDependencies: OccupyDependencies = {
  listen,
  now: () => performance.now(),
  sleep: (milliseconds) => delay(milliseconds),
};

// The fixture must hold the port itself because an unrelated listener can
// close at any time before Rspress tries to bind. The dependencies are
// injectable so the retry window can be tested without real time or ports.
const occupy = async (
  port: number,
  dependencies: OccupyDependencies = defaultOccupyDependencies,
): Promise<Server> => {
  const deadline = dependencies.now() + BIND_TIMEOUT_MS;
  while (true) {
    try {
      return await dependencies.listen(port);
    } catch (error) {
      if (
        port === 0 ||
        !(error instanceof Error) ||
        !("code" in error) ||
        error.code !== "EADDRINUSE"
      ) {
        throw error;
      }
      const remaining = deadline - dependencies.now();
      // Throw only after a bind attempt that happened at or after the
      // deadline failed. A delay that ends at the deadline is followed by one
      // more attempt, because the port can be freed during that last delay.
      if (remaining <= 0) {
        throw new Error(
          `Could not bind the test listener to ${LOOPBACK_HOST}:${port} within ${BIND_TIMEOUT_MS} ms`,
          {
            cause: error,
          },
        );
      }
      await dependencies.sleep(Math.min(BIND_RETRY_MS, remaining));
    }
  }
};

const release = (holder: Server): Promise<void> =>
  new Promise((resolve) => {
    holder.close(() => resolve());
  });

// The host variables the e2e runner passes to the app command: `PATH`, `HOME`
// and the temporary-directory variables. The child gets only these, so a
// variable such as `PORTLESS_URL` or `PORT` in the parent environment cannot
// make `rspress.config.ts` select another port than the one under test.
const HOST_ENV_NAMES = ["PATH", "HOME", "TMPDIR", "TMP", "TEMP"] as const;

const hostEnv = (): NodeJS.ProcessEnv => {
  const env: NodeJS.ProcessEnv = {};
  for (const name of HOST_ENV_NAMES) {
    const value = process.env[name];
    if (value !== undefined) {
      env[name] = value;
    }
  }
  return env;
};

// Wait for close even after a timeout or spawn error so the caller can keep
// its listener open until the child has terminated and its output is drained.
const runDevServer = (
  appDirectory: string,
  args: string[],
): Promise<DevServerResult> =>
  new Promise((resolve, reject) => {
    const child = spawn(
      process.execPath,
      [rspressBin(appDirectory), "dev", ...args],
      {
        cwd: appDirectory,
        env: hostEnv(),
        shell: false,
        stdio: ["ignore", "pipe", "pipe"],
      },
    );
    let output = "";
    let timedOut = false;
    let childError: Error | undefined;
    child.stdout.on("data", (chunk: Buffer) => (output += chunk.toString()));
    child.stderr.on("data", (chunk: Buffer) => (output += chunk.toString()));
    const timer = setTimeout(() => {
      timedOut = true;
      child.kill("SIGKILL");
    }, EXIT_TIMEOUT_MS);
    child.once("error", (error) => {
      childError = error;
    });
    child.once("close", (exitCode) => {
      clearTimeout(timer);
      if (timedOut) {
        reject(
          new Error(`rspress dev did not exit within ${EXIT_TIMEOUT_MS} ms`, {
            cause: output,
          }),
        );
        return;
      }
      if (childError) {
        reject(childError);
        return;
      }
      resolve({ exitCode, output });
    });
  });

// Under `strictPort`, Rsbuild 2.3.10 (the version that `@rspress/core` 2.1.6
// uses here) throws `Port <n> is occupied` on the first `EADDRINUSE` and does
// not try the next port. The message is the same whether the next port is free
// or busy. The ` is occupied` suffix also delimits the port number, so the
// message for port 40000 does not match port 4000.
const reportsPortConflict = (output: string, port: number): boolean =>
  output.includes(`Port ${port} is occupied`);

export function defineDevServerPortSuite({
  describe,
  test,
  fixedPort,
  appDirectory,
}: {
  describe: SuiteRegistrar["describe"];
  test: SuiteRegistrar["test"];
  // The fixed development port that the app's `rspress.config.ts` declares.
  fixedPort: number;
  appDirectory: string;
}): void {
  describe("development server port", () => {
    test("exits on a conflict at the fixed port instead of moving to another port", async () => {
      // No `--port` flag: the port comes from `rspress.config.ts`, so this also
      // checks the fixed value. The e2e runner itself passes an explicit port.
      const holder = await occupy(fixedPort);
      try {
        const result = await runDevServer(appDirectory, []);

        expect(result.exitCode).not.toBe(null);
        expect(result.exitCode).not.toBe(0);
        expect(reportsPortConflict(result.output, fixedPort)).toBe(true);
        expect(result.output).not.toContain("Local:");
      } finally {
        await release(holder);
      }
    });

    test("exits on a conflict at an explicit port", async () => {
      // `strictPort` stays in force when a flag selects the port, which is how
      // the runner starts the server on a free port.
      const holder = await occupy(0);
      try {
        const address = holder.address();
        if (address === null || typeof address !== "object") {
          throw new Error("the port holder has no address");
        }

        const result = await runDevServer(appDirectory, [
          "--host",
          LOOPBACK_HOST,
          "--port",
          String(address.port),
        ]);

        expect(result.exitCode).not.toBe(null);
        expect(result.exitCode).not.toBe(0);
        expect(reportsPortConflict(result.output, address.port)).toBe(true);
        expect(result.output).not.toContain("Local:");
      } finally {
        await release(holder);
      }
    });
  });

  describe("port conflict message", () => {
    test("accepts the occupied-port message", () => {
      expect(
        reportsPortConflict(
          "Error: [rsbuild:server] Port 4000 is occupied, please choose another one.",
          4000,
        ),
      ).toBe(true);
    });

    test("rejects a longer port that starts with the expected port", () => {
      expect(
        reportsPortConflict(
          "Error: [rsbuild:server] Port 40000 is occupied, please choose another one.",
          4000,
        ),
      ).toBe(false);
    });

    test("rejects another port and a non-strict attempt count", () => {
      expect(
        reportsPortConflict(
          "Error: [rsbuild:server] Port 4001 is occupied, please choose another one.",
          4000,
        ),
      ).toBe(false);
      expect(
        reportsPortConflict(
          "Error: [rsbuild:server] Failed to find an available port after 21 attempts, starting from 4000.",
          4000,
        ),
      ).toBe(false);
      expect(reportsPortConflict("Local: http://127.0.0.1:4001/", 4000)).toBe(
        false,
      );
    });
  });

  describe("test listener binding", () => {
    const inUse = (): Error =>
      Object.assign(new Error("address in use"), { code: "EADDRINUSE" });

    // A fake clock that only the injected sleep advances.
    const fakeClock = () => {
      let current = 0;
      return {
        now: () => current,
        sleep: async (milliseconds: number) => {
          current += milliseconds;
        },
      };
    };

    test("binds when the port is released during the final delay", async () => {
      const clock = fakeClock();
      const holder = {} as Server;
      let attempts = 0;
      const result = await occupy(fixedPort, {
        ...clock,
        listen: async () => {
          attempts += 1;
          // The port stays held until the clock reaches the deadline, so only
          // the attempt after the final delay can succeed.
          if (clock.now() < BIND_TIMEOUT_MS) {
            throw inUse();
          }
          return holder;
        },
      });

      expect(result).toBe(holder);
      expect(clock.now()).toBe(BIND_TIMEOUT_MS);
      expect(attempts).toBe(BIND_TIMEOUT_MS / BIND_RETRY_MS + 1);
    });

    test("fails with the bind error when the port is held for the whole window", async () => {
      const clock = fakeClock();
      const lastError = inUse();
      let attempts = 0;
      let thrown: unknown;
      try {
        await occupy(fixedPort, {
          ...clock,
          listen: async () => {
            attempts += 1;
            throw lastError;
          },
        });
      } catch (error) {
        thrown = error;
      }

      expect(thrown instanceof Error).toBe(true);
      expect((thrown as Error).message).toBe(
        `Could not bind the test listener to ${LOOPBACK_HOST}:${fixedPort} within ${BIND_TIMEOUT_MS} ms`,
      );
      expect((thrown as Error).cause).toBe(lastError);
      expect(clock.now()).toBe(BIND_TIMEOUT_MS);
      expect(attempts).toBe(BIND_TIMEOUT_MS / BIND_RETRY_MS + 1);
    });
  });
}
