// SPDX-License-Identifier: Apache-2.0
//
// End-to-end test of the TypeScript SDK against a real control plane and a
// real device agent over the relay. It runs only when the OwnSand
// end-to-end suite (servers/ownsand-api/e2e) starts it and sets the
// OWNSAND_E2E_* variables below; otherwise it is skipped.
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { systemClock } from "./clock.ts";
import {
  BaseImage,
  BillingReason,
  billingReasonOf,
  DataPathTransport,
  ExecEventType,
  ExecResultKind,
  isBillingError,
  NetworkMode,
  OwnSandClient,
  SandboxState,
} from "./index.ts";
import {
  BillingControlStatus,
  CLEANUP_STEP_TIMEOUT_MS,
  createSandboxWithinBudget,
  trackSnapshotCleanup,
  transitionBilling,
  waitForSandboxStartup,
  waitForSnapshotReady,
  withBillingCleanup,
  withCleanup,
} from "./testing/e2e-support.ts";
import { expectCleanExit } from "./testing/exec-assert.ts";
import { MarkerOffsetFinder } from "./testing/marker-offset.ts";

const env = process.env;
const apiUrl = env.OWNSAND_E2E_API_URL ?? "";
const apiKey = env.OWNSAND_E2E_API_KEY ?? "";
const org = env.OWNSAND_E2E_ORG ?? "";
const enabled = apiUrl !== "" && apiKey !== "" && org !== "";
// The billing control endpoint of the end-to-end suite. It changes the
// billing status of the organization through the fake delino-accounts.
const billingUrl = env.OWNSAND_E2E_BILLING_URL ?? "";

const TEST_TIMEOUT_MS = 180_000;
// Leave time for all three cleanup steps and for Rstest to report the result.
const BODY_BUDGET_MS = TEST_TIMEOUT_MS - 3 * CLEANUP_STEP_TIMEOUT_MS - 5_000;
const SNAPSHOT_TIMEOUT_MS = 60_000;
const cleanupOptions = {
  stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS,
  onCleanupError: (error: unknown) =>
    process.stderr.write(`cleanup failed: ${String(error)}\n`),
};

const decoder = new TextDecoder();

/**
 * Creates the sandbox of a fixture inside the body deadline. The create call
 * gets the body signal. If its outcome is uncertain, the recovery looks the
 * sandbox up by the original request and deletes only a confirmed one.
 */
function createFixtureSandbox(client: OwnSandClient, bodyDeadline: number) {
  return createSandboxWithinBudget({
    create: (signal, onRequest) =>
      client.createSandbox({
        source: { baseImage: BaseImage.LINUX },
        resources: { vcpuCount: 1, memoryMib: 512, diskGib: 1 },
        idleTtl: 30 * 60_000,
        maxTtl: 2 * 60 * 60_000,
        network: NetworkMode.NONE,
        signal,
        onCreateRequest: onRequest,
      }),
    lookup: async (createRequest, signal) => {
      const { sandbox } = await client.sandboxes.getSandboxByCreateRequest(
        { createRequest },
        { signal },
      );
      if (sandbox === undefined) throw new Error("response has no sandbox");
      return sandbox;
    },
    remove: (sandboxId, signal) =>
      client.sandboxes.deleteSandbox(
        { organizationId: org, sandboxId },
        { signal },
      ),
    bodyDeadline,
    lookupBudgetMs: CLEANUP_STEP_TIMEOUT_MS,
    deleteBudgetMs: CLEANUP_STEP_TIMEOUT_MS,
    onCleanupError: cleanupOptions.onCleanupError,
  });
}

function required<T>(value: T | undefined): T {
  if (value === undefined) throw new Error("response has no snapshot");
  return value;
}

function randomBytes(n: number): Uint8Array {
  const out = new Uint8Array(n);
  for (let i = 0; i < n; i += 65536) {
    crypto.getRandomValues(out.subarray(i, Math.min(n, i + 65536)));
  }
  return out;
}

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a.length === b.length && a.every((v, i) => v === b[i]);
}

const AUTHORIZE_RELAY_PATH = `/${DataPathService.typeName}/${DataPathService.method.authorizeRelay.name}`;
const RELAY_SERVICE_PREFIX = `/${RelayService.typeName}/`;

/** Counts the API requests of a client by URL path. */
class RequestCounter {
  readonly #paths: string[] = [];

