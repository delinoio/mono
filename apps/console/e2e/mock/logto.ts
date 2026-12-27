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
    isAuthenticated: !sessionStorage.getItem("console.signedOut"),
    signOutOrThrow: async (origin: string) => {
      sessionStorage.setItem("console.signedOut", "1");
      window.location.assign(origin);
    },
    signInOrThrow: async () => {
      sessionStorage.removeItem("console.signedOut");
      window.location.reload();
    },
    getAccessTokenOrThrow: async (resource: string) => "fixture:" + resource,
  };
}
