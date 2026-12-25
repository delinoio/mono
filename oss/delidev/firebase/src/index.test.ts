// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { alertBody, AlertType, type AlertEvent } from "./body.ts";
import { forward, ForwardResult, maxAgeMs } from "./forward.ts";
import * as functions from "./index.ts";

const secret = "endpoint-secret";
const url = `https://relay.example/v1/hooks/${secret}`;
const now = Date.parse("2027-01-02T03:04:05Z");

function event(payload: unknown): AlertEvent {
  return {
    id: "1234",
    time: "2027-01-02T03:04:00Z",
    appId: "1:1234567890:android:321abc456def7890",
    data: { payload },
  };
}

const crash = event({
  issue: {
    id: "5f3c",
    title: "NullPointerException",
    subtitle: "MainActivity.onCreate",
    appVersion: "1.0 (1)",
  },
});

afterEach(() => {
  rs.unstubAllGlobals();
});

describe("alertBody", () => {
  test("matches the fixture of the relay", () => {
    const fixture = new URL(
      "../../internal/hooks/testdata/firebase_fatal.json",
      import.meta.url,
    );
    expect(alertBody(AlertType.NewFatalIssue, crash)).toEqual(
      JSON.parse(readFileSync(fixture, "utf8")),
    );
  });

  test.each([
    AlertType.NewNonfatalIssue,
    AlertType.NewAnrIssue,
    AlertType.Regression,
    AlertType.Velocity,
  ])("%s names the issue", (alertType) => {
    expect(alertBody(alertType, crash)).toMatchObject({
      alertType,
      title: "NullPointerException: MainActivity.onCreate",
      resourceId: "5f3c",
    });
  });

  test("describes a stability digest and a threshold", () => {
    expect(
      alertBody(AlertType.StabilityDigest, event({ trendingIssues: [{}, {}] }))
        .title,
    ).toBe("Stability digest: 2 trending issues");
    expect(
      alertBody(
        AlertType.Threshold,
        event({
          eventName: "firebase.com/api/123",
          violationValue: 3.5,
          violationUnit: "seconds",
          thresholdValue: 2,
          thresholdUnit: "seconds",
        }),
      ).title,
    ).toBe("firebase.com/api/123: 3.5 seconds (limit 2 seconds)");
  });

  test("sends no personal data of a tester", () => {
    const tester = {
      testerName: "private name",
      testerEmail: "private@example.com",
      testerDeviceIdentifier: "private-udid",
      testerDeviceModelName: "iPhone 17",
      text: "private feedback",
      screenshotUri: "https://private.example",
      appVersion: "1.0 (1)",
      feedbackReport: "projects/1/apps/2/releases/3/feedbackReports/report-4",
    };
    const device = alertBody(AlertType.NewTesterIosDevice, event(tester));
    const feedback = alertBody(AlertType.InAppFeedback, event(tester));
    expect(device.title).toBe("New tester device: iPhone 17");
    expect(feedback.title).toBe("New tester feedback for 1.0 (1)");
    expect(feedback.resourceId).toBe("report-4");
    expect(JSON.stringify([device, feedback])).not.toContain("private");
  });

  test("accepts a payload without the expected fields", () => {
    for (const alertType of Object.values(AlertType)) {
      for (const payload of [undefined, null, "text", { issue: null }]) {
        const body = alertBody(alertType, event(payload));
        expect(body.title).not.toBe("");
        expect(body.title).not.toContain("undefined");
      }
    }
    expect(
      alertBody(
        AlertType.Velocity,
        event({ issue: { title: "😀".repeat(1000) } }),
      ).title,
    ).toBe("😀".repeat(500));
  });
});

describe("forward", () => {
  function run(respond: () => Response | Promise<Response>, options = {}) {
    const request = rs.fn(
      async (_url: URL, _init: RequestInit) => await respond(),
    );
    rs.stubGlobal("fetch", request);
    const logs: unknown[] = [];
    const result = forward(AlertType.NewFatalIssue, crash, {
      url,
      now: () => now,
      log: (...entry) => logs.push(entry),
      ...options,
    });
    return { request, logs, result };
  }

  test("posts the body to the endpoint", async () => {
    const { request, logs, result } = run(() => new Response("ok"));
    expect(await result).toBe(ForwardResult.Sent);
    const [target, init] = request.mock.calls[0]!;
    expect(target.href).toBe(url);
    expect(init).toMatchObject({
      method: "POST",
      redirect: "manual",
      headers: { "Content-Type": "application/json" },
    });
    expect(JSON.parse(init.body as string)).toEqual(
      alertBody(AlertType.NewFatalIssue, crash),
    );
    expect(logs).toEqual([
      [
        "INFO",
        {
          result: "sent",
          alertType: "crashlytics.newFatalIssue",
          eventId: "1234",
          status: 200,
        },
      ],
    ]);
  });

  test.each([302, 400, 404, 413])(
    "does not repeat a request with the response %i",
    async (status) => {
      const { result } = run(() => new Response(null, { status }));
      expect(await result).toBe(ForwardResult.Rejected);
    },
  );

  test.each([429, 500, 503])(
    "lets Cloud Functions repeat a request with the response %i",
    async (status) => {
      const { result, logs } = run(() => new Response(null, { status }));
      await expect(result).rejects.toThrow("Try again");
      expect(logs).toHaveLength(1);
    },
  );

  test("hides the endpoint and the title after a network failure", async () => {
    const { result, logs } = run(() => {
      throw new TypeError(`fetch failed: ${url}`);
    });
    const error = await result.then(
      () => undefined,
      (reason: unknown) => reason,
    );
    expect(error).toBeInstanceOf(Error);
    const text = `${String(error)} ${(error as Error).stack} ${JSON.stringify(logs)} ${String((error as Error).cause)}`;
    expect(text).not.toContain(secret);
    expect(text).not.toContain("NullPointerException");
  });

  test("drops an old alert", async () => {
    const age = Date.parse(crash.time) + maxAgeMs;
    const old = run(() => new Response("ok"), { now: () => age + 1 });
    expect(await old.result).toBe(ForwardResult.TooOld);
    expect(old.request).not.toHaveBeenCalled();
    const recent = run(() => new Response("ok"), { now: () => age });
    expect(await recent.result).toBe(ForwardResult.Sent);
  });

  test.each([
    "",
    "text",
    `http://relay.example/v1/hooks/${secret}`,
    "https://relay.example/",
    "https://relay.example/v1/hooks/",
  ])("rejects the URL %j", async (value) => {
    const { request, result } = run(() => new Response("ok"), { url: value });
    expect(await result).toBe(ForwardResult.InvalidUrl);
    expect(request).not.toHaveBeenCalled();
  });
});

test("one function handles each alert type", () => {
  const endpoints = Object.values(functions).map((f) => f.__endpoint);
  expect(
    endpoints.map((e) => e.eventTrigger?.eventFilters?.["alerttype"]).sort(),
  ).toEqual(Object.values(AlertType).sort());
  for (const endpoint of endpoints) {
    expect(endpoint.eventTrigger?.retry).toBe(true);
    expect(endpoint.secretEnvironmentVariables).toEqual([
      { key: "DELIDEV_ENDPOINT_URL" },
    ]);
  }
});
