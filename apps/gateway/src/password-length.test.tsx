// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";

afterEach(() => {
  cleanup();
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const forms = [
  {
    mode: "accept",
    open: "Accept an invitation token",
    token: "Invitation token",
    submit: "Accept invitation",
    hint: "Choose a password of 12 to 1024 bytes.",
  },
  {
    mode: "reset",
    open: "Reset password with recovery token",
    token: "Recovery token",
    submit: "Reset password",
    hint: "Use the recovery token from your installation owner, and choose a password of 12 to 1024 bytes.",
  },
];

// The gateway counts UTF-8 bytes, so each case names its byte length.
const passwords = [
  { name: "4 CJK characters, 12 bytes", value: "アイウエ", sent: true },
  { name: "6 emoji, 24 bytes", value: "😀".repeat(6), sent: true },
  { name: "11 ASCII characters", value: "abcdefghijk", sent: false },
  { name: "12 ASCII characters", value: "abcdefghijkl", sent: true },
  { name: "1024 bytes", value: "a".repeat(1024), sent: true },
  { name: "1025 bytes", value: "a".repeat(1025), sent: false },
  {
    name: "342 CJK characters, 1026 bytes",
    value: "ア".repeat(342),
    sent: false,
  },
];

function mockGateway() {
  const calls: { action: string; password: string }[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, password: JSON.parse(inputJson).Password });
    return Response.json({ code: "unauthenticated" }, { status: 401 });
  });
  return calls;
}

function fill(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

for (const form of forms) {
  for (const password of passwords) {
    test(`the ${form.mode} form ${password.sent ? "sends" : "rejects"} ${password.name}`, async () => {
      const calls = mockGateway();
      render(<Console />);
      fireEvent.click(screen.getByRole("button", { name: form.open }));
      expect(screen.getByText(form.hint)).toBeTruthy();
      expect(screen.getByPlaceholderText("12 to 1024 bytes")).toBeTruthy();
      fill(form.token, "ticket");
      fill("Password", password.value);
      fireEvent.click(screen.getByRole("button", { name: form.submit }));
      const alert = await screen.findByRole("alert");
      if (password.sent) {
        expect(calls).toEqual([
          { action: form.mode, password: password.value },
        ]);
      } else {
        expect(alert.textContent).toBe(
          "The password must have 12 to 1024 bytes.",
        );
        expect(calls).toEqual([]);
        // The typed value stays, so that the person can correct it.
        expect(screen.getByLabelText<HTMLInputElement>("Password").value).toBe(
          password.value,
        );
      }
    });
  }
}

test("password sign-in does not apply the length rule of new passwords", async () => {
  const calls = mockGateway();
  render(<Console />);
  fill("Email address", "owner@example.org");
  fill("Password", "abc");
  fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
  await waitFor(() =>
    expect(calls).toEqual([{ action: "login", password: "abc" }]),
  );
});
