// SPDX-License-Identifier: Apache-2.0
// Dev session workspace paths can contain repeated internal spaces. The
// Runner profiles card keeps the exact path text and renders its spacing.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import type { Transport } from "@connectrpc/connect";
import { GuestOs, WorkloadKind } from "@delino/sandrun-protos/v1/common_pb";
import {
  type ListRunnerProfilesResponse,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import type { QueryClient } from "@tanstack/react-query";
import { cleanup, screen } from "@testing-library/react";
import { createMockTransport } from "./mock/mock-api.ts";
import { renderProfiles } from "./profile-test-support.tsx";

const css = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), "index.css"),
  "utf8",
);

function declarations(selector: string) {
  const start = css.indexOf(`\n${selector} {`);
  expect(start).toBeGreaterThan(-1);
  return css.slice(start, css.indexOf("}", start));
}

function spacingTransport() {
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name === RunnerProfileService.method.listRunnerProfiles.name) {
        const message = response.message as ListRunnerProfilesResponse;
        message.profiles = message.profiles
          .filter(
            (profile) => profile.workloadKind === WorkloadKind.DEV_SESSION,
          )
          .slice(0, 2)
          .map((profile, index) => ({
            ...profile,
            name: index === 0 ? "one-space" : "three-spaces",
            guestOs: GuestOs.LINUX,
            workspacePath: index === 0 ? "/work/a b" : "/work/a   b",
          }));
      }
      return response;
    },
  };
  return transport;
}

let queryClient: QueryClient | undefined;

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

describe("runner profile workspace path spacing", () => {
  test("keeps repeated internal spaces of two dev session workspace paths visible and distinct", async () => {
    queryClient = renderProfiles(spacingTransport());
    const single = (
      await screen.findByText(/^one-space · Dev session · Linux/)
    ).closest("li")!;
    const repeated = (
      await screen.findByText(/^three-spaces · Dev session · Linux/)
    ).closest("li")!;
    const singlePath = single.querySelector<HTMLElement>(
      "code.profile-workspace-path",
    )!;
    const repeatedPath = repeated.querySelector<HTMLElement>(
      "code.profile-workspace-path",
    )!;

    expect(singlePath.textContent).toBe("/work/a b");
    expect(repeatedPath.textContent).toBe("/work/a   b");
    expect(singlePath.textContent).not.toBe(repeatedPath.textContent);
    expect(declarations(".profile-workspace-path")).toContain(
      "white-space: pre-wrap;",
    );
    expect(declarations(".profile-workspace-path")).toContain(
      "overflow-wrap: anywhere;",
    );
  });
});
