// SPDX-License-Identifier: Apache-2.0
//
// Use the Machines API directly. Each app has one long-running Machine and
// one app-scoped deploy token. No Fly CLI state or dotenv parser is involved.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { setTimeout as wait } from "node:timers/promises";

const region = "iad";
const machineName = "api";

function configFor({ service, port, protocol, image }) {
  return {
    image,
    metadata: { delino_service: service },
    env: { ADDR: `0.0.0.0:${port}` },
    guest: {
      cpu_kind: "shared",
      cpus: 1,
      memory_mb: service === "sandrun-api" ? 2048 : 1024,
    },
    restart: { policy: "always" },
    stop_config: {
      signal: "SIGTERM",
      timeout: service === "sandrun-api" ? "80s" : "60s",
    },
    services: [
      {
        protocol: "tcp",
        internal_port: Number(port),
        autostop: "off",
        autostart: false,
        ports: [
          { port: 80, handlers: ["http"], force_https: true },
          {
            port: 443,
            handlers: ["tls", "http"],
            http_options: { h2_backend: protocol === "h2c", compress: false },
          },
        ],
        checks: [
          {
            type: "http",
            method: "GET",
            path: "/healthz",
            protocol: "http",
            interval: "10s",
            timeout: "5s",
            grace_period: "10s",
          },
        ],
      },
    ],
  };
}

// Preserve the bytes after the first equals sign, including quotes, spaces,
// hashes and empty values. Infisical owns the entire app secret set.
function parseEnv(snapshot) {
  const values = Object.create(null);
  for (const line of snapshot.replace(/\n$/, "").split("\n")) {
    const key = line.slice(0, line.indexOf("="));
    if (
      !line.includes("=") ||
      !/^[A-Za-z_][A-Za-z0-9_]*$/.test(key) ||
      key === "ADDR" ||
      key.startsWith("FLY_") ||
      Object.hasOwn(values, key) ||
      /[\r\0]/.test(line)
    ) {
      throw new Error("Invalid, duplicate or reserved Fly environment entry");
    }
    values[key] = line.slice(key.length + 1);
  }
  return values;
}

