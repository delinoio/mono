// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { appId, consoles, startIssuer, type ConsoleName } from "./issuer.ts";
import { enroll, stunAddress } from "./ownsand.ts";
import {
  listenForShutdown,
  Processes,
  reservePort,
  waitUntil,
} from "./process.ts";
import { runSuites } from "./suites.ts";

const root = resolve(import.meta.dirname, "../../..");
const fixtures = {
  accounts: null,
  ownsand: "accounts",
  sandrun: "accounts",
  sandcrew: "sandrun",
};
type Fixture = { env: Record<string, string>; users?: string };

async function settings(
  app: ConsoleName,
  issuer: string,
): Promise<NodeJS.ProcessEnv> {
  const key = randomBytes(32).toString("base64");
  switch (app) {
    case "accounts":
      return {
        LOGTO_MANAGEMENT_ENDPOINT: issuer,
        LOGTO_M2M_CLIENT_ID: "e2e",
        LOGTO_M2M_CLIENT_SECRET: "fixture",
        RESEND_API_KEY: "fixture",
        EMAIL_FROM: "billing@example.test",
        PADDLE_ENVIRONMENT: "sandbox",
        PADDLE_API_KEY: "fixture",
        PADDLE_WEBHOOK_SECRET: `pdl_ntfset_${key}`,
        PADDLE_SUBSCRIPTION_PRICE_ID: "pri_01h00000000000000000000000",
        PADDLE_TOP_UP_PRODUCT_ID: "pro_01h00000000000000000000000",
      };
    case "sandrun":
      return {
        LOGTO_M2M_CLIENT_ID: "sandrun",
        LOGTO_M2M_CLIENT_SECRET: "fixture",
        SANDCREW_CLIENT_ID: "sandcrew",
        LOGTO_TOKEN_ENDPOINT: `${issuer}/oidc/token`,
        SANDRUN_SECRET_KEYS: `fixture:${key}`,
        ALLOW_DIRECT_CLIENT_ADDRESS: "true",
        OWNSAND_API_ORIGIN: issuer,
      };
    case "sandcrew":
      return {
        SANDCREW_SECRET_KEYS: `fixture:${key}`,
        SANDRUN_M2M_CLIENT_ID: "e2e",
        SANDRUN_M2M_CLIENT_SECRET: "fixture",
        LOGTO_TOKEN_ENDPOINT: `${issuer}/oidc/token`,
        R2_BUCKET: "fixture",
        R2_ENDPOINT: issuer,
        R2_ACCESS_KEY_ID: "fixture",
        R2_SECRET_ACCESS_KEY: "fixture",
      };
    case "ownsand": {
      const stun = await stunAddress();
      return {
        ALLOW_DIRECT_CLIENT_ADDRESS: "true",
        ALLOW_TEST_RUNTIME_PLACEMENT: "true",
        LOG_LEVEL: "debug",
        STUN_ADDR: stun,
        STUN_URLS: `stun:${stun}`,
      };
    }
  }
}

