// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { uuidV7 } from "./uuid.ts";

describe("uuidV7", () => {
  test("creates UUID v7 values", () => {
    const id = uuidV7(Date.UTC(2026, 0, 1));
    expect(id).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
    );
    expect(parseInt(id.slice(0, 8) + id.slice(9, 13), 16)).toBe(
      Date.UTC(2026, 0, 1),
    );
  });
});
