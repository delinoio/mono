// SPDX-License-Identifier: Apache-2.0
declare global {
  interface Window {
    moduleFixture?: "ownsand" | "sandrun" | "sandcrew";
  }
}

// Component tests can mount the product provider without a directory grant.
// All other cases use the same entry point as the deployed Console.
switch (window.moduleFixture) {
  case "ownsand":
    void import("../../products/ownsand/src/test-entry.tsx");
    break;
  case "sandrun":
    void import("../../products/sandrun/src/test-entry.tsx");
    break;
  case "sandcrew":
    void import("../../products/sandcrew/src/test-entry.tsx");
    break;
  default:
    void import("../../src/index.tsx");
}
export {};
