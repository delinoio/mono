// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render } from "@testing-library/react";
import { GatewayMark } from "./welcome.tsx";

afterEach(cleanup);

describe("GatewayMark", () => {
  test("renders the shared delino-ui Gateway brand mark", () => {
    const { container } = render(<GatewayMark size={28} />);
    const svg = container.querySelector("svg.dui-brand-mark.brand-mark");
    expect(svg).toBeTruthy();
    expect(svg?.getAttribute("data-product")).toBe("gateway");
    expect(svg?.getAttribute("width")).toBe("28");
    expect(svg?.getAttribute("aria-hidden")).toBe("true");
  });
});
