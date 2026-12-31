// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  invitationLink,
  secretFromFragment,
  secretFromInput,
  takeSecretFromAddress,
} from "./invitation-secret.ts";

describe("invitation secrets", () => {
  test("builds a link with the secret in the fragment and reads it back", () => {
    const link = invitationLink("https://ownsand.delino.io", "osi_a+b/c");
    expect(link).toBe(
      "https://ownsand.delino.io/invitations/accept#secret=osi_a%2Bb%2Fc",
    );
    expect(secretFromInput(link)).toBe("osi_a+b/c");
    expect(secretFromFragment(new URL(link).hash)).toBe("osi_a+b/c");
  });

  test("accepts a bare secret and rejects other text", () => {
    expect(secretFromInput(" osi_123 ")).toBe("osi_123");
    expect(secretFromInput("two words")).toBeUndefined();
    expect(
      secretFromInput("https://ownsand.delino.io/invitations/accept"),
    ).toBeUndefined();
    expect(secretFromInput("")).toBeUndefined();
  });

  test("removes the fragment from the address bar after reading it", () => {
    const calls: string[] = [];
    const secret = takeSecretFromAddress(
      {
        hash: "#secret=osi_x",
        origin: "https://ownsand.delino.io",
        pathname: "/invitations/accept",
        search: "",
      },
      {
        replaceState: (_s: unknown, _t: string, url?: string | URL | null) =>
          calls.push(String(url)),
      },
    );
    expect(secret).toBe("osi_x");
    expect(calls).toEqual(["https://ownsand.delino.io/invitations/accept"]);
  });

  test("round-trips the secret through the fragment and strips it", () => {
    const link = invitationLink("https://sandrun.delino.io", "sri_abc");
    expect(link).toBe(
      "https://sandrun.delino.io/invitations/accept#secret=sri_abc",
    );
    expect(secretFromInput(link)).toBe("sri_abc");
    expect(secretFromInput("sri_abc")).toBe("sri_abc");
    expect(secretFromInput("two words")).toBeUndefined();
    const calls: string[] = [];
    expect(
      takeSecretFromAddress(
        {
          origin: "https://sandrun.delino.io",
          pathname: "/invitations/accept",
          search: "",
          hash: "#secret=sri_abc",
        },
        { replaceState: (_d, _u, url) => calls.push(String(url)) },
      ),
    ).toBe("sri_abc");
    expect(calls).toEqual(["https://sandrun.delino.io/invitations/accept"]);
  });
});
