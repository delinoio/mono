// SPDX-License-Identifier: Apache-2.0
// A pinned agent version is validated before the form sends it. Blank input
// asks for a version, while an overlong or spaced version names its own
// constraint instead of sending a request that the server rejects.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { AgentVersionPolicyMode } from "@delino/ownsand-protos/v1/common_pb";
import type { UpdateAgentVersionPolicyRequest } from "@delino/ownsand-protos/v1/device_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings`;
const WAIT = { timeout: 10_000 };
const PIN = "Pin a version";
const DEFAULT = "Follow the default version";
const REQUIRED = "Enter the agent version to pin, for example 1.4.2.";
const TOO_LONG = "An agent version can be at most 64 bytes.";
const WHITESPACE =
  "An agent version must not contain spaces, tabs or line breaks.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/** A mock administrator control plane that records policy update requests. */
function controlPlane() {
  const mock = createMockTransport();
  const saves: UpdateAgentVersionPolicyRequest[] = [];
  const transport: Transport = {
    ...mock,
    unary(method, ...rest) {
      if (method.name === "UpdateAgentVersionPolicy") {
        saves.push(rest[3] as UpdateAgentVersionPolicyRequest);
      }
      return mock.unary(method, ...rest);
    },
  };
  renderConsole(SETTINGS, { transport });
  return { saves };
}

const input = () => screen.getByLabelText("Pinned version") as HTMLInputElement;
const saveButton = () =>
  screen.getByRole("button", { name: "Save policy" }) as HTMLButtonElement;

async function choosePin() {
  await screen.findByRole("radio", { name: DEFAULT }, WAIT);
  await act(async () => {
    fireEvent.click(screen.getByRole("radio", { name: PIN }));
  });
}

async function fill(value: string) {
  await act(async () => {
    fireEvent.input(input(), { target: { value } });
  });
}

async function pressEnter() {
  const field = input();
  // A browser submits the policy form when Enter is pressed in its text field.
  await act(async () => {
    fireEvent.submit(field.form!);
  });
}

const fieldWithError = (message: string) =>
  screen.getByRole("textbox", {
    name: "Pinned version",
    description: (description) => description.includes(message),
  });

describe("pinned agent version validation", () => {
  test(
    "shows a field error and sends nothing for overlong or spaced pins",
    async () => {
      const { saves } = controlPlane();
      await choosePin();
      const invalid = [
        { value: "a".repeat(65), error: TOO_LONG },
        // 21 Korean syllables are 63 UTF-8 bytes, plus two ASCII letters.
        { value: "한".repeat(21) + "ab", error: TOO_LONG },
        { value: "1. 4.2", error: WHITESPACE },
      ];
      for (const { value, error } of invalid) {
        await fill(value);
        await pressEnter();
        await waitFor(() => {
          expect(input().getAttribute("aria-invalid")).toBe("true");
          expect(fieldWithError(error)).toBe(input());
        }, WAIT);
        expect(document.activeElement).toBe(input());
        expect(screen.queryByText(REQUIRED)).toBeNull();
        expect(screen.queryByText(/invalid pinned_version/)).toBeNull();
        expect(saves).toHaveLength(0);
      }
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "asks for a blank pin and accepts exact 64-byte pins",
    async () => {
      const { saves } = controlPlane();
      await choosePin();

      await fill("   ");
      await pressEnter();
      await waitFor(() => {
        expect(input().getAttribute("aria-invalid")).toBe("true");
        expect(fieldWithError(REQUIRED)).toBe(input());
      }, WAIT);
      expect(screen.queryByText(TOO_LONG)).toBeNull();
      expect(screen.queryByText(WHITESPACE)).toBeNull();
      expect(saves).toHaveLength(0);

      const ascii64 = `1.${"a".repeat(62)}`;
      expect(new TextEncoder().encode(ascii64).byteLength).toBe(64);
      await fill(ascii64);
      await pressEnter();
      await waitFor(() => expect(saves).toHaveLength(1), WAIT);
      expect(saves[0]).toMatchObject({
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: ascii64,
      });
      await screen.findByText("Agent version policy saved.", {}, WAIT);
      await waitFor(() => expect(saveButton().disabled).toBe(false), WAIT);

      const multibyte64 = `${"한".repeat(20)}abcd`;
      expect(new TextEncoder().encode(multibyte64).byteLength).toBe(64);
      await fill(multibyte64);
      await pressEnter();
      await waitFor(() => expect(saves).toHaveLength(2), WAIT);
      expect(saves[1]).toMatchObject({
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: multibyte64,
      });
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});
