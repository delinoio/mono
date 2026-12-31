// SPDX-License-Identifier: Apache-2.0
import { createContext, useContext, type ReactNode } from "react";

/**
 * Creates one browser auth context. Call this once at module level in each
 * app; a provider of one context does not supply another context.
 */
export function createAuthContext<Auth>() {
  const AuthContext = createContext<Auth | undefined>(undefined);

  function useAuth(): Auth {
    const auth = useContext(AuthContext);
    if (auth === undefined) {
      throw new Error("useAuth needs an auth provider");
    }
    return auth;
  }

  function AuthContextProvider({
    value,
    children,
  }: {
    value: Auth;
    children: ReactNode;
  }) {
    return (
      <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
    );
  }

  return { useAuth, AuthContextProvider };
}
