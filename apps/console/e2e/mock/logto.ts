// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";

export function LogtoProvider({ children }: { children: ReactNode }) {
  return children;
}
export const PersistKey = {
  IdToken: "idToken",
  SignInSession: "signInSession",
};
export const useHandleSignInCallback = () => ({});

export function useLogto() {
  return {
    isLoading: false,
    isAuthenticated: true,
    getAccessTokenOrThrow: async (resource: string) => "fixture:" + resource,
  };
}