async function run(
  processes: Processes,
  app: ConsoleName,
  args: string[],
  waitForPorts: () => Promise<void>,
) {
  const admin =
    process.env.E2E_TEST_DATABASE_URL ??
    process.env[`${app.toUpperCase()}_TEST_DATABASE_URL`];
  if (!admin)
    throw new Error(
      "Set E2E_TEST_DATABASE_URL to a Postgres URL whose user can create databases",
    );
  const { resources, signal } = processes;
  const dir = await mkdtemp(join(tmpdir(), `${app}-e2e-`));
  resources.defer(() => rm(dir, { recursive: true, force: true }));
  const fixture = fixtures[app];
  const sandboxes =
    app === "ownsand" &&
    (process.platform === "linux" ||
      (process.platform === "darwin" &&
        !!process.env.OWNSAND_VZ_TEST_KERNEL &&
        !!process.env.OWNSAND_VZ_TEST_ROOTFS));
  const targets = [
    "./servers/internal/dbfixture/cmd/e2e-db",
    `./servers/${app}-api/cmd/${app}-api`,
  ];
  if (fixture) targets.push(`./servers/${app}-api/e2e/fixtures/${fixture}`);
  if (sandboxes) targets.push("./cmds/ownsand-agent", "./cmds/ownsand-guest");
  await processes.start(
    "go",
    [
      "build",
      "-buildvcs=false",
      ...(app === "ownsand"
        ? ["-ldflags=-X main.useTestReleaseCatalog=1"]
        : []),
      "-o",
      `${dir}/`,
      ...targets,
    ],
    { mode: "command", cwd: root },
  ).closed;
  const base = { PATH: process.env.PATH, HOME: process.env.HOME, TMPDIR: dir };
  const databaseEnv = Object.fromEntries(
    Object.entries(process.env).filter(([key]) => key.startsWith("PG")),
  );
  const database = await processes.fixture<string>(join(dir, "e2e-db"), {
    ...base,
    ...databaseEnv,
    DATABASE_URL: admin,
  });
  const external: Fixture = fixture
    ? await processes.fixture<Fixture>(join(dir, fixture), base)
    : { env: {} };
  const { MACHINE_TOKEN, ...apiEnv } = external.env;
  const issuer = await startIssuer(
    resources,
    app,
    external.users,
    MACHINE_TOKEN,
  );
  const consolePort = await reservePort(resources);
  const api = await reservePort(resources);
  const env = {
    ...base,
    ...databaseEnv,
    ...apiEnv,
    ...(await settings(app, issuer.origin)),
    ADDR: new URL(api.origin).host,
    DATABASE_URL: database,
    CORS_ORIGINS: consolePort.origin,
    LOGTO_ISSUER: `${issuer.origin}/oidc`,
  };
  const reports = new Set<string>();
  let started = false;
  await waitForPorts();
  signal.throwIfAborted();
  await api.release();
  processes.start(join(dir, `${app}-api`), [], {
    mode: "service",
    env,
    onLog(event) {
      if (event.msg === "server_started" && event.addr === env.ADDR)
        started = true;
      if (
        event.msg === "agent_state_report" &&
        typeof event.device_id === "string"
      )
        reports.add(event.device_id);
    },
  });
  const ready = AbortSignal.any([signal, AbortSignal.timeout(60_000)]);
  await waitUntil(ready, async () => {
    if (!started) return false;
    const response = await fetch(`${api.origin}/healthz`, {
      signal: ready,
    }).catch(() => undefined);
    await response?.body?.cancel();
    return response?.status === 200;
  });
  const org = sandboxes
    ? await enroll(
        processes,
        dir,
        api.origin,
        await issuer.deviceOwner(),
        reports,
        base,
      )
    : undefined;
  await consolePort.release();
  const deadline = setTimeout(
    () =>
      processes.controller.abort(
        new Error("Browser suite exceeded eight minutes"),
      ),
    480_000,
  );
  resources.defer(() => clearTimeout(deadline));
  await processes.start(
    "pnpm",
    [
      "exec",
      "e2e",
      "run",
      "--config",
      "e2e-api.config.ts",
      "--reporter",
      "list,junit",
      ...args,
    ],
    {
      mode: "command",
      cwd:
        app === "accounts"
          ? join(root, "apps", app)
          : join(root, "apps", "console", "products", app),
      env: {
        ...base,
        TMPDIR: process.env.TMPDIR,
        CI: process.env.CI,
        PLAYWRIGHT_BROWSERS_PATH: process.env.PLAYWRIGHT_BROWSERS_PATH,
        E2E_TELEMETRY_DISABLED: "1",
        E2E_API_URL: api.origin,
        E2E_CONSOLE_URL: consolePort.origin,
        E2E_LOGTO_ENDPOINT: issuer.origin,
        E2E_LOGTO_APP_ID: appId,
        OWNSAND_E2E_ORG: org,
        OWNSAND_E2E_SANDBOXES: String(sandboxes),
      },
    },
  ).closed;
}

async function suite(
  app: ConsoleName,
  args: string[],
  waitForPorts: () => Promise<void>,
) {
  const processes = new Processes();
  const unlisten = listenForShutdown(processes.controller);
  try {
    try {
      console.log(`Running ${app} against its real API`);
      await run(processes, app, args, waitForPorts);
    } catch (error) {
      throw processes.signal.reason ?? error;
    } finally {
      await processes.resources.disposeAsync();
    }
    processes.signal.throwIfAborted();
  } finally {
    unlisten();
  }
}

const [selected, ...args] = process.argv.slice(2);
const apps = consoles.filter((app) =>
  selected === "console" ? app !== "accounts" : !selected || selected === app,
);
if (!apps.length)
  throw new Error(`Expected one of: console, ${consoles.join(", ")}`);
await runSuites(apps, (app, waitForPorts) => suite(app, args, waitForPorts));