export async function deployFly(
  target,
  snapshot,
  token,
  request = fetch,
  sleep = wait,
  drain,
) {
  const { service, port, protocol, image, organization } = target;
  if (
    !/^[a-z0-9][a-z0-9-]*-api$/.test(service) ||
    !token ||
    !organization ||
    !/^\d+$/.test(port) ||
    Number(port) < 1024 ||
    Number(port) > 65535 ||
    !["h2c", "http1"].includes(protocol) ||
    !/@sha256:[a-f0-9]{64}$/.test(image) ||
    image.split("@").length !== 2 ||
    image.split("@")[0] !== `registry.fly.io/delino-${service}`
  ) {
    throw new Error("Invalid Fly deployment target or missing token");
  }
  const app = `delino-${service}`;
  const values = parseEnv(snapshot);
  async function api(path, body) {
    const method = body ? "POST" : "GET";
    let status;
    try {
      const response = await request(
        `https://api.machines.dev/v1/apps/${app}${path}`,
        {
          method,
          headers: {
            Authorization: `Bearer ${token}`,
            "Content-Type": "application/json",
          },
          body: JSON.stringify(body),
          redirect: "error",
          signal: AbortSignal.timeout(120_000),
        },
      );
      status = response.status;
      if (response.ok) {
        // The secrets API version is a uint64. Round-tripping through a JS
        // Number can make a Machine wait for a version that does not exist.
        return JSON.parse(await response.text(), (key, value, context) =>
          key === "version" && typeof value === "number"
            ? context.source
            : value,
        );
      }
    } catch {
      // Provider errors and JSON parser diagnostics may contain secrets.
    }
    throw new Error(
      `${app}: ${method} ${path || "/"} failed (HTTP ${status ?? "unavailable"})`,
    );
  }

  const owner = await api("");
  if (owner?.name !== app || owner.organization?.slug !== organization) {
    throw new Error(`${app}: unexpected Fly app or organization`);
  }
  const machines = await api("/machines");
  if (!Array.isArray(machines) || machines.length > 1)
    throw new Error(`${app}: expected at most one Machine`);
  const [current] = machines;
  if (
    machines.length &&
    (!/^[a-z0-9]+$/.test(current?.id ?? "") ||
      current.name !== machineName ||
      current.region !== region ||
      current.config?.metadata?.delino_service !== service ||
      !["started", "stopped", "created"].includes(current.state) ||
      current.cordoned)
  ) {
    throw new Error(`${app}: unexpected Machine, region, or state`);
  }
  const needsStart = current?.state !== "started";
  if (needsStart && !drain)
    throw new Error(`${app}: missing SSH configuration for VPS shutdown`);
  const inventory = await api("/secrets");
  if (!Array.isArray(inventory?.secrets))
    throw new Error(`${app}: missing secret inventory`);
  for (const secret of inventory.secrets) {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(secret?.name ?? ""))
      throw new Error(`${app}: invalid secret inventory`);
    if (!Object.hasOwn(values, secret.name)) values[secret.name] = null;
  }
  const { version } = await api("/secrets", { values });
  if (!/^[1-9][0-9]*$/.test(version))
    throw new Error(`${app}: missing secret version`);
  const machine = await api(current ? `/machines/${current.id}` : "/machines", {
    ...(current ? {} : { region, name: machineName }),
    skip_launch: needsStart,
    min_secrets_version: JSON.rawJSON(version),
    config: configFor(target),
  });
  if (
    !/^[a-z0-9]+$/.test(machine?.id ?? "") ||
    !machine.instance_id ||
    (current && machine.id !== current.id)
  )
    throw new Error(`${app}: missing or unexpected Machine identity`);

  if (needsStart) {
    // Reserve capacity and validate the configuration before interrupting
    // service. A stopped Machine stays stopped on update until explicitly started.
    const staged = await api(`/machines/${machine.id}`);
    if (
      staged.id !== machine.id ||
      staged.region !== region ||
      staged.instance_id !== machine.instance_id ||
      !["created", "stopped"].includes(staged.state) ||
      staged.config?.image !== image ||
      staged.config?.metadata?.delino_service !== service
    )
      throw new Error(`${app}: could not confirm the staged Machine`);
    await drain(service);
    await api(`/machines/${machine.id}/start`, {});
  }

  // Never accept a passing check from the predecessor during an update.
  const deadline = Date.now() + 300_000;
  while (Date.now() < deadline) {
    const live = await api(`/machines/${machine.id}`);
    if (
      live?.id === machine.id &&
      live.instance_id === machine.instance_id &&
      live.state === "started" &&
      live.region === region &&
      !live.cordoned &&
      live.image_ref?.digest === image.split("@")[1] &&
      live.checks?.length &&
      live.checks.every((check) => check.status === "passing")
    ) {
      console.log(`${app}: Machine ${machine.id} healthy in ${region}`);
      return;
    }
    await sleep(5000);
  }
  throw new Error(
    `${app}: timed out waiting for the deployed image and health check`,
  );
}

if (import.meta.main) {
  const [service, port, protocol, image] = process.argv.slice(2);
  try {
    await deployFly(
      { service, port, protocol, image, organization: process.env.FLY_ORG },
      readFileSync(0, "utf8"),
      process.env.FLY_API_TOKEN,
      fetch,
      wait,
      process.env.VPS_SSH_CONFIG
        ? () => {
            execFileSync(
              "ssh",
              [
                "-F",
                process.env.VPS_SSH_CONFIG,
                "vps",
                "bash",
                "-s",
                "--",
                service,
              ],
              {
                input: readFileSync(new URL("./fly-drain.sh", import.meta.url)),
                stdio: ["pipe", "inherit", "inherit"],
              },
            );
          }
        : undefined,
    );
  } catch (error) {
    console.error(`::error::${error.message}`);
    process.exitCode = 1;
  }
}