  readonly fetch: typeof globalThis.fetch = (input, init) => {
    const url =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.href
          : input.url;
    this.#paths.push(new URL(url).pathname);
    return globalThis.fetch(input, init);
  };

  /** Forgets the requests counted so far. */
  reset(): void {
    this.#paths.length = 0;
  }

  /** The number of requests whose path starts with the prefix. */
  count(prefix: string): number {
    return this.#paths.filter((path) => path.startsWith(prefix)).length;
  }
}

/**
 * Runs a relay operation of a suspended organization and checks that it
 * fails at once with the terminal billing error: one rejected
 * `AuthorizeRelay` and no retry and no relay call.
 */
async function expectSuspended(
  requests: RequestCounter,
  operation: () => Promise<unknown>,
): Promise<void> {
  requests.reset();
  let caught: unknown;
  try {
    await operation();
  } catch (error) {
    caught = error;
  }
  expect(caught).toBeInstanceOf(ConnectError);
  expect((caught as ConnectError).code).toBe(Code.ResourceExhausted);
  expect(billingReasonOf(caught)).toBe(BillingReason.SUSPENDED);
  expect(isBillingError(caught)).toBe(true);
  expect((caught as ConnectError).message).toContain(
    "https://accounts.delino.io",
  );
  expect(requests.count(AUTHORIZE_RELAY_PATH)).toBe(1);
  expect(requests.count(RELAY_SERVICE_PREFIX)).toBe(0);
}

