// SPDX-License-Identifier: Apache-2.0
import { createSocket } from "node:dgram";
import { once } from "node:events";
import { join } from "node:path";
import { type Processes, waitUntil } from "./process.ts";

export async function stunAddress() {
  const socket = createSocket("udp4");
  socket.bind(0, "127.0.0.1");
  await once(socket, "listening");
  const address = `127.0.0.1:${socket.address().port}`;
  socket.close();
  return address;
}

export async function enroll(
  processes: Processes,
  dir: string,
  api: string,
  owner: { accessToken: string; billingAccountId: string },
  reports: Set<string>,
  env: NodeJS.ProcessEnv,
) {
  const signal = AbortSignal.any([
    processes.signal,
    AbortSignal.timeout(120_000),
  ]);
  async function rpc(method: string, body: object) {
    const response = await fetch(`${api}/delino.ownsand.v1.${method}`, {
      method: "POST",
      signal,
      headers: {
        "Content-Type": "application/json",
        "Connect-Protocol-Version": "1",
        Authorization: `Bearer ${owner.accessToken}`,
      },
      body: JSON.stringify(body),
    });
    if (!response.ok) throw new Error(`${method}: ${response.status}`);
    return response.json();
  }
  const {
    organization: { organizationId },
  } = await rpc("OrganizationService/CreateOrganization", { name: "e2e" });
  await rpc("BillingService/LinkBillingAccount", {
    organizationId,
    billingAccountId: owner.billingAccountId,
  });
  const { enrollmentToken } = await rpc("DeviceService/CreateEnrollmentToken", {
    organizationId,
    ttl: "3600s",
  });
  const agent = join(dir, "ownsand-agent");
  const agentEnv: NodeJS.ProcessEnv = {
    ...env,
    OWNSAND_AGENT_API_URL: api,
    OWNSAND_AGENT_STATE_DIR: join(dir, "agent"),
    OWNSAND_AGENT_LOG_LEVEL: "debug",
    NO_COLOR: "1",
  };
  if (process.platform === "darwin") {
    await processes.start(
      "codesign",
      [
        "--sign",
        "-",
        "--force",
        "--entitlements",
        join(
          import.meta.dirname,
          "../../../cmds/ownsand-agent/entitlements.plist",
        ),
        agent,
      ],
      { mode: "command" },
    ).closed;
    agentEnv.OWNSAND_AGENT_RUNTIME = "virtualization";
    agentEnv.OWNSAND_AGENT_LINUX_KERNEL = process.env.OWNSAND_VZ_TEST_KERNEL;
    agentEnv.OWNSAND_AGENT_LINUX_ROOTFS = process.env.OWNSAND_VZ_TEST_ROOTFS;
  } else {
    agentEnv.OWNSAND_AGENT_RUNTIME = "process";
    agentEnv.OWNSAND_AGENT_GUEST_BINARY = join(dir, "ownsand-guest");
    agentEnv.OWNSAND_GUEST_LOG_LEVEL = "info";
  }
  await processes.start(
    agent,
    ["enroll", "--api-url", api, "--name", "e2e-device-0"],
    { mode: "command", env: agentEnv, input: `${enrollmentToken}\n` },
  ).closed;
  let configured = false;
  processes.start(agent, ["run"], {
    mode: "service",
    env: agentEnv,
    onLog(event) {
      if (event.msg !== "configuration received") return;
      if (
        event.vcpu_limit === 8 &&
        event.memory_mib_limit === 16384 &&
        event.disk_gib_limit === 100
      )
        configured = true;
    },
  });
  let deviceId: string;
  await waitUntil(signal, async () => {
    const { devices } = await rpc("DeviceService/ListDevices", {
      organizationId,
    });
    const device = devices?.[0];
    if (
      device?.state !== "DEVICE_STATE_ONLINE" ||
      !reports.has(device.deviceId)
    )
      return false;
    deviceId = device.deviceId;
    return true;
  });
  await rpc("DeviceService/ReplaceDeviceLimits", {
    organizationId,
    deviceId: deviceId!,
    limits: {
      vcpuCount: 8,
      memoryMib: "16384",
      diskGib: "100",
      vcpuOvercommitPercent: 100,
    },
  });
  await waitUntil(signal, async () => configured);
  return organizationId as string;
}
