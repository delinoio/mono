// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { createAuthContext } from "./auth-context.tsx";

interface Auth {
  userId: string;
}

const auth: Auth = { userId: "user-1" };

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

test("supplies the value and renders the children", () => {
  const { AuthContextProvider, useAuth } = createAuthContext<Auth>();
  function Child() {
    return <span>{useAuth().userId}</span>;
  }
  render(
    <AuthContextProvider value={auth}>
      <Child />
    </AuthContextProvider>,
  );
  expect(screen.getByText("user-1")).toBeDefined();
});

test("returns the exact provider value", () => {
  const { AuthContextProvider, useAuth } = createAuthContext<Auth>();
  let seen: Auth | undefined;
  function Child() {
    seen = useAuth();
    return null;
  }
  render(
    <AuthContextProvider value={auth}>
      <Child />
    </AuthContextProvider>,
  );
  expect(seen).toBe(auth);
});

test("throws outside the provider", () => {
  const { useAuth } = createAuthContext<Auth>();
  // React logs a render error before it rethrows; keep the test output clean.
  rs.spyOn(console, "error").mockImplementation(() => {});
  function Child() {
    useAuth();
    return null;
  }
  expect(() => render(<Child />)).toThrow("useAuth needs an auth provider");
});

test("keeps the contexts of two apps isolated", () => {
  const first = createAuthContext<Auth>();
  const second = createAuthContext<Auth>();
  rs.spyOn(console, "error").mockImplementation(() => {});
  function OtherUser() {
    return <span>{second.useAuth().userId}</span>;
  }
  expect(() =>
    render(
      <first.AuthContextProvider value={auth}>
        <OtherUser />
      </first.AuthContextProvider>,
    ),
  ).toThrow("useAuth needs an auth provider");
});
