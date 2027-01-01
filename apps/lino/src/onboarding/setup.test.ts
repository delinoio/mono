// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "@rstest/core";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import {
  LinoService,
  RateLimitDetailSchema,
  Vendor,
} from "@delino/lino-protos/v1/lino_pb";
import {
  BillingService,
  BillingPhase,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  BaseImage,
  DeviceState,
  Role,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import {
  SandboxService,
  type CreateSandboxRequest,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import {
  RunnerProfileService,
  type RunnerProfile,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  AgentVendor,
  CredentialScope,
} from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
import { OrganizationService as CrewService } from "@delino/sandcrew-protos/v1/organization_pb";
import { createSetup } from "./setup.ts";
import {
  minimum,
  resources,
  type DeviceStatus,
  type LocalRequest,
} from "./types.ts";

function fixture(
  options: {
    registered?: string;
    multiple?: boolean;
    denyFirst?: boolean;
    team?: boolean;
    blocked?: boolean;
    loseEnrollment?: boolean;
    loseRegisteredReply?: boolean;
    lostToken?: boolean;
    configured?: boolean;
    runnerOrganizationId?: string;
    invalidLink?: boolean;
    missingLink?: boolean;
    linkedPoolId?: string;
    loseCreate?: boolean;
    sandboxFailed?: boolean;
    missingVendor?: boolean;
    concurrentAllowedProfiles?: string[];
    noAccess?: boolean;
    expired?: boolean;
    subject?: string;
    failLinoCall?: {
      method: "GetHome" | "ConfigureExecution";
      error: ConnectError;
    };
  } = {},
) {
  const organizationId = "designated";
  const runnerOrganizationId = options.runnerOrganizationId ?? organizationId;
  const deviceId = "computer";
  const org = {
    organizationId,
    name: options.team ? "Design" : "Personal",
    callerRole: Role.OWNER,
  };
  const localState: DeviceStatus = {
    installed: !!options.registered,
    needsRepair: false,
    version: "1.0",
    supported: true,
    connected: !!options.registered,
    organizationId: options.registered ?? "",
    deviceId: options.registered ? deviceId : "",
    newWorkPaused: false,
    linuxReady: !!options.registered,
    cpuCount: 8,
    memoryMib: 16384,
    freeDiskBytes: 128 * 2 ** 30,
    images: 1,
    snapshots: 2,
    sandboxes: 1,
    confirmation: "",
    sandboxIds: [],
  };
  const requests: LocalRequest[] = [];
  const events: string[] = [];
  let failStatus = false;
  const local = async (request: LocalRequest) => {
    requests.push(request);
    if (request.action === "status" && failStatus) {
      failStatus = false;
      throw "unavailable";
    }
    if (request.action === "install") {
      if (
        options.denyFirst &&
        requests.filter((r) => r.action === "install").length === 1
      )
        throw "install_canceled";
      localState.installed = true;
    }
    if (request.action === "repair") localState.needsRepair = false;
    if (request.action === "enroll") {
      if (options.lostToken && !request.token) throw "enrollment_token_invalid";
      if (options.loseEnrollment && request.token) {
        localState.pendingOrganizationId = organizationId;
        throw "enrollment_failed";
      }
      Object.assign(localState, {
        organizationId,
        deviceId,
        connected: true,
        pendingOrganizationId: "",
      });
      if (options.loseRegisteredReply) throw "unavailable";
    }
    if (request.action === "image") localState.linuxReady = true;
    if (request.action === "pause") localState.newWorkPaused = true;
    if (request.action === "resume") localState.newWorkPaused = false;
    if (request.action === "impact")
      return {
        ...localState,
        confirmation: "reviewed",
        sandboxIds: ["active"],
      };
    if (request.action === "uninstall") localState.installed = false;
    return { ...localState };
  };
  let linked = !options.blocked;
  let profile: RunnerProfile | undefined;
  let allowed = ["project"];
  let concurrentAllowedProfiles = options.concurrentAllowedProfiles;
  const profileSettingsCalls: string[] = [];
  let limits = options.registered
    ? resources({ ...minimum, vcpuCount: 4 })
    : { vcpuCount: 0, memoryMib: 0n, diskGib: 0n };
  const device = () => ({
    deviceId,
    organizationId,
    limits,
    state: DeviceState.ONLINE,
    capabilities: { builtBaseImages: [BaseImage.LINUX] },
  });
  const sandbox = {
    deviceId,
    organizationId,
    sandboxId: "sample",
    state: options.sandboxFailed ? SandboxState.FAILED : SandboxState.RUNNING,
  };
  let createRequest: CreateSandboxRequest | undefined;
  let failLinoCall = options.failLinoCall;
  function failOnce(method: "GetHome" | "ConfigureExecution") {
    if (failLinoCall?.method !== method) return;
    const { error } = failLinoCall;
    failLinoCall = undefined;
    throw error;
  }
  const transport = createRouterTransport((router) => {
    router.service(OrganizationService, {
      listOrganizations: ({ pageToken }) => {
        events.push("list");
        if (options.multiple && !pageToken)
          return {
            organizations: [{ ...org, organizationId: "work" }],
            nextPageToken: "more",
          };
        return { organizations: options.noAccess ? [] : [org] };
      },
    });
    router.service(BillingService, {
      getBillingStatus: () => ({
        billing: {
          linked,
          phase: linked ? BillingPhase.ALLOWED : BillingPhase.BLOCKED,
        },
      }),
    });
    router.service(DeviceService, {
      createEnrollmentToken: () => {
        events.push("issue");
        return { enrollmentToken: "enroll-once" };
      },
      getDevice: () => ({ device: device() }),
      replaceDeviceLimits: (input) => {
        events.push("replace");
        if (input.preserveVcpuOvercommit && input.limits)
          limits = {
            vcpuCount: input.limits.vcpuCount!,
            memoryMib: input.limits.memoryMib!,
            diskGib: input.limits.diskGib!,
          };
        return { device: device() };
      },
    });
    router.service(SandboxService, {
      createSandbox: (request) => {
        events.push("test");
        createRequest = request;
        if (options.loseCreate)
          throw new ConnectError("unavailable", Code.Unavailable);
        return { sandbox };
      },
      getSandboxByCreateRequest: (request) => {
        events.push("recover-" + request.createRequest?.idempotencyKey);
        return { sandbox };
      },
      deleteSandbox: ({ sandboxId }) => {
        events.push("delete-" + sandboxId);
        return {};
      },
    });
    router.service(OwnSandLinkService, {
      getOwnSandLink: (request) => {
        if (request.organizationId !== runnerOrganizationId)
          throw new ConnectError("unknown runner", Code.PermissionDenied);
        if (options.missingLink) return {};
        return {
          link: {
            ownsandOrganizationId: options.linkedPoolId ?? organizationId,
            state: options.invalidLink
              ? OwnSandLinkState.INVALID
              : OwnSandLinkState.ACTIVE,
          },
        };
      },
    });
    router.service(RunnerProfileService, {
      listRunnerProfiles: (request) => {
        if (request.organizationId !== runnerOrganizationId)
          throw new ConnectError("unknown runner", Code.PermissionDenied);
        return { profiles: profile ? [profile] : [] };
      },
      createRunnerProfile: (request) => {
        if (!request.profile) throw new Error("missing profile");
        profile = { ...request.profile, runnerProfileId: "assistant" };
        return { profile };
      },
    });
    router.service(CrewService, {
      getOrganizationSettings: () => {
        const snapshot = allowed;
        if (concurrentAllowedProfiles) {
          allowed = concurrentAllowedProfiles;
          concurrentAllowedProfiles = undefined;
        }
        return { settings: { allowedRunnerProfileIds: snapshot } };
      },
      updateOrganizationSettings: () => {
        profileSettingsCalls.push("UpdateOrganizationSettings");
        throw new ConnectError(
          "unexpected settings replacement",
          Code.Unimplemented,
        );
      },
      allowRunnerProfile: ({
        organizationId: requestedOrg,
        runnerProfileId,
      }) => {
        profileSettingsCalls.push("AllowRunnerProfile");
        expect(requestedOrg).toBe(runnerOrganizationId);
        expect(runnerProfileId).toBe("assistant");
        if (!allowed.includes(runnerProfileId))
          allowed = [...allowed, runnerProfileId];
        return { settings: { allowedRunnerProfileIds: allowed } };
      },
      listRunnerProfiles: () => ({
        profiles: [
          {
            runnerProfileId: "assistant",
            selectable: true,
            allowed: allowed.includes("assistant"),
          },
        ],
      }),
    });
    router.service(CredentialService, {
      listVendorCredentials: () => ({
        credentials: [
          {
            scope: options.missingVendor
              ? CredentialScope.ORGANIZATION
              : CredentialScope.USER,
            vendor: AgentVendor.OPENAI_CODEX,
          },
        ],
      }),
    });
    router.service(LinoService, {
      getHome: () => {
        failOnce("GetHome");
        if (options.expired)
          throw new ConnectError("secret", Code.Unauthenticated);
        if (options.configured)
          return {
            execution: {
              organizationId: runnerOrganizationId,
              runnerProfileId: "assistant",
              vendor: Vendor.CODEX,
            },
          };
        return {};
      },
      configureExecution: ({ organizationId, runnerProfileId, vendor }) => {
        failOnce("ConfigureExecution");
        events.push(
          organizationId + "-" + runnerProfileId + "-" + Vendor[vendor],
        );
        return { execution: { organizationId, runnerProfileId, vendor } };
      },
    });
  });
  const setup = createSetup(transport, local, options.subject);
  return {
    ...setup,
    restart: (subject = options.subject) =>
      createSetup(transport, local, subject),
    requests,
    events,
    profileSettingsCalls,
    localState,
    linkInAccounts() {
      linked = true;
    },
    failNextStatus() {
      failStatus = true;
    },
    limits: () => limits,
    allowed: () => allowed,
    request: () => createRequest,
  };
}

describe("Lino computer setup", () => {
  it.each(["GetHome", "ConfigureExecution"] as const)(
    "%s classifies a rate limit only when it has the typed detail",
    async (method) => {
      for (const typed of [true, false]) {
        const error = new ConnectError("quota", Code.ResourceExhausted);
        if (typed)
          error.details.push({
            desc: RateLimitDetailSchema,
            value: create(RateLimitDetailSchema),
          });
        const f = fixture({
          registered: "designated",
          failLinoCall: { method, error },
        });
        await f.actions.start("both");
        if (method === "ConfigureExecution")
          await f.actions.chooseOrganization("designated");
        expect(f.snapshot()).toMatchObject({
          step: "error",
          error: typed ? "rate_limited" : "unavailable",
        });
        await f.actions.retry();
        if (method === "GetHome") {
          expect(f.snapshot().step).toBe("organization");
          await f.actions.chooseOrganization("designated");
        }
        expect(f.snapshot().step).toBe("ready");
      }
    },
  );

  it("does not inspect, install or enroll in chat mode", async () => {
    const f = fixture();
    await f.actions.start("chat");
    expect(f.snapshot().step).toBe("ready");
    expect(f.requests).toEqual([]);
    expect(f.events).toEqual([]);
  });
  it("waits for the shared billing link before provisioning, then tests and connects execution", async () => {
    const f = fixture({ blocked: true, loseCreate: true });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot()).toMatchObject({
      step: "billing",
    });
    expect(f.requests.map((r) => r.action)).toEqual(["status", "status"]);
    await f.actions.refresh();
    expect(f.snapshot().step).toBe("billing");
    f.linkInAccounts();
    await f.actions.retry();
    expect(f.snapshot()).toMatchObject({
      step: "ready",
      organizationId: "designated",
    });
    expect(f.limits()).toEqual(resources(minimum));
    expect(f.events).toEqual([
      "list",
      "list",
      "list",
      "issue",
      "replace",
      "test",
      "recover-" + f.request()?.idempotencyKey,
      "delete-sample",
      "designated-assistant-CODEX",
    ]);
    expect(f.request()).toMatchObject({
      placement: { deviceId: "computer" },
      maxTtl: { seconds: 300n },
    });
    expect(f.allowed()).toEqual(["project", "assistant"]);
    expect(JSON.stringify(f.snapshot())).not.toContain("enroll-once");
  });
  it("preserves profile additions and removals made after reading settings", async () => {
    const f = fixture({ concurrentAllowedProfiles: ["concurrent"] });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().step).toBe("ready");
    expect(f.allowed()).toEqual(["concurrent", "assistant"]);
    expect(f.profileSettingsCalls).toEqual(["AllowRunnerProfile"]);
  });
  it("never starts setup on a computer registered elsewhere", async () => {
    const f = fixture({ registered: "company" });
    await f.actions.start("worker");
    expect(f.snapshot()).toMatchObject({ step: "conflict", mode: "chat" });
    expect(f.requests).toEqual([{ action: "status" }]);
    expect(f.events).toEqual(["list"]);
  });
  it("requires a choice across pages and for a sole team owned by the user", async () => {
    for (const options of [{ multiple: true }, { team: true }]) {
      const f = fixture(options);
      await f.actions.start("worker");
      expect(f.snapshot().step).toBe("organization");
      expect(f.snapshot().organizations).toHaveLength(options.multiple ? 2 : 1);
      expect(f.requests).toEqual([{ action: "status" }]);
    }
  });
  it("waits for Console access before registering the computer", async () => {
    const options = { noAccess: true };
    const f = fixture(options);
    await f.actions.start("both");
    expect(f.snapshot()).toMatchObject({
      step: "organization",
      organizations: [],
    });
    expect(f.requests).toEqual([{ action: "status" }]);
    options.noAccess = false;
    await f.actions.retry();
    expect(f.snapshot()).toMatchObject({
      step: "organization",
      organizations: [{ id: "designated", name: "Personal" }],
    });
    expect(f.events).toEqual(["list", "list"]);
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().step).toBe("ready");
    expect(f.events.at(-1)).toBe("designated-assistant-CODEX");
  });
  it("waits for an active same-organization link before new setup", async () => {
    for (const options of [
      { missingLink: true },
      { invalidLink: true },
      { linkedPoolId: "other" },
    ]) {
      const f = fixture(options);
      await f.actions.start("both");
      await f.actions.chooseOrganization("designated");
      expect(f.snapshot().error).toBe("configuration");
      expect(f.requests).toEqual([{ action: "status" }, { action: "status" }]);
      expect(f.events).toEqual(["list", "list"]);
      Object.assign(options, {
        missingLink: false,
        invalidLink: false,
        linkedPoolId: "designated",
      });
      await f.actions.retry();
      expect(f.snapshot().step).toBe("ready");
      expect(f.events.at(-1)).toBe("designated-assistant-CODEX");
    }
  });
  it("rechecks the machine on a canceled installation and never creates a second workspace", async () => {
    const f = fixture({ denyFirst: true });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().error).toBe("install_canceled");
    expect(f.events).not.toContain("issue");
    await f.actions.retry();
    expect(f.snapshot().step).toBe("ready");
    expect(f.events.filter((e) => e === "list")).toHaveLength(3);
  });
  it("repairs an outdated package with the same registration and does not override a pause", async () => {
    const f = fixture({ registered: "designated" });
    f.localState.needsRepair = true;
    f.localState.newWorkPaused = true;
    await f.actions.start("worker");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().error).toBe("paused");
    expect(f.requests.map((r) => r.action)).toEqual([
      "status",
      "status",
      "repair",
    ]);
    expect(f.events).not.toContain("test");
    await f.actions.resume();
    expect(f.snapshot().step).toBe("ready");
    expect(f.events).not.toContain("issue");
    expect(f.events).not.toContain("replace");
  });
  it("does not enroll twice after loss of the original reply", async () => {
    const f = fixture({ loseEnrollment: true });
    await f.actions.start("both");
    await Promise.all([
      f.actions.chooseOrganization("designated"),
      f.actions.chooseOrganization("designated"),
    ]);
    expect(f.snapshot().error).toBe("enrollment_failed");
    await f.actions.retry();
    expect(f.snapshot().step).toBe("ready");
    expect(
      f.requests.filter((r) => r.action === "enroll").map((r) => r.token),
    ).toEqual(["enroll-once", undefined]);
    expect(f.events.filter((e) => e === "issue")).toHaveLength(1);
  });
  it("initializes a registered device after the enrollment reply was lost across restart", async () => {
    const f = fixture({ loseRegisteredReply: true, subject: "lost-reply" });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().error).toBe("unavailable");
    expect(f.localState.deviceId).toBe("computer");
    f.active(false);
    const other = f.restart("different-owner");
    await other.actions.start("both");
    await other.actions.chooseOrganization("designated");
    expect(other.snapshot().error).toBe("limits");
    expect(f.events).not.toContain("replace");
    const retry = f.restart();
    await retry.actions.start("both");
    await retry.actions.chooseOrganization("designated");
    expect(retry.snapshot().step).toBe("ready");
    expect(f.limits()).toEqual(resources(minimum));
    expect(f.events.filter((event) => event === "replace")).toHaveLength(1);
    expect(f.requests.filter((r) => r.action === "enroll")).toHaveLength(1);
  });
  it("replaces only an explicitly rejected pending token for the same organization", async () => {
    const f = fixture({ lostToken: true });
    f.localState.installed = true;
    f.localState.pendingOrganizationId = "designated";
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().step).toBe("ready");
    expect(f.requests.filter((r) => r.action === "enroll")).toEqual([
      { action: "enroll", organizationId: "designated" },
      { action: "enroll", organizationId: "designated", token: "enroll-once" },
    ]);
    expect(f.events.filter((e) => e === "issue")).toHaveLength(1);
  });
  it("uses the configured pool for an additional computer and never replaces the execution settings", async () => {
    const f = fixture({ configured: true, multiple: true });
    await f.actions.start("worker");
    expect(f.snapshot()).toMatchObject({
      step: "ready",
      organizationId: "designated",
    });
    expect(f.events).not.toContain("designated-assistant-CODEX");
    const conflict = fixture({
      configured: true,
      multiple: true,
      registered: "work",
    });
    await conflict.actions.start("worker");
    expect(conflict.snapshot().step).toBe("conflict");
    expect(conflict.requests).toEqual([{ action: "status" }]);
  });
  it("keeps a legacy runner and its linked device pool for existing and additional computers", async () => {
    for (const registered of ["designated", undefined]) {
      const f = fixture({
        registered,
        configured: true,
        runnerOrganizationId: "legacy",
      });
      await f.actions.start("worker");
      expect(f.snapshot()).toMatchObject({
        step: "ready",
        organizationId: "designated",
        runnerOrganizationId: "legacy",
      });
      expect(f.events).not.toContain("legacy-assistant-CODEX");
      expect(f.requests.filter((r) => r.action === "enroll")).toHaveLength(
        registered ? 0 : 1,
      );
    }
  });
  it("stops before enrollment when a configured link is invalid", async () => {
    const f = fixture({ configured: true, invalidLink: true });
    await f.actions.start("both");
    expect(f.snapshot().error).toBe("configuration");
    expect(f.requests).toEqual([{ action: "status" }]);
  });
  it("keeps the local service unchanged if eligibility or limits fail", async () => {
    const unsupported = fixture();
    unsupported.localState.supported = false;
    await unsupported.actions.start("both");
    expect(unsupported.snapshot()).toMatchObject({
      step: "unsupported",
      mode: "chat",
    });
    expect(unsupported.events).toEqual([]);
    const invalid = fixture({ registered: "designated" });
    await invalid.actions.start("both");
    await invalid.actions.chooseOrganization("designated");
    await invalid.actions.setLimits({ ...minimum, vcpuCount: 9 });
    expect(invalid.snapshot().error).toBe("limits");
    expect(invalid.events).not.toContain("replace");
    await invalid.actions.setLimits({ ...minimum, vcpuCount: 3 });
    expect(invalid.snapshot()).toMatchObject({
      step: "ready",
      limits: { vcpuCount: 3 },
    });
  });
  it("reuses the registration and limits, changes intake and requires a fresh removal confirmation", async () => {
    const f = fixture({ registered: "designated" });
    await f.actions.start("worker");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot()).toMatchObject({
      step: "ready",
      limits: { vcpuCount: 4 },
    });
    expect(f.events).not.toContain("replace");
    expect(f.requests).toEqual([{ action: "status" }, { action: "status" }]);
    await f.actions.pause();
    expect(f.snapshot().device).toMatchObject({
      newWorkPaused: true,
      sandboxes: 1,
    });
    await f.actions.resume();
    await f.actions.inspectRemoval();
    expect(f.snapshot()).toMatchObject({
      step: "removal",
      device: { sandboxIds: ["active"] },
    });
    f.actions.cancelRemoval();
    await f.actions.confirmRemoval();
    expect(f.localState.installed).toBe(true);
    await f.actions.inspectRemoval();
    await f.actions.confirmRemoval();
    expect(f.requests.at(-1)).toMatchObject({
      action: "uninstall",
      confirmation: "reviewed",
    });
    expect(f.snapshot().mode).toBe("chat");
  });
  it("cleans a failed test and defers assistant setup", async () => {
    const f = fixture({ sandboxFailed: true });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().error).toBe("test_failed");
    expect(f.events.at(-1)).toBe("delete-sample");
  });
  it("refuses organization credentials and reuses the completed test on retry", async () => {
    const f = fixture({ missingVendor: true });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    expect(f.snapshot().step).toBe("vendor");
    await f.actions.retry();
    expect(f.events.filter((e) => e === "test")).toHaveLength(1);
    expect(f.profileSettingsCalls).toEqual(["AllowRunnerProfile"]);
    expect(f.events).not.toContain("designated-assistant-CODEX");
  });
  it("isolates stored modes by user and never writes setup state during refresh", async () => {
    const owner = fixture({ registered: "designated", subject: "owner" });
    await owner.actions.start("worker");
    await owner.actions.chooseOrganization("designated");
    const again = fixture({ registered: "designated", subject: "owner" });
    await again.actions.refresh();
    expect(again.snapshot()).toMatchObject({ step: "ready", mode: "worker" });
    expect(again.requests).toEqual([{ action: "status" }]);
    expect(again.events).toEqual([]);
    expect(fixture({ subject: "another" }).snapshot().step).toBe("idle");
  });
  it.each(["ready", "vendor", "checking"] as const)(
    "recovers from failed background status checks in %s without running setup",
    async (step) => {
      const f = fixture({
        registered: "designated",
        missingVendor: step === "vendor",
        subject: "refresh-" + step,
      });
      await f.actions.start("both");
      await f.actions.chooseOrganization("designated");
      const setup = step === "checking" ? f.restart() : f;
      expect(setup.snapshot().step).toBe(step);
      f.requests.length = 0;
      f.events.length = 0;

      f.failNextStatus();
      await setup.actions.refresh();
      expect(setup.snapshot()).toMatchObject({
        step: "error",
        error: "unavailable",
        device: undefined,
      });
      f.localState.needsRepair = true;
      await setup.actions.refresh();
      expect(setup.snapshot()).toMatchObject({
        step: "error",
        error: "install_failed",
      });
      f.localState.needsRepair = false;
      await setup.actions.refresh();
      expect(setup.snapshot()).toMatchObject({
        step: step === "vendor" ? "vendor" : "ready",
        error: undefined,
        device: f.localState,
      });
      expect(f.requests).toEqual([
        { action: "status" },
        { action: "status" },
        { action: "status" },
      ]);
      expect(f.events).toEqual([]);
    },
  );
  it.each([
    {
      reason: "device",
      changes: { deviceId: "replacement" },
      step: "conflict",
    },
    {
      reason: "organization",
      changes: { organizationId: "company" },
      step: "conflict",
    },
    {
      reason: "pending organization",
      changes: { pendingOrganizationId: "company" },
      step: "conflict",
    },
    { reason: "support", changes: { supported: false }, step: "unsupported" },
  ])(
    "stops polling when a recovery check detects a change in $reason",
    async ({ changes, step }) => {
      const f = fixture({ registered: "designated" });
      await f.actions.start("both");
      await f.actions.chooseOrganization("designated");
      f.failNextStatus();
      await f.actions.refresh();
      Object.assign(f.localState, changes);
      await f.actions.refresh();
      expect(f.snapshot()).toMatchObject({
        step,
        mode: "chat",
        device: undefined,
        error: undefined,
      });
      const count = f.requests.length;
      await f.actions.refresh();
      expect(f.requests).toHaveLength(count);
    },
  );
  it("leaves a failed user retry visible after a background status failure", async () => {
    const f = fixture({ registered: "designated" });
    await f.actions.start("both");
    await f.actions.chooseOrganization("designated");
    f.failNextStatus();
    await f.actions.refresh();
    f.localState.newWorkPaused = true;
    await f.actions.retry();
    f.localState.newWorkPaused = false;
    const count = f.requests.length;
    await f.actions.refresh();
    expect(f.snapshot()).toMatchObject({
      step: "error",
      error: "paused",
      organizationId: "designated",
    });
    expect(f.requests).toHaveLength(count);
  });
  it("maps errors to fixed codes and stops after a session ends", async () => {
    const f = fixture({ expired: true });
    await f.actions.start("both");
    expect(f.snapshot().error).toBe("unauthenticated");
    expect(JSON.stringify(f.snapshot())).not.toContain("secret");
    f.active(false);
    await f.actions.retry();
    expect(f.requests).toEqual([{ action: "status" }]);
  });
});
