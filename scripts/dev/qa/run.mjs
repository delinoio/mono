// SPDX-License-Identifier: Apache-2.0
import { execFileSync, fork, spawnSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:net";
import { setTimeout as delay } from "node:timers/promises";
import * as nodeUtil from "node:util";
import { resolve } from "node:path";
import scenarios from "../../../apps/console/e2e/scenarios.json" with { type: "json" };
import { isWorkspaceCli } from "../../ci/workspace-node.mjs";
import { configure, products, root } from "./stack.mjs";
import { installMobile } from "./mobile.mjs";
import { createReport } from "./report.mjs";

const base = resolve(
  root,
  root.includes("/.t3/worktrees/") ? ".t3-tmp/qa" : "apps/console/.e2e/qa",
);
const dir = resolve(base, "active");
const state = resolve(dir, "state.json");
const appDir = resolve(root, "apps/console");
const stop = new AbortController();
const load = () => JSON.parse(readFileSync(state, "utf8"));
const compose = (args, input) =>
  execFileSync(
    "docker",
    [
      "compose",
      "--env-file",
      "/dev/null",
      "-p",
      load().project,
      "-f",
      resolve(dir, "compose.json"),
      ...args,
    ],
    { cwd: dir, input, stdio: ["pipe", input ? "pipe" : "inherit", "inherit"] },
  );
function sql(statement) {
  compose(
    [
      "exec",
      "-T",
      "db",
      "psql",
      "-X",
      "-U",
      "postgres",
      "-v",
      "ON_ERROR_STOP=1",
      "logto",
    ],
    statement,
  );
}
function down() {
  if (existsSync(state)) compose(["down", "-v", "--remove-orphans"]);
  rmSync(dir, { recursive: true, force: true });
}
async function up() {
  if (existsSync(dir))
    throw new Error("Run qa:reset to replace the current QA stack.");
  mkdirSync(base, { recursive: true, mode: 0o700 });
  mkdirSync(dir, { mode: 0o700 });
  try {
    const server = createServer();
    await new Promise((ok, fail) =>
      server.once("error", fail).listen(0, "127.0.0.1", ok),
    );
    const { port } = server.address();
    await new Promise((ok) => server.close(ok));
    const config = configure(dir, port);
    const project = "delinoqa" + randomBytes(6).toString("hex");
    writeFileSync(state, JSON.stringify({ ...config, project }));
    compose(["up", "-d", "--wait", "db"]);
    sql(
      config.services.map((name) => "CREATE DATABASE " + name + ";").join("\n"),
    );
    compose([
      "run",
      "--rm",
      "--no-deps",
      "--entrypoint",
      "npm",
      "logto",
      "run",
      "cli",
      "db",
      "seed",
      "--",
      "--dapc",
    ]);
    provision();
    await ready();
    execFileSync(process.execPath, ["e2e/seed.ts", dir], {
      cwd: appDir,
      env: { ...process.env, E2E_TELEMETRY_DISABLED: "1" },
      stdio: "inherit",
    });
    stop.signal.throwIfAborted();
    console.log("Local console ready", config.console);
  } catch (error) {
    if (existsSync(state)) down();
    else rmSync(dir, { recursive: true, force: true });
    throw error;
  }
}
async function ready() {
  const { port, services } = load();
  const hosts = {
    console: "/",
    accounts: "/",
    identity: "/oidc/.well-known/openid-configuration",
    ...Object.fromEntries(services.map((name) => [name + "-api", "/healthz"])),
  };
  for (const [name, path] of Object.entries(hosts)) {
    const host = name + ".qa.test";
    const until = Date.now() + 45000;
    while (true) {
      stop.signal.throwIfAborted();
      const res = spawnSync(
        "curl",
        [
          "-q",
          "--noproxy",
          "*",
          "--max-time",
          "3",
          "-fs",
          "--cacert",
          resolve(dir, "tls/cert.pem"),
          "--resolve",
          host + ":" + port + ":127.0.0.1",
          "https://" + host + ":" + port + path,
        ],
        { stdio: "ignore" },
      );
      if (res.error) throw res.error;
      if (res.status === 0) break;
      if (Date.now() > until)
        throw new Error(name + " failed its HTTPS readiness check");
      await delay(500);
    }
  }
}
export function setApiBinaryModes(dir, services) {
  for (const name of services)
    chmodSync(resolve(dir, "bin", `${name}-api`), 0o755);
}
function provision() {
  const config = load();
  const password = randomBytes(20).toString("hex") + "Az!";
  writeFileSync(state, JSON.stringify({ ...config, password }));
  const variables = {
    console: config.console,
    accounts: config.accounts,
    machines: JSON.stringify(config.machines),
    password,
  };
  sql(
    Object.entries(variables)
      .map(([name, value]) => "\\set " + name + " '" + value + "'\n")
      .join("") +
      readFileSync(resolve(import.meta.dirname, "identity.sql"), "utf8"),
  );
  compose(["up", "-d", "logto", "proxy"]);
  execFileSync(
    "go",
    [
      "build",
      "-buildvcs=false",
      "-ldflags=-X main.useTestReleaseCatalog=1",
      "-o",
      dir + "/bin/",
      ...config.services.map((name) => `./servers/${name}-api/cmd/${name}-api`),
    ],
    {
      cwd: root,
      env: { ...process.env, GOOS: "linux", CGO_ENABLED: "0" },
      stdio: "inherit",
    },
  );
  setApiBinaryModes(dir, config.services);
  compose(["up", "-d", ...config.services]);
  for (const app of ["console", "accounts"]) {
    execFileSync(
      process.execPath,
      [resolve(root, "apps/console/e2e/build.ts"), resolve(dir, "site", app)],
      {
        cwd: resolve(root, "apps", app),
        env: {
          PATH: process.env.PATH,
          HOME: process.env.HOME,
          TMPDIR: process.env.TMPDIR,
          NODE_ENV: "production",
          ...config.env,
          PUBLIC_LOGTO_APP_ID:
            app === "console" ? "qaconsole" : "qaaccountsweb",
        },
        stdio: "inherit",
      },
    );
  }
}
export function parseBashArgs(args) {
  const {
    values: {
      app = "console",
      platform,
      device,
      smoke,
      product,
      model,
      concurrency,
      "reasoning-effort": reasoningEffort,
    },
  } = nodeUtil.parseArgs({
    args,
    options: {
      app: { type: "string" },
      product: { type: "string" },
      platform: { type: "string" },
      device: { type: "string" },
      smoke: { type: "boolean" },
      model: { type: "string", default: "gpt-6-luna" },
      concurrency: { type: "string" },
      "reasoning-effort": { type: "string", default: "high" },
    },
  });
  if (!model.trim()) throw new Error("--model cannot be empty");
  if (!reasoningEffort.trim())
    throw new Error("--reasoning-effort cannot be empty");
  if (app !== "console") {
    if (!["lino", "delidev"].includes(app))
      throw new Error("Choose --app console, lino or delidev");
    if (product !== undefined || concurrency !== undefined)
      throw new Error("--product and --concurrency are only for Console");
    if (!["ios", "android"].includes(platform))
      throw new Error("Choose --platform ios or android");
    return {
      app,
      platform,
      device,
      smoke,
      areas: [`${app}-${platform}`],
      model,
      reasoningEffort,
      concurrency: 1,
    };
  }
  if (platform !== undefined || device !== undefined || smoke)
    throw new Error(
      "--platform, --device and --smoke require --app lino or delidev",
    );
  const workers = concurrency ?? "7";
  if (!/^[1-9]\d*$/.test(workers) || !Number.isSafeInteger(Number(workers)))
    throw new Error("--concurrency must be a positive integer");
  const all = ["console", "accounts", ...products];
  if (product !== undefined && !all.includes(product))
    throw new Error("Choose " + all.join(", "));
  return {
    areas: product ? [product] : all,
    model,
    reasoningEffort,
    concurrency: Number(workers),
  };
}
export function planScenarios(areas) {
  return Object.entries(scenarios).flatMap(([scenario, goals]) =>
    areas.map((area) => {
      if (!goals[area]?.trim())
        throw new Error(`Missing goal for ${area}/${scenario}`);
      return { area, scenario };
    }),
  );
}
export async function runScenarios(jobs, concurrency, signal, run) {
  const todo = [...jobs];
  async function worker() {
    while (todo.length && !signal.aborted) await run(todo.shift());
  }
  await Promise.all(
    Array.from({ length: Math.min(concurrency, jobs.length) }, worker),
  );
}
async function bash() {
  const target = parseBashArgs(process.argv.slice(3));
  const {
    app = "console",
    areas,
    platform,
    smoke,
    model,
    reasoningEffort,
    concurrency,
  } = target;
  const mobile = app !== "console";
  const jobs = mobile ? [{ area: areas[0] }] : planScenarios(areas);
  const env = {
    ...process.env,
    E2E_TELEMETRY_DISABLED: "1",
    CODEX_API_KEY: "",
    OPENAI_API_KEY: "",
    DEFAULT_AUTH_REQUEST: "",
  };
  if (!smoke) {
    const login = spawnSync("codex", ["login", "status"], {
      env,
      encoding: "utf8",
    });
    if (
      login.status !== 0 ||
      !(login.stdout + login.stderr).includes("ChatGPT")
    )
      throw new Error("Sign in with ChatGPT using codex login first.");
  }
  const reports = resolve(base, "reports");
  mkdirSync(reports, { recursive: true, mode: 0o700 });
  const output = mkdtempSync(
    resolve(reports, new Date().toISOString().replaceAll(":", "-") + "-"),
  );
  console.log(
    "Starting",
    areas.join(", "),
    { model, reasoningEffort, concurrency, scenarios: jobs.length },
    output,
  );
  const report = createReport(output, jobs, mobile ? "Mobile" : "Console");
  function run(job, entry, args) {
    return new Promise((done) => {
      const child = fork(entry, args, {
        cwd: appDir,
        env,
        signal: stop.signal,
      });
      child.on("message", (progress) => {
        if (progress.phase === "finding") report.record(job, progress.finding);
      });
      child.on("error", (error) => console.error(job, error.message));
      child.once("close", (code) => done(code ?? 2));
    });
  }
  if (mobile) {
    const device = installMobile(base, target);
    const code = await run(jobs[0], "e2e/mobile/run.ts", [
      app,
      platform,
      device,
      output,
      smoke ? "smoke" : "explore",
      model,
      reasoningEffort,
    ]);
    process.exitCode = smoke ? code : report.finish();
    if (stop.signal.aborted) process.exitCode = 130;
    return;
  }
  const owned = !existsSync(state);
  if (owned) await up();
  else await ready();
  try {
    await runScenarios(jobs, concurrency, stop.signal, (job) =>
      run(job, "e2e/explore.ts", [
        dir,
        job.area,
        job.scenario,
        output,
        model,
        reasoningEffort,
      ]),
    );
    process.exitCode = report.finish();
    if (stop.signal.aborted) process.exitCode = 130;
  } finally {
    if (owned) down();
  }
}
if (isWorkspaceCli(import.meta)) {
  if (process.env.CI) throw new Error("QA is local only.");
  for (const signal of ["SIGINT", "SIGTERM"]) {
    process.once(signal, () => stop.abort(new Error("Local QA interrupted")));
  }
  switch (process.argv[2]) {
    case "bash":
      await bash();
      break;
    case "status":
      if (existsSync(state)) {
        compose(["ps", "-a"]);
        await ready();
        console.log("Ready", load().console);
      } else console.log("QA is down.");
      break;
    case "down":
      down();
      break;
    case "reset":
      down();
      await up();
      break;
    case "up":
      await up();
      break;
  }
}