(enabled ? describe : describe.skip)(
  "OwnSand TypeScript SDK end to end",
  () => {
    test(
      "runs the sandbox lifecycle over the relay",
      async () => {
        const bodyDeadline = systemClock.now() + BODY_BUDGET_MS;
        const client = new OwnSandClient({
          origin: apiUrl,
          apiKey,
          organizationId: org,
          transport: DataPathTransport.RELAY,
          webrtc: false,
          env: {},
        });
        const sandbox = await createFixtureSandbox(client, bodyDeadline);
        // The cleanup deletes the snapshot also when its poll fails or
        // times out. If the create reply is lost, it lists the snapshots of
        // this sandbox and deletes them.
        const snapshot = trackSnapshotCleanup({
          sandboxId: sandbox.sandboxId,
          list: (pageToken, signal) =>
            client.snapshots.listSnapshots(
              {
                organizationId: org,
                sandboxId: sandbox.sandboxId,
                pageToken,
              },
              { signal },
            ),
          remove: (snapshotId, signal) =>
            client.snapshots.deleteSnapshot(
              { organizationId: org, snapshotId },
              { signal },
            ),
        });
        await withCleanup(
          async (body) => {
            const { signal, checkDeadline } = body;
            await waitForSandboxStartup(sandbox, { body });
            checkDeadline();

            const run = await sandbox.run({
              command: ["/bin/sh", "-c", "echo out; echo err >&2; exit 4"],
              signal,
            });
            checkDeadline();
            expect(decoder.decode(run.stdout)).toBe("out\n");
            expect(decoder.decode(run.stderr)).toBe("err\n");
            expect(run.result.kind).toBe(ExecResultKind.Exited);
            if (run.result.kind === ExecResultKind.Exited) {
              expect(run.result.exitCode).toBe(4n);
            }

            // The process runtime's guest paths are host paths below the
            // sandbox root, which is the exec working directory. In a VM
            // guest the working directory is "/", so root is empty there.
            const pwd = await sandbox.run({ command: ["/bin/pwd"], signal });
            checkDeadline();
            const dir = decoder.decode(pwd.stdout).trim();
            expect(dir.startsWith("/")).toBe(true);
            const root = dir.replace(/\/$/, "");

            const data = randomBytes(2 * 1024 * 1024 + 4321);
            await sandbox.writeFile(`${root}/ts.bin`, data, { signal });
            checkDeadline();
            const read = await sandbox.readFileBytes(`${root}/ts.bin`, {
              signal,
            });
            checkDeadline();
            expect(sameBytes(read, data)).toBe(true);

            // Detach after the first output, then attach from its offset.
            const handle = sandbox.exec({
              command: ["/bin/sh", "-c", "echo one; sleep 2; echo two; exit 3"],
              signal,
            });
            // A stdout event is a buffered read: it can hold both lines, or
            // end inside "one\n". Find the end of the first marker in the
            // concatenated bytes and attach from that byte offset.
            const finder = new MarkerOffsetFinder("one\n");
            let markerEnd: number | undefined;
            for await (const event of handle) {
              checkDeadline();
              if (event.type === ExecEventType.Stdout) {
                markerEnd = finder.push(event.data);
                if (markerEnd !== undefined) {
                  break;
                }
              }
            }
            checkDeadline();
            expect(markerEnd).toBeDefined();
            const attached = sandbox.attachExec(handle.execId, {
              stdoutOffset: BigInt(markerEnd ?? 0),
              signal,
            });
            let rest = "";
            for await (const event of attached) {
              checkDeadline();
              if (event.type === ExecEventType.Stdout) {
                rest += decoder.decode(event.data);
              }
            }
            checkDeadline();
            const result = await attached.wait();
            checkDeadline();
            expect(rest).toBe("two\n");
            expect(result.kind).toBe(ExecResultKind.Exited);
            if (result.kind === ExecResultKind.Exited) {
              expect(result.exitCode).toBe(3n);
            }

            expect((await sandbox.pause(signal)).state).toBe(
              SandboxState.PAUSED,
            );
            checkDeadline();
            expect((await sandbox.resume(signal)).state).toBe(
              SandboxState.RUNNING,
            );
            checkDeadline();

            await waitForSnapshotReady(
              (snapshotSignal) => {
                checkDeadline();
                return client.snapshots
                  .getSnapshot(
                    { organizationId: org, snapshotId: snapshot.snapshotId() },
                    { signal: snapshotSignal },
                  )
                  .then((res) => required(res.snapshot));
              },
              {
                timeoutMs: SNAPSHOT_TIMEOUT_MS,
                pollMs: 200,
                signal,
                creation: snapshot.creation((snapshotSignal) =>
                  sandbox.snapshot(snapshotSignal),
                ),
              },
            );
          },
          [
            snapshot.cleanup,
            async (signal) => {
              const deleted = await sandbox.delete(signal);
              expect([SandboxState.DELETING, SandboxState.DELETED]).toContain(
                deleted.state,
              );
            },
            // Runs even when the delete failed, so the handle never leaks.
            () => sandbox.close(),
          ],
          { ...cleanupOptions, bodyDeadline },
        );
      },
      TEST_TIMEOUT_MS,
    );

    (billingUrl === "" ? test.skip : test)(
      "ends relay operations of a suspended organization without a retry",
      async () => {
        const bodyDeadline = systemClock.now() + BODY_BUDGET_MS;
        const requests = new RequestCounter();
        const client = new OwnSandClient({
          origin: apiUrl,
          apiKey,
          organizationId: org,
          transport: DataPathTransport.RELAY,
          webrtc: false,
          fetch: requests.fetch,
          env: {},
        });
        const sandbox = await createFixtureSandbox(client, bodyDeadline);
        await withBillingCleanup(
          async (body) => {
            const { signal, checkDeadline } = body;
            await waitForSandboxStartup(sandbox, { body });
            checkDeadline();
            const pwd = await sandbox.run({ command: ["/bin/pwd"], signal });
            checkDeadline();
            const root = decoder.decode(pwd.stdout).trim().replace(/\/$/, "");
            const path = `${root}/billing.bin`;
            const data = randomBytes(4096);
            await sandbox.writeFile(path, data, { signal });
            checkDeadline();

            // The suspension pauses the running sandbox and rejects the data
            // path. Each relay operation ends with its first AuthorizeRelay.
            await transitionBilling(
              sandbox,
              billingUrl,
              BillingControlStatus.Suspended,
              { body },
            );
            checkDeadline();
            await expectSuspended(requests, () =>
              sandbox.run({ command: ["/bin/echo", "suspended"], signal }),
            );
            checkDeadline();
            await expectSuspended(requests, () =>
              sandbox.readFileBytes(path, { signal }),
            );
            checkDeadline();

            // The recovery resumes the sandbox that billing paused, and the
            // same operations work again.
            await transitionBilling(
              sandbox,
              billingUrl,
              BillingControlStatus.Allowed,
              { body },
            );
            checkDeadline();
            const run = await sandbox.run({
              command: ["/bin/echo", "recovered"],
              signal,
            });
            checkDeadline();
            expect(decoder.decode(run.stdout)).toBe("recovered\n");
            expectCleanExit(run.result);
            expect(
              sameBytes(await sandbox.readFileBytes(path, { signal }), data),
            ).toBe(true);
          },
          billingUrl,
          sandbox,
          { ...cleanupOptions, bodyDeadline },
        );
      },
      TEST_TIMEOUT_MS,
    );
  },
);
