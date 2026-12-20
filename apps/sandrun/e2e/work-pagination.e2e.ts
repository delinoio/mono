// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

describe("development mock work pagination", () => {
  test("resumes queued requests after canceling the first page's request", async ({
    app,
    browser,
  }) => {
    await app.open("/work-pagination-fixture.html");
    const result = await browser.evaluate(
      async ({ organizationId, queued }) => {
        const work = window.sandrunWorkPagination;
        const page = { organizationId, pageSize: 1, states: [queued] };
        const first = await work.listRequests(page);
        const requestId = first.requests[0].requestId;
        const resume = { ...page, pageToken: first.nextPageToken };
        const before = await work.listRequests(resume);
        await work.cancelRequest({ organizationId, requestId });
        const after = await work.listRequests(resume);
        const freshAfter = await work.listRequests(page);
        return {
          first: requestId,
          before: before.requests.map((request) => request.requestId),
          after: after.requests.map((request) => request.requestId),
          freshAfter: freshAfter.requests.map((request) => request.requestId),
        };
      },
      { organizationId: MOCK_IDS.acme, queued: RequestState.QUEUED },
    );
    expect(result).toEqual({
      first: MOCK_IDS.queuedJob,
      before: [MOCK_IDS.queuedAgent],
      after: [MOCK_IDS.queuedAgent],
      freshAfter: [MOCK_IDS.queuedAgent],
    });
  });

  test("resumes active runners after deleting the first page's runner", async ({
    app,
    browser,
  }) => {
    await app.open("/work-pagination-fixture.html");
    const result = await browser.evaluate(async (organizationId) => {
      const work = window.sandrunWorkPagination;
      const page = { organizationId, pageSize: 1 };
      const first = await work.listRunners(page);
      const runnerId = first.runners[0].runnerId;
      const resume = { ...page, pageToken: first.nextPageToken };
      const before = await work.listRunners(resume);
      await work.deleteRunner({ organizationId, runnerId });
      const after = await work.listRunners(resume);
      const freshAfter = await work.listRunners(page);
      return {
        first: runnerId,
        before: before.runners.map((runner) => runner.runnerId),
        after: after.runners.map((runner) => runner.runnerId),
        freshAfter: freshAfter.runners.map((runner) => runner.runnerId),
      };
    }, MOCK_IDS.acme);
    expect(result).toEqual({
      first: MOCK_IDS.busyRunner,
      before: [MOCK_IDS.warmRunner],
      after: [MOCK_IDS.warmRunner],
      freshAfter: [MOCK_IDS.warmRunner],
    });
  });

  test("follows an emitted history offset and rejects non-decimal offsets", async ({
    app,
    browser,
  }) => {
    await app.open("/work-pagination-fixture.html");
    const result = await browser.evaluate(async (organizationId) => {
      const work = window.sandrunWorkPagination;
      const page = { organizationId, pageSize: 1, includeEnded: true };
      const first = await work.listRequests({ ...page, pageToken: "" });
      const next = await work.listRequests({
        ...page,
        pageToken: first.nextPageToken,
      });
      const invalidCodes = await Promise.all(
        [" ", "0x1", "1e0"].map(async (pageToken) => {
          try {
            await work.listRequests({ ...page, pageToken });
            return null;
          } catch (error) {
            return (error as { code: number }).code;
          }
        }),
      );
      return {
        first: first.requests.map((request) => request.requestId),
        next: next.requests.map((request) => request.requestId),
        invalidCodes,
      };
    }, MOCK_IDS.acme);
    expect(result).toEqual({
      first: [MOCK_IDS.runningJob],
      next: [MOCK_IDS.queuedJob],
      invalidCodes: [
        Code.InvalidArgument,
        Code.InvalidArgument,
        Code.InvalidArgument,
      ],
    });
  });
});
