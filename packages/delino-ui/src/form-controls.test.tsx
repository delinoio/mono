// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { createSliderController } from "@ui-sdk/react/slider";
import { createRef } from "react";
import type * as React from "react";
import { renderToStaticMarkup, renderToString } from "react-dom/server";
import { forcedColorsStyles } from "./forced-colors-source.ts";
import {
  NumberInput,
  type NumberInputDraft,
  type NumberInputIntegerBoundsDraft,
} from "./number-input.tsx";
import { PasswordInput } from "./password-input.tsx";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "./segmented-control.tsx";
import { Slider } from "./slider.tsx";
import { block, findRuleBlock } from "./stylesheet-source.ts";

/** Every id that an `aria-describedby` attribute in the container references. */
function describedByIds(container: HTMLElement) {
  return Array.from(container.querySelectorAll("[aria-describedby]")).flatMap(
    (element) => element.getAttribute("aria-describedby")?.split(" ") ?? [],
  );
}

/**
 * Asserts that the control itself references the description. A reference on
 * a wrapper element names the same id and does not describe the control.
 */
function expectInputReferencesDescription(
  input: Element | null,
  description: Element | null,
) {
  expect(input).not.toBeNull();
  expect(description?.id).toBeTruthy();
  expect(input?.getAttribute("aria-describedby")?.split(" ")).toContain(
    description?.id,
  );
}

/**
 * Asserts that an empty description leaves one empty, hidden description
 * element and no `aria-describedby` id without a matching element.
 */
function expectHiddenEmptyDescription(container: HTMLElement) {
  const nodes = container.querySelectorAll(".dui-text-field-description");
  expect(nodes.length).toBe(1);
  expect(nodes[0]?.hasAttribute("hidden")).toBe(true);
  expect(nodes[0]?.textContent).toBe("");
  for (const id of describedByIds(container)) {
    expect(container.querySelector(`[id="${id}"]`)).not.toBeNull();
  }
}

afterEach(() => {
  cleanup();
});

describe("Slider", () => {
  test("names a single thumb with the label", () => {
    render(<Slider label="Volume" defaultValue={40} showValue />);

    const thumb = screen.getByRole("slider", { name: "Volume" });
    expect((thumb as HTMLInputElement).value).toBe("40");
    expect(screen.getByText("40")).toBeTruthy();
  });

  test("renders one named thumb per range value", () => {
    render(
      <Slider
        label="Price"
        defaultValue={[20, 80]}
        thumbLabels={["Minimum price", "Maximum price"]}
      />,
    );

    const minimum = screen.getByRole("slider", { name: "Minimum price" });
    const maximum = screen.getByRole("slider", { name: "Maximum price" });
    expect((minimum as HTMLInputElement).value).toBe("20");
    expect((maximum as HTMLInputElement).value).toBe("80");
    expect(screen.getAllByRole("slider").length).toBe(2);
  });

  test("names each range thumb by the label and its position without thumbLabels", () => {
    render(<Slider label="Price" defaultValue={[20, 80]} />);

    const first = screen.getByRole("slider", { name: "Price 1 of 2" });
    const second = screen.getByRole("slider", { name: "Price 2 of 2" });
    expect((first as HTMLInputElement).value).toBe("20");
    expect((second as HTMLInputElement).value).toBe("80");
    expect(first.hasAttribute("aria-label")).toBe(false);
    expect(screen.getAllByRole("slider").length).toBe(2);
  });

  test("names fallback thumbs by a React node label", () => {
    render(
      <Slider
        label={
          <>
            Nightly <em>price</em>
          </>
        }
        defaultValue={[20, 80]}
      />,
    );

    expect(
      screen.getByRole("slider", { name: "Nightly price 1 of 2" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("slider", { name: "Nightly price 2 of 2" }),
    ).toBeTruthy();
  });

  test("moves with the arrow keys", async () => {
    const values: (number | number[])[] = [];
    render(
      <Slider
        label="Volume"
        defaultValue={40}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const thumb = screen.getByRole("slider", { name: "Volume" });
    await act(async () => {
      fireEvent.keyDown(thumb, { key: "ArrowRight" });
    });
    expect(values).toEqual([41]);
    expect((thumb as HTMLInputElement).value).toBe("41");
  });

  test("keeps the step grid for 16-digit values with a step above one", async () => {
    const values: (number | number[])[] = [];
    render(
      <Slider
        label="Volume"
        min={0}
        max={2000000000000018}
        step={2}
        defaultValue={2000000000000008}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const thumb = screen.getByRole("slider", { name: "Volume" });
    await act(async () => {
      fireEvent.keyDown(thumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(thumb, { key: "End" });
    });
    expect(values).toEqual([2000000000000010, 2000000000000018]);
  });

  describe("on a wide safe-integer range with a step above one", () => {
    // The last grid point at or below MAX_SAFE_INTEGER for step 13 that starts
    // at MIN_SAFE_INTEGER. The next grid point, 9007199254740994, is outside
    // the safe-integer range.
    const lastPoint = 9007199254740981;

    function wide(
      onValueChange: (value: number | number[]) => void,
      props: Partial<React.ComponentProps<typeof Slider>> = {},
    ) {
      return (
        <Slider
          label="Volume"
          min={Number.MIN_SAFE_INTEGER}
          max={Number.MAX_SAFE_INTEGER}
          step={13}
          defaultValue={Number.MIN_SAFE_INTEGER}
          onValueChange={onValueChange}
          {...props}
        />
      );
    }

    test("keeps the last grid point when ArrowRight follows End", async () => {
      const values: (number | number[])[] = [];
      render(wide((value) => values.push(value)));

      const thumb = screen.getByRole("slider", { name: "Volume" });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "End" });
      });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowRight" });
      });
      expect(values).toEqual([lastPoint]);
      expect((thumb as HTMLInputElement).value).toBe(String(lastPoint));
    });

    test("steps one grid tick at the end and in the interior", async () => {
      const values: (number | number[])[] = [];
      render(wide((value) => values.push(value)));

      const thumb = screen.getByRole("slider", { name: "Volume" });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowRight" });
      });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "End" });
      });
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowLeft" });
      });
      expect(values).toEqual([
        Number.MIN_SAFE_INTEGER + 13,
        lastPoint,
        lastPoint - 13,
      ]);
    });

    test("selects the last grid point for a press at the right edge", async () => {
      const values: (number | number[])[] = [];
      const { container } = render(wide((value) => values.push(value)));

      const track = container.querySelector<HTMLElement>(
        '[data-slot="slider-track"]',
      );
      expect(track).not.toBeNull();
      track!.getBoundingClientRect = () => new DOMRect(0, 0, 200, 8);
      await act(async () => {
        fireEvent.pointerDown(track!, {
          button: 0,
          clientX: 200,
          clientY: 4,
          pointerId: 1,
          pointerType: "mouse",
        });
        fireEvent.pointerUp(track!, { pointerId: 1, pointerType: "mouse" });
      });
      expect(values).toEqual([lastPoint]);
    });

    test("selects the first grid point for a press at the left edge", async () => {
      const values: (number | number[])[] = [];
      const { container } = render(
        wide((value) => values.push(value), { defaultValue: lastPoint }),
      );

      const track = container.querySelector<HTMLElement>(
        '[data-slot="slider-track"]',
      );
      expect(track).not.toBeNull();
      track!.getBoundingClientRect = () => new DOMRect(0, 0, 200, 8);
      await act(async () => {
        fireEvent.pointerDown(track!, {
          button: 0,
          clientX: 0,
          clientY: 4,
          pointerId: 1,
          pointerType: "mouse",
        });
        fireEvent.pointerUp(track!, { pointerId: 1, pointerType: "mouse" });
      });
      expect(values).toEqual([Number.MIN_SAFE_INTEGER]);
    });
  });

  test("steps a small range and a fractional step as before", async () => {
    const small: (number | number[])[] = [];
    const { unmount } = render(
      <Slider
        label="Small"
        min={0}
        max={100}
        step={7}
        defaultValue={0}
        onValueChange={(value) => small.push(value)}
      />,
    );
    const smallThumb = screen.getByRole("slider", { name: "Small" });
    await act(async () => {
      fireEvent.keyDown(smallThumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(smallThumb, { key: "End" });
    });
    await act(async () => {
      fireEvent.keyDown(smallThumb, { key: "ArrowRight" });
    });
    expect(small).toEqual([7, 98]);
    unmount();

    const fractional: (number | number[])[] = [];
    render(
      <Slider
        label="Fractional"
        min={0}
        max={1}
        step={0.1}
        defaultValue={0}
        onValueChange={(value) => fractional.push(value)}
      />,
    );
    const fractionalThumb = screen.getByRole("slider", { name: "Fractional" });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "ArrowRight" });
    });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "End" });
    });
    await act(async () => {
      fireEvent.keyDown(fractionalThumb, { key: "ArrowRight" });
    });
    expect(fractional).toEqual([0.1, 0.2, 1]);
  });

  test("names a one-value array thumb with the label, not thumbLabels", () => {
    const { rerender } = render(
      <Slider label="Price" defaultValue={[20]} thumbLabels={["Min"]} />,
    );

    const thumb = screen.getByRole("slider", { name: "Price" });
    expect((thumb as HTMLInputElement).value).toBe("20");
    expect(thumb.hasAttribute("aria-label")).toBe(false);
    expect(screen.queryByRole("slider", { name: "Min" })).toBeNull();
    expect(screen.getAllByRole("slider").length).toBe(1);

    rerender(
      <Slider
        label="Price"
        value={[30]}
        onValueChange={() => {}}
        thumbLabels={["Min"]}
      />,
    );
    const controlled = screen.getByRole("slider", { name: "Price" });
    expect((controlled as HTMLInputElement).value).toBe("30");
    expect(controlled.hasAttribute("aria-label")).toBe(false);
    expect(screen.queryByRole("slider", { name: "Min" })).toBeNull();
  });

  test("moves a one-value array thumb and reports an array", async () => {
    const values: (number | number[])[] = [];
    render(
      <Slider
        label="Price"
        defaultValue={[20]}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () => {
      fireEvent.keyDown(screen.getByRole("slider", { name: "Price" }), {
        key: "ArrowRight",
      });
    });
    expect(values).toEqual([[21]]);
  });

  describe("when a controlled Slider changes props", () => {
    function price(props: Partial<React.ComponentProps<typeof Slider>>) {
      return (
        <form>
          <Slider
            label="Price"
            name="price"
            locale="en-US"
            showValue
            {...props}
          />
        </form>
      );
    }

    const thumbs = () => screen.getAllByRole<HTMLInputElement>("slider");
    const formValue = () => new FormData(thumbs()[0].form!).getAll("price");

    test.each([
      { scenario: "a controlled NaN", props: { value: NaN }, expected: "0" },
      {
        scenario: "a controlled NaN with a custom minimum",
        props: { value: NaN, min: 10 },
        expected: "10",
      },
      {
        scenario: "a NaN default",
        props: { defaultValue: NaN },
        expected: "0",
      },
      {
        scenario: "a NaN default with a custom minimum",
        props: { defaultValue: NaN, min: 10 },
        expected: "10",
      },
      {
        scenario: "a finite controlled value and a NaN default",
        props: { value: 40, defaultValue: NaN },
        expected: "40",
      },
    ])("renders $scenario on the server", ({ props, expected }) => {
      const container = document.createElement("div");
      container.innerHTML = renderToStaticMarkup(price(props));
      expect(
        container.querySelector("input[type=range]")?.getAttribute("value"),
      ).toBe(expected);
      expect(container.querySelector("output")?.textContent).toBe(expected);
    });

    test("uses the current minimum for a controlled scalar NaN", () => {
      const { rerender } = render(price({ value: NaN, min: 10 }));
      const thumb = thumbs()[0];
      expect(thumb.value).toBe("10");
      expect(formValue()).toEqual(["10"]);

      rerender(price({ value: 40, min: 10 }));
      expect(thumb.value).toBe("40");

      rerender(price({ value: NaN, min: 15 }));
      expect(thumbs()).toEqual([thumb]);
      expect(thumb.value).toBe("15");
      expect(formValue()).toEqual(["15"]);
      expect(screen.getByText("15")).toBeTruthy();

      rerender(price({ value: [], defaultValue: NaN, min: 15 }));
      expect(thumbs()[0].value).toBe("15");
      expect(formValue()).toEqual(["15"]);
    });

    test("preserves the native reset target when a scalar default becomes NaN", async () => {
      const { rerender } = render(price({ defaultValue: 40 }));
      const thumb = thumbs()[0];
      await act(async () => {
        fireEvent.keyDown(thumb, { key: "ArrowRight" });
      });
      expect(formValue()).toEqual(["41"]);

      rerender(price({ defaultValue: NaN }));
      expect(thumb.value).toBe("41");
      await act(async () => {
        thumb.form!.reset();
      });
      await waitFor(() => expect(formValue()).toEqual(["40"]));
      expect(thumb.value).toBe("40");
      expect(screen.getByText("40")).toBeTruthy();
    });

    test("keeps the focused single thumb when a range is supplied", () => {
      const { rerender } = render(price({ value: 40 }));
      const thumb = screen.getByRole<HTMLInputElement>("slider", {
        name: "Price",
      });
      thumb.focus();

      rerender(price({ value: [20, 80] }));
      expect(thumbs()).toEqual([thumb]);
      expect(thumb.value).toBe("40");
      expect(document.activeElement).toBe(thumb);
      expect(formValue()).toEqual(["40"]);

      rerender(price({ value: [50] }));
      expect(thumb.value).toBe("50");
      rerender(price({ value: 60 }));
      expect(thumb.value).toBe("60");
      expect(document.activeElement).toBe(thumb);
    });

    test("keeps the last compatible controlled range until a range or empty array arrives", () => {
      const { rerender } = render(price({ value: [20, 80] }));
      rerender(price({ value: [20, 50, 80] }));
      const upper = screen.getByRole("slider", { name: "Price 3 of 3" });
      upper.focus();

      for (const value of [40, [40], NaN]) {
        rerender(price({ value }));
        expect(thumbs().map((thumb) => thumb.value)).toEqual([
          "20",
          "50",
          "80",
        ]);
        expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBe(
          upper,
        );
        expect(document.activeElement).toBe(upper);
        expect(formValue()).toEqual(["20/50/80"]);
      }

      rerender(price({ value: [25, 75] }));
      expect(thumbs().map((thumb) => thumb.value)).toEqual(["25", "75"]);
      expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();

      rerender(price({ value: [] }));
      expect(thumbs().map((thumb) => thumb.value)).toEqual(["0"]);
      rerender(price({ value: 30 }));
      expect(screen.getByRole("slider", { name: "Price" })).toBeTruthy();
      expect(formValue()).toEqual(["30"]);
    });

    test.each([
      {
        value: [20, 80],
        uncontrolled: {},
        thumbLabels: undefined,
        upperName: "Price 2 of 2",
      },
      {
        value: [20, 50, 80],
        uncontrolled: { value: undefined },
        thumbLabels: ["Low", "Middle", "High"],
        upperName: "High",
      },
    ])(
      "releases control while keeping the $upperName thumb interactive",
      async ({ value, uncontrolled, thumbLabels, upperName }) => {
        const { rerender } = render(price({ value, thumbLabels }));
        const upper = screen.getByRole("slider", { name: upperName });
        upper.focus();
        const ids = thumbs().map((thumb) => thumb.id);

        rerender(price({ ...uncontrolled, thumbLabels }));
        expect(screen.getByRole("group", { name: "Price" })).toBeTruthy();
        expect(thumbs().map((thumb) => thumb.id)).toEqual(ids);
        expect(new Set(ids).size).toBe(value.length);
        expect(screen.getByRole("slider", { name: upperName })).toBe(upper);
        expect(document.activeElement).toBe(upper);
        expect(screen.getByText(value.join(" – "))).toBeTruthy();
        expect(formValue()).toEqual([value.join("/")]);

        await act(async () => {
          fireEvent.keyDown(upper, { key: "ArrowRight" });
        });
        const edited = [...value.slice(0, -1), 81];
        expect(thumbs().map((thumb) => thumb.value)).toEqual(
          edited.map(String),
        );
        expect(screen.getByText(edited.join(" – "))).toBeTruthy();
        expect(formValue()).toEqual([edited.join("/")]);
      },
    );

    test.each([
      {
        mode: "single-thumb",
        value: 20,
        incompatible: [30, 70],
        suffix: [] as number[],
      },
      {
        mode: "range",
        value: [20, 80],
        incompatible: 30,
        suffix: [80],
      },
    ])(
      "ignores incompatible $mode values without taking control after release",
      async ({ value, incompatible, suffix }) => {
        const onValueChange = rs.fn();
        const { rerender, container } = render(price({ value, onValueChange }));
        const originalThumbs = thumbs();
        const first = originalThumbs[0];
        first.focus();

        const expectValue = (firstValue: number, changes: number) => {
          const values = [firstValue, ...suffix];
          const currentThumbs = thumbs();
          expect(currentThumbs).toHaveLength(originalThumbs.length);
          for (const [index, thumb] of currentThumbs.entries()) {
            expect(thumb).toBe(originalThumbs[index]);
          }
          expect(document.activeElement).toBe(first);
          expect(currentThumbs.map((thumb) => thumb.value)).toEqual(
            values.map(String),
          );
          expect(container.querySelector("output")?.textContent).toBe(
            values.join(" – "),
          );
          expect(formValue()).toEqual([values.join("/")]);
          expect(onValueChange).toHaveBeenCalledTimes(changes);
        };
        const pressRight = async () => {
          await act(async () => {
            fireEvent.keyDown(first, { key: "ArrowRight" });
          });
        };

        rerender(price({ value: incompatible, onValueChange }));
        expectValue(20, 0);
        await pressRight();
        expectValue(20, 1);

        rerender(price({ onValueChange }));
        await pressRight();
        expectValue(21, 2);

        rerender(price({ value: incompatible, onValueChange }));
        expectValue(21, 2);
        await pressRight();
        expectValue(22, 3);

        rerender(price({ value, onValueChange }));
        expectValue(20, 3);
        await pressRight();
        expectValue(20, 4);

        rerender(price({ onValueChange }));
        await pressRight();
        rerender(price({ value: incompatible, onValueChange }));
        expectValue(21, 5);

        rerender(price({ value: [], onValueChange }));
        expect(thumbs()).toHaveLength(1);
        expect(thumbs()[0]).not.toBe(first);
        expect(document.activeElement).not.toBe(first);
        expect(formValue()).toEqual(["0"]);
        expect(container.querySelector("output")?.textContent).toBe("0");
        expect(onValueChange).toHaveBeenCalledTimes(5);
      },
    );

    test("keeps the original range default as the native reset target on control release", async () => {
      const defaultValue = [10, 90];
      const { rerender } = render(price({ value: [20, 80], defaultValue }));
      rerender(price({ defaultValue }));
      const lower = screen.getByRole<HTMLInputElement>("slider", {
        name: "Price 1 of 2",
      });

      await act(async () => {
        fireEvent.keyDown(lower, { key: "ArrowRight" });
      });
      expect(formValue()).toEqual(["21/80"]);

      await act(async () => {
        lower.form!.reset();
      });
      await waitFor(() =>
        expect(thumbs().map((thumb) => thumb.value)).toEqual(["10", "90"]),
      );
      expect(formValue()).toEqual(["10/90"]);
    });
  });

  test.each<{
    defaultValue: number | number[];
    rejected: number[][];
    expected: [number | number[], number | number[]];
  }>([
    { defaultValue: [40], rejected: [[25, 75], []], expected: [[50], [60]] },
    { defaultValue: 40, rejected: [[25, 75], []], expected: [50, 60] },
  ])(
    "keeps controller writes and form data aligned for a single thumb starting at $defaultValue",
    async ({ defaultValue, rejected, expected }) => {
      const controller = createSliderController();
      const changes: (number | number[])[] = [];
      render(
        <form>
          <Slider
            label="Price"
            name="price"
            defaultValue={defaultValue}
            controller={controller}
            onValueChange={(value) => changes.push(value)}
            showValue
            locale="en-US"
          />
        </form>,
      );
      const thumb = screen.getByRole<HTMLInputElement>("slider", {
        name: "Price",
      });
      const form = thumb.form!;
      thumb.focus();

      function expectValue(liveValue: number | number[], displayed: string) {
        expect(controller.getValue()).toEqual(liveValue);
        expect(screen.getAllByRole("slider")).toEqual([thumb]);
        expect(document.activeElement).toBe(thumb);
        expect(thumb.value).toBe(displayed);
        expect(screen.getByText(displayed)).toBeTruthy();
        expect(new FormData(form).getAll("price")).toEqual([displayed]);
      }

      for (const value of rejected) {
        await act(async () => {
          expect(controller.setValue(value)).toBe(false);
        });
        expect(changes).toEqual([]);
        expectValue(defaultValue, "40");
      }

      await act(async () => {
        expect(controller.setValue(50)).toBe(true);
      });
      expectValue(expected[0], "50");

      await act(async () => {
        expect(controller.setValue([60])).toBe(true);
      });
      expectValue(expected[1], "60");
      expect(changes).toEqual(expected);
    },
  );

  describe("when a controller changes the range values", () => {
    const thumbs = () =>
      screen.getAllByRole("slider") as unknown as HTMLInputElement[];
    const thumbValues = () => thumbs().map((thumb) => thumb.value);

    test("adds a thumb for an accepted update and removes it again", async () => {
      const controller = createSliderController();
      render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          controller={controller}
          showValue
        />,
      );
      expect(thumbValues()).toEqual(["20", "80"]);

      let accepted = false;
      await act(async () => {
        accepted = controller.setValue([20, 50, 80]);
      });

      expect(accepted).toBe(true);
      expect(thumbValues()).toEqual(["20", "50", "80"]);
      for (const position of [1, 2, 3]) {
        expect(
          screen.getByRole("slider", { name: `Price ${position} of 3` }),
        ).toBeTruthy();
      }
      expect(screen.queryByRole("slider", { name: /of 2/ })).toBeNull();

      await act(async () => {
        controller.focus(2);
      });
      expect(document.activeElement).toBe(
        screen.getByRole("slider", { name: "Price 3 of 3" }),
      );

      await act(async () => {
        accepted = controller.setValue([25, 75]);
      });

      expect(accepted).toBe(true);
      expect(thumbValues()).toEqual(["25", "75"]);
      expect(screen.getByRole("slider", { name: "Price 1 of 2" })).toBeTruthy();
      expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();
      expect(screen.queryByRole("slider", { name: /of 3/ })).toBeNull();
    });

    test("rejects incompatible writes after the range grows", async () => {
      const controller = createSliderController();
      const { container } = render(
        <form>
          <Slider
            label="Price"
            name="price"
            defaultValue={[20, 80]}
            controller={controller}
            showValue
            locale="en-US"
          />
        </form>,
      );
      const form = container.querySelector("form")!;
      const indicator = container.querySelector<HTMLElement>(
        ".dui-slider-indicator",
      )!;

      await act(async () => {
        expect(controller.setValue([20, 50, 80])).toBe(true);
      });
      const upper = screen.getByRole("slider", { name: "Price 3 of 3" });
      upper.focus();

      for (const value of [40, [], [40]]) {
        await act(async () => {
          expect(controller.setValue(value)).toBe(false);
        });
        expect(controller.getValue()).toEqual([20, 50, 80]);
        expect(thumbValues()).toEqual(["20", "50", "80"]);
        expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBe(
          upper,
        );
        expect(document.activeElement).toBe(upper);
        expect(screen.getByText("20 – 50 – 80")).toBeTruthy();
        expect(
          indicator.style.getPropertyValue("--slider-indicator-size"),
        ).toBe("60%");
        expect(new FormData(form).getAll("price")).toEqual(["20/50/80"]);
      }

      await act(async () => {
        expect(controller.setValue([25, 75])).toBe(true);
      });
      expect(thumbValues()).toEqual(["25", "75"]);
      expect(new FormData(form).getAll("price")).toEqual(["25/75"]);
    });

    test("keeps explicit thumb names and numbers the other thumbs by the new total", async () => {
      const controller = createSliderController();
      render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          thumbLabels={["Min"]}
          controller={controller}
        />,
      );

      await act(async () => {
        controller.setValue([20, 50, 80]);
      });

      expect(thumbValues()).toEqual(["20", "50", "80"]);
      const first = screen.getByRole("slider", { name: "Min" });
      expect(first.getAttribute("aria-label")).toBe("Min");
      expect(first.hasAttribute("aria-labelledby")).toBe(false);
      expect(screen.getByRole("slider", { name: "Price 2 of 3" })).toBeTruthy();
      expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBeTruthy();
    });

    test("follows an accepted update of a controlled range", async () => {
      const controller = createSliderController();
      const values: (number | number[])[] = [];
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          controller={controller}
          onValueChange={(value) => values.push(value)}
        />,
      );

      let accepted = false;
      await act(async () => {
        accepted = controller.setValue([20, 50, 80]);
      });
      expect(accepted).toBe(true);
      expect(values).toEqual([[20, 50, 80]]);

      rerender(
        <Slider
          label="Price"
          value={[20, 50, 80]}
          controller={controller}
          onValueChange={(value) => values.push(value)}
        />,
      );

      expect(thumbValues()).toEqual(["20", "50", "80"]);
      expect(screen.getByRole("slider", { name: "Price 3 of 3" })).toBeTruthy();
    });

    test("keeps the thumbs, names and values when the update is canceled", async () => {
      const controller = createSliderController();
      const changes: unknown[] = [];
      render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          controller={controller}
          onValueChange={(value, details) => {
            changes.push([value, details.reason]);
            details.cancel();
          }}
        />,
      );

      let accepted = true;
      await act(async () => {
        accepted = controller.setValue([20, 50, 80]);
      });

      expect(accepted).toBe(false);
      expect(changes).toEqual([[[20, 50, 80], "imperative"]]);
      expect(thumbValues()).toEqual(["20", "80"]);
      expect(screen.getByRole("slider", { name: "Price 1 of 2" })).toBeTruthy();
      expect(screen.getByRole("slider", { name: "Price 2 of 2" })).toBeTruthy();
      expect(screen.queryByRole("slider", { name: /of 3/ })).toBeNull();
    });

    test("still ignores a later defaultValue and keeps the committed values", async () => {
      const controller = createSliderController();
      const { rerender } = render(
        <Slider
          label="Price"
          defaultValue={[20, 80]}
          controller={controller}
        />,
      );
      await act(async () => {
        controller.setValue([20, 50, 80]);
      });

      rerender(
        <Slider label="Price" defaultValue={[1, 2]} controller={controller} />,
      );

      expect(thumbValues()).toEqual(["20", "50", "80"]);
    });
  });

  function expectOneDefaultThumb(container: HTMLElement) {
    const thumbs = screen.getAllByRole("slider");
    expect(thumbs.length).toBe(1);
    const thumb = screen.getByRole("slider", { name: "Price" });
    expect(thumb.getAttribute("value")).toBe("0");
    expect((thumb as HTMLInputElement).value).toBe("0");

    const hidden = container.querySelector('input[type="hidden"]');
    expect((hidden as HTMLInputElement | null)?.value).toBe("0");

    const indicator = container.querySelector(".dui-slider-indicator");
    const style = indicator?.getAttribute("style") ?? "";
    expect(style).not.toContain("NaN");
    expect(style).toContain("--slider-indicator-size: 0%");

    const label = container.querySelector("label");
    const labelFor = label?.getAttribute("for");
    expect(labelFor).toBeTruthy();
    expect(container.querySelector(`[id="${labelFor}"]`)).not.toBeNull();
  }

  test("renders one thumb for a controlled empty array value", () => {
    const { container } = render(
      <Slider label="Price" value={[]} onValueChange={() => {}} showValue />,
    );

    expectOneDefaultThumb(container);
    expect(container.querySelector(".dui-slider-value")?.textContent).toBe("0");
  });

  test("renders one thumb for an uncontrolled empty array defaultValue", () => {
    const { container } = render(<Slider label="Price" defaultValue={[]} />);

    expectOneDefaultThumb(container);
  });

  test("shows one thumb with the new value after an empty array value is replaced", () => {
    const { rerender } = render(
      <Slider label="Price" value={[]} onValueChange={() => {}} />,
    );
    expect(screen.getAllByRole("slider").length).toBe(1);

    rerender(<Slider label="Price" value={[20]} onValueChange={() => {}} />);

    expect(screen.getAllByRole("slider").length).toBe(1);
    expect(
      (screen.getByRole("slider", { name: "Price" }) as HTMLInputElement).value,
    ).toBe("20");
  });

  describe("when an uncontrolled defaultValue changes after mount", () => {
    const sliderValues = () =>
      screen
        .getAllByRole("slider")
        .map((thumb) => (thumb as HTMLInputElement).value);

    test.each([
      ["a number", 40],
      ["an empty array", []],
    ])("keeps two thumbs when the default becomes %s", (_name, next) => {
      const { rerender } = render(
        <Slider label="Price" defaultValue={[20, 80]} />,
      );

      rerender(<Slider label="Price" defaultValue={next} />);

      expect(sliderValues()).toEqual(["20", "80"]);
      for (const thumb of screen.getAllByRole("slider")) {
        expect(thumb.getAttribute("aria-labelledby")).toMatch(/\S+ \S+-\d/);
      }
    });

    test.each([
      {
        initial: 20,
        nextDefault: 40,
        incompatible: [20, 80],
        firstName: "Price",
        edited: ["21"],
        reset: ["40"],
      },
      {
        initial: [20, 80],
        nextDefault: [30, 70],
        incompatible: [20, 50, 80],
        firstName: "Price 1 of 2",
        edited: ["21", "80"],
        reset: ["30", "70"],
      },
    ])(
      "uses the last compatible default when a form resets $firstName",
      async ({
        initial,
        nextDefault,
        incompatible,
        firstName,
        edited,
        reset,
      }) => {
        const changes: unknown[] = [];
        const price = (defaultValue?: number | number[]) => (
          <form>
            <Slider
              label="Price"
              name="price"
              defaultValue={defaultValue}
              onValueChange={(value, details) =>
                changes.push([value, details.reason])
              }
            />
          </form>
        );
        const { rerender } = render(price(initial));
        const first = screen.getByRole<HTMLInputElement>("slider", {
          name: firstName,
        });
        const form = first.form!;
        first.focus();
        await act(async () => {
          fireEvent.keyDown(first, { key: "ArrowRight" });
        });

        for (const next of [nextDefault, undefined, [], incompatible]) {
          rerender(price(next));
          expect(screen.getByRole("slider", { name: firstName })).toBe(first);
          expect(document.activeElement).toBe(first);
          expect(sliderValues()).toEqual(edited);
          expect(new FormData(form).getAll("price")).toEqual([
            edited.join("/"),
          ]);
        }

        await act(async () => {
          form.reset();
        });
        await waitFor(() => expect(sliderValues()).toEqual(reset));
        expect(new FormData(form).getAll("price")).toEqual([reset.join("/")]);
        expect(changes.at(-1)).toEqual([nextDefault, "reset"]);
      },
    );

    test("uses the new default after an empty array value resets the slider", () => {
      const { rerender } = render(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );

      rerender(
        <Slider
          label="Price"
          value={[]}
          defaultValue={[10, 50]}
          onValueChange={() => {}}
        />,
      );

      expect(sliderValues()).toEqual(["10", "50"]);
    });
  });

  describe("when an empty array replaces a value", () => {
    function thumbValues() {
      return screen
        .getAllByRole("slider")
        .map((thumb) => (thumb as HTMLInputElement).value);
    }

    test("resets a range to one default thumb", async () => {
      const values: (number | number[])[] = [];
      const onValueChange = (value: number | number[]) => values.push(value);
      const { container, rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          onValueChange={onValueChange}
          showValue
        />,
      );
      expect(thumbValues()).toEqual(["20", "80"]);

      rerender(
        <Slider
          label="Price"
          value={[]}
          onValueChange={onValueChange}
          showValue
        />,
      );

      expectOneDefaultThumb(container);
      expect(container.querySelector(".dui-slider-value")?.textContent).toBe(
        "0",
      );

      await act(async () => {
        fireEvent.keyDown(screen.getByRole("slider", { name: "Price" }), {
          key: "ArrowRight",
        });
      });
      expect(values).toEqual([1]);
    });

    test("resets to min", () => {
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          min={10}
          onValueChange={() => {}}
        />,
      );

      rerender(
        <Slider label="Price" value={[]} min={10} onValueChange={() => {}} />,
      );

      expect(thumbValues()).toEqual(["10"]);
    });

    test("resets to defaultValue", () => {
      const { rerender } = render(
        <Slider
          label="Price"
          value={[20, 80]}
          defaultValue={40}
          onValueChange={() => {}}
        />,
      );

      rerender(
        <Slider
          label="Price"
          value={[]}
          defaultValue={40}
          onValueChange={() => {}}
        />,
      );

      expect(thumbValues()).toEqual(["40"]);
    });

    test("shows a range again after the empty array", () => {
      const { rerender } = render(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );
      rerender(<Slider label="Price" value={[]} onValueChange={() => {}} />);
      expect(thumbValues()).toEqual(["0"]);

      rerender(
        <Slider label="Price" value={[20, 80]} onValueChange={() => {}} />,
      );

      expect(thumbValues()).toEqual(["20", "80"]);
    });
  });

  test.each([
    {
      scenario: "a lower space",
      thumbLabels: [" ", " Maximum price "],
      fallbackName: "Price 1 of 2",
      explicitName: "Maximum price",
    },
    {
      scenario: "an upper tab and newline",
      thumbLabels: [" Minimum price ", "\t\n"],
      fallbackName: "Price 2 of 2",
      explicitName: "Minimum price",
    },
    {
      scenario: "an empty upper label",
      thumbLabels: [" Minimum price ", ""],
      fallbackName: "Price 2 of 2",
      explicitName: "Minimum price",
    },
    {
      scenario: "an omitted upper label",
      thumbLabels: [" Minimum price "],
      fallbackName: "Price 2 of 2",
      explicitName: "Minimum price",
    },
  ])(
    "names a range thumb with the positional fallback for $scenario",
    ({ thumbLabels, fallbackName, explicitName }) => {
      const { container } = render(
        <Slider
          label={<span>Price</span>}
          defaultValue={[20, 80]}
          thumbLabels={thumbLabels}
        />,
      );

      const group = screen.getByRole("group", { name: "Price" });
      const fallback = screen.getByRole("slider", { name: fallbackName });
      expect(fallback.hasAttribute("aria-label")).toBe(false);
      expect(
        fallback
          .getAttribute("aria-labelledby")
          ?.split(" ")
          .map((id) => document.getElementById(id)),
      ).toEqual([
        container.querySelector("label"),
        screen.getByText(fallbackName.slice("Price ".length)),
      ]);

      const explicit = screen.getByRole("slider", { name: explicitName });
      expect(explicit.getAttribute("aria-label")).toBe(` ${explicitName} `);
      expect(explicit.hasAttribute("aria-labelledby")).toBe(false);
      expect(group.contains(fallback)).toBe(true);
      expect(group.contains(explicit)).toBe(true);
    },
  );

  test("references a description that is the number 0 or non-empty", async () => {
    for (const description of [0, "Help text"]) {
      const { container, unmount } = render(
        <Slider label="Volume" defaultValue={40} description={description} />,
      );
      await act(async () => {});

      const element = container.querySelector(".dui-text-field-description");
      expect(element?.hasAttribute("hidden")).toBe(false);
      expect(element?.textContent).toBe(String(description));
      expectInputReferencesDescription(screen.getByRole("slider"), element);
      unmount();
    }
  });

  test("references a range description from the group and hides empty ones", async () => {
    const empty = render(
      <Slider label="Price" defaultValue={[20, 80]} description="" />,
    );
    await act(async () => {});
    expectHiddenEmptyDescription(empty.container);
    empty.unmount();

    render(
      <Slider label="Price" defaultValue={[20, 80]} description="Per night" />,
    );
    await act(async () => {});

    const group = screen.getByRole("group", { name: "Price" });
    const description = screen.getByText("Per night");
    expect(description.id).toBeTruthy();
    expect(group.getAttribute("aria-describedby")).toBe(description.id);
  });
});

describe("NumberInput", () => {
  test("keeps the group from being stretched by a flex or grid parent", () => {
    // happy-dom computes no layout, so the stylesheet text is checked. Without
    // `align-self`, the SDK's flex column root stretches the group across the
    // field. Without `justify-self`, a grid root with the default `justify-items`
    // does the same on the inline axis.
    const group = block(".dui-number-input-group");
    expect(group).toContain("align-self: flex-start");
    expect(group).toContain("justify-self: flex-start");
  });

  test("steps the value with its buttons", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={1}
        min={1}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Tickets" });
    expect((input as HTMLInputElement).value).toBe("1");
    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    expect(decrease.hasAttribute("data-disabled")).toBe(true);

    await act(async () => {
      fireEvent.click(increase);
    });
    expect(values).toEqual([2]);
  });

  test("steps back to the minimum with a zero-detail Decrease click", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={1}
        min={1}
        max={3}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Tickets" });
    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    expect(decrease.hasAttribute("data-disabled")).toBe(true);

    await act(async () => {
      fireEvent.click(increase);
    });
    expect(values).toEqual([2]);
    expect(decrease.hasAttribute("data-disabled")).toBe(false);

    // fireEvent.click dispatches a click event whose detail is 0, the shape of
    // a keyboard-activated or assistive-technology click.
    await act(async () => {
      fireEvent.click(decrease);
    });
    expect(values).toEqual([2, 1]);
    expect((input as HTMLInputElement).value).toBe("1");
    expect(decrease.hasAttribute("data-disabled")).toBe(true);
  });

  test("keeps exact step offsets for 16-digit values with a step above one", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={2000000000000004}
        min={0}
        max={2000000000000040}
        step={2}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Increase" }));
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Decrease" }));
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Decrease" }));
    });
    expect(values).toEqual([
      2000000000000006, 2000000000000004, 2000000000000002,
    ]);
  });

  test("steps by one across the full signed safe-integer range", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    await act(async () => fireEvent.click(increase));
    await act(async () => fireEvent.click(increase));
    await act(async () => fireEvent.click(decrease));
    await act(async () => fireEvent.click(decrease));
    await act(async () => fireEvent.click(decrease));
    expect(values).toEqual([1, 2, 1, 0, -1]);
  });

  test("steps with the arrow keys across the full signed safe-integer range", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Tickets" });
    await act(async () => fireEvent.keyDown(input, { key: "ArrowUp" }));
    await act(async () => fireEvent.keyDown(input, { key: "ArrowUp" }));
    await act(async () => fireEvent.keyDown(input, { key: "ArrowDown" }));
    expect(values).toEqual([1, 2, 1]);
  });

  test("reaches the safe-integer maximum without overshooting it", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={Number.MAX_SAFE_INTEGER - 1}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const increase = screen.getByRole("button", { name: "Increase" });
    await act(async () => fireEvent.click(increase));
    expect(values).toEqual([Number.MAX_SAFE_INTEGER]);
    expect(increase.hasAttribute("data-disabled")).toBe(true);
  });

  test("keeps Increase available at zero when the maximum is one", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={1}
        onValueChange={(value) => values.push(value)}
      />,
    );

    const increase = screen.getByRole("button", { name: "Increase" });
    expect(increase.hasAttribute("data-disabled")).toBe(false);
    await act(async () => fireEvent.click(increase));
    expect(values).toEqual([1]);
  });

  test("keeps a typed safe integer on the unit grid after Enter and blur", async () => {
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={Number.MIN_SAFE_INTEGER}
        max={Number.MAX_SAFE_INTEGER}
        locale="en-US"
      />,
    );

    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () =>
      fireEvent.input(input, { target: { value: "9007199254740990" } }),
    );
    await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("9,007,199,254,740,990");
  });

  test("still cleans up fractional step offsets", async () => {
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0.2}
        min={0}
        step={0.1}
        onValueChange={(value) => values.push(value)}
      />,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Increase" }));
    });
    expect(values).toEqual([0.3]);
  });

  test("marks the field invalid and shows the error message", () => {
    render(<NumberInput label="Tickets" error="Choose at least one." />);

    expect(screen.getByText("Choose at least one.")).toBeTruthy();
    expect(
      screen
        .getByRole("textbox", { name: "Tickets" })
        .getAttribute("aria-invalid"),
    ).toBe("true");
  });

  test.each([
    { lang: "x-project", browser: "en-US", locale: undefined, value: "1.5" },
    { lang: "i-default", browser: "en-US", locale: undefined, value: "1.5" },
    { lang: "x-project", browser: "de-DE", locale: undefined, value: "1,5" },
    {
      lang: "i-default",
      browser: "i-default",
      locale: undefined,
      value: "1.5",
    },
    { lang: "de-DE", browser: "en-US", locale: undefined, value: "1,5" },
    { lang: "en-US", browser: "de-DE", locale: undefined, value: "1.5" },
    { lang: "x-project", browser: "en-US", locale: "de-DE", value: "1,5" },
    { lang: "en-US", browser: "en-US", locale: "de-DE", value: "1,5" },
  ])(
    "preserves $value through Enter and blur with lang=$lang, browser=$browser and locale=$locale",
    async ({ lang, browser, locale, value }) => {
      using languages = rs.spyOn(navigator, "languages", "get");
      languages.mockReturnValue([browser]);
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <div lang={lang}>
          <NumberInput
            label="Amount"
            defaultValue={4}
            locale={locale}
            draftRef={draftRef}
            onValueCommit={onValueCommit}
          />
        </div>,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      const windowError = rs.fn();
      window.addEventListener("error", windowError);
      try {
        await act(async () => fireEvent.input(input, { target: { value } }));
        expect(draftRef.current?.hasFraction()).toBe(true);

        await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
        expect(input.value).toBe(value);

        await act(async () => fireEvent.blur(input));
        expect(input.value).toBe(value);
        expect(onValueCommit).not.toHaveBeenCalled();
        expect(windowError).not.toHaveBeenCalled();
      } finally {
        window.removeEventListener("error", windowError);
      }
    },
  );

  test.each([
    { value: "\u0663", invalid: false },
    { value: "\u0663.\u0665", invalid: true },
    { value: "\u0661\u0661", invalid: true },
    { value: "\u0660", invalid: true },
  ])(
    "validates the draft $value with the Arabic-Indic numbering system (invalid: $invalid)",
    async ({ value, invalid }) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          locale="en"
          format={{ numberingSystem: "arab" }}
          min={1}
          max={10}
          defaultValue={5}
          draftRef={draftRef}
          validateDraftBounds
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.isInvalid()).toBe(invalid);

      await act(async () => fireEvent.blur(input));
      if (invalid) {
        expect(input.value).toBe(value);
        expect(onValueCommit).not.toHaveBeenCalled();
      } else {
        expect(onValueCommit).toHaveBeenCalledTimes(1);
        expect(onValueCommit.mock.calls[0]?.[0]).toBe(3);
        expect(input.value).toBe(value);
      }
    },
  );

  test.each([
    { value: `1.${"9".repeat(309)}`, fraction: true },
    { value: `1.${"0".repeat(309)}`, fraction: false },
    { value: `1.${"0".repeat(309)}1`, fraction: true },
    { value: "12", fraction: false },
  ])(
    "reports fraction=$fraction for a long draft",
    async ({ value, fraction }) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          locale="en-US"
          defaultValue={4}
          draftRef={draftRef}
          validateDraftBounds
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(fraction);
      expect(draftRef.current?.isInvalid()).toBe(fraction);

      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      await act(async () => fireEvent.blur(input));
      if (fraction) {
        expect(input.value).toBe(value);
        expect(onValueCommit).not.toHaveBeenCalled();
      }
    },
  );

  test.each([
    { action: "Enter", value: "2", committed: 2 },
    { action: "blur", value: "2", committed: 2 },
    { action: "Enter", value: "", committed: null },
    { action: "blur", value: "", committed: null },
  ])(
    "commits $value as $committed on $action under an unusable language tag",
    async ({ action, value, committed }) => {
      using languages = rs.spyOn(navigator, "languages", "get");
      languages.mockReturnValue(["en-US"]);
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <div lang="i-default">
          <NumberInput
            label="Amount"
            defaultValue={4}
            draftRef={draftRef}
            onValueCommit={onValueCommit}
          />
        </div>,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(false);

      await act(async () => {
        if (action === "Enter") {
          fireEvent.keyDown(input, { key: "Enter" });
        } else {
          fireEvent.blur(input);
        }
      });

      expect(input.value).toBe(value);
      expect(onValueCommit).toHaveBeenCalledExactlyOnceWith(
        committed,
        expect.anything(),
      );
    },
  );

  test.each(
    [
      { locale: "fr-FR", value: "1024.0000000000000001" },
      { locale: "ar-EG", value: "1024.0000000000000001" },
      { locale: "fr-FR", value: "1024,0000000000000001" },
      { locale: "fr-FR", value: `${"9".repeat(309)}.5` },
      { locale: "fr-FR", value: `${"9".repeat(309)},5` },
      { locale: "ar-EG", value: "١٠٢٤٫٠٠٠٠٠٠٠٠٠٠٠٠٠٠٠١" },
      { locale: "fr-FR", value: "1024.000", committed: 1024 },
      { locale: "de-DE", value: "1.024", committed: 1024 },
    ].flatMap((draft) =>
      (["Enter", "blur"] as const).map((action) => ({ ...draft, action })),
    ),
  )(
    "handles $value in $locale on $action",
    async ({ action, locale, value, committed }) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          defaultValue={1}
          step={1}
          locale={locale}
          draftRef={draftRef}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(committed === undefined);

      await act(async () => {
        if (action === "Enter") {
          fireEvent.keyDown(input, { key: "Enter" });
        } else {
          fireEvent.blur(input);
        }
      });

      if (committed === undefined) {
        expect(input.value).toBe(value);
        expect(draftRef.current?.hasFraction()).toBe(true);
        expect(draftRef.current?.isInvalid()).toBe(true);
        expect(onValueCommit).not.toHaveBeenCalled();
      } else {
        expect(input.value).toBe(
          new Intl.NumberFormat(locale).format(committed),
        );
        expect(draftRef.current?.hasFraction()).toBe(false);
        expect(onValueCommit).toHaveBeenCalledExactlyOnceWith(
          committed,
          expect.anything(),
        );
      }
    },
  );

  test.each(["Enter", "blur"] as const)(
    "reports no fraction for a long draft with several dots on %s",
    async (action) => {
      const draftRef = createRef<NumberInputDraft>();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Amount"
          defaultValue={1}
          step={1}
          locale="fr-FR"
          draftRef={draftRef}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Amount",
      });
      const value = `${"9".repeat(309)}.5.5`;
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(draftRef.current?.hasFraction()).toBe(false);
      expect(draftRef.current?.isInvalid()).toBe(false);

      await act(async () => {
        if (action === "Enter") {
          fireEvent.keyDown(input, { key: "Enter" });
        } else {
          fireEvent.blur(input);
        }
      });
      expect(draftRef.current?.hasFraction()).toBe(false);
    },
  );

  test("checks drafts against the current maximum without replacing the input", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const onDraftChange = rs.fn();
    const field = (max: number) => (
      <NumberInput
        label="Tickets"
        defaultValue={3}
        min={1}
        max={max}
        draftRef={draftRef}
        validateDraftBounds
        onDraftChange={onDraftChange}
      />
    );
    const { rerender } = render(field(10));
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () => input.focus());
    rerender(field(5));
    expect(screen.getByRole("textbox", { name: "Tickets" })).toBe(input);
    expect(document.activeElement).toBe(input);
    expect(onDraftChange).not.toHaveBeenCalled();

    await act(async () => fireEvent.input(input, { target: { value: "7" } }));
    expect(onDraftChange).toHaveBeenLastCalledWith(true);
    expect(draftRef.current?.isInvalid()).toBe(true);
    await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
    expect(input.value).toBe("7");
    // Still focused, so the explicit blur below runs the blur handler.
    expect(document.activeElement).toBe(input);
    const onBlur = rs.fn();
    input.addEventListener("blur", onBlur);
    await act(async () => input.blur());
    expect(onBlur).toHaveBeenCalledTimes(1);
    expect(input.value).toBe("7");

    for (const value of ["5", ""]) {
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(onDraftChange).toHaveBeenLastCalledWith(false);
      expect(draftRef.current?.isInvalid()).toBe(false);
    }
    expect(onDraftChange.mock.calls).toEqual([[true], [false], [false]]);
  });

  test("reports a step out of a fractional draft as valid", async () => {
    const onDraftChange = rs.fn();
    render(
      <NumberInput
        label="Minutes"
        defaultValue={10}
        min={1}
        max={1440}
        validateDraftBounds
        onDraftChange={onDraftChange}
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Minutes",
    });
    await act(async () => fireEvent.input(input, { target: { value: "1.2" } }));
    expect(onDraftChange).toHaveBeenLastCalledWith(true);
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("1.2");

    await act(async () => fireEvent.keyDown(input, { key: "ArrowUp" }));
    expect(input.value).toBe("2");
    expect(onDraftChange).toHaveBeenLastCalledWith(false);
    await act(async () => fireEvent.blur(input));
    expect(onDraftChange).toHaveBeenLastCalledWith(false);

    await act(async () => fireEvent.input(input, { target: { value: "1.2" } }));
    expect(onDraftChange).toHaveBeenLastCalledWith(true);
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Increase" })),
    );
    expect(input.value).toBe("2");
    expect(onDraftChange).toHaveBeenLastCalledWith(false);
  });

  test("steps an above-maximum draft back into range without lowering it", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const onDraftChange = rs.fn();
    const values: (number | null)[] = [];
    render(
      <NumberInput
        label="Tickets"
        defaultValue={0}
        min={0}
        max={10}
        draftRef={draftRef}
        validateDraftBounds
        onDraftChange={onDraftChange}
        onValueChange={(value) => values.push(value)}
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    const increase = screen.getByRole("button", { name: "Increase" });
    const decrease = screen.getByRole("button", { name: "Decrease" });
    await act(async () => fireEvent.input(input, { target: { value: "20" } }));
    expect(draftRef.current?.isInvalid()).toBe(true);
    expect(decrease.hasAttribute("data-disabled")).toBe(false);
    expect(increase.hasAttribute("data-disabled")).toBe(true);

    // Increasing must not lower the above-maximum draft.
    await act(async () => fireEvent.keyDown(input, { key: "ArrowUp" }));
    expect(input.value).toBe("20");
    expect(values).toEqual([]);

    await act(async () => fireEvent.click(decrease));
    expect(input.value).toBe("10");
    expect(values).toEqual([10]);
    expect(draftRef.current?.isInvalid()).toBe(false);
    expect(onDraftChange).toHaveBeenLastCalledWith(false);
    expect(increase.hasAttribute("data-disabled")).toBe(true);

    await act(async () => fireEvent.input(input, { target: { value: "20" } }));
    expect(decrease.hasAttribute("data-disabled")).toBe(false);
    expect(increase.hasAttribute("data-disabled")).toBe(true);
    await act(async () => fireEvent.keyDown(input, { key: "ArrowDown" }));
    expect(input.value).toBe("10");
    expect(draftRef.current?.isInvalid()).toBe(false);
  });

  test("updates bounds validation independently of below-minimum preservation", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const onDraftChange = rs.fn();
    const field = (validateDraftBounds: boolean, min = 2, locale = "en-US") => (
      <NumberInput
        label="Tickets"
        defaultValue={3}
        min={min}
        max={5}
        locale={locale}
        draftRef={draftRef}
        preserveBelowMin
        validateDraftBounds={validateDraftBounds}
        onDraftChange={onDraftChange}
      />
    );
    const { rerender } = render(field(false));
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () => input.focus());

    const check = async (value: string, invalid: boolean) => {
      await act(async () => fireEvent.input(input, { target: { value } }));
      expect(onDraftChange).toHaveBeenLastCalledWith(invalid);
      expect(draftRef.current?.isInvalid()).toBe(invalid);
    };

    await check("7", false);
    rerender(field(true));
    expect(document.activeElement).toBe(input);
    expect(onDraftChange).toHaveBeenCalledTimes(1);
    expect(draftRef.current?.isInvalid()).toBe(true);
    await check("1", true);
    rerender(field(true, 1));
    expect(draftRef.current?.isInvalid()).toBe(false);
    await check("2", false);
    rerender(field(false, 2, "de-DE"));
    await check("2,5", true);
    expect(draftRef.current?.hasFraction()).toBe(true);
    await check("7", false);
    await check("1", false);
    expect(draftRef.current?.valueBelowMin()).toBe(1);
    await act(async () => input.blur());
    expect(input.value).toBe("1");
    expect(onDraftChange.mock.calls).toEqual([
      [false],
      [true],
      [false],
      [true],
      [false],
      [false],
    ]);
  });

  test("keeps zero and negative drafts below the minimum in zero mode", async () => {
    const draftRef = createRef<NumberInputDraft>();
    render(
      <NumberInput
        label="Memory"
        defaultValue={512}
        min={256}
        draftRef={draftRef}
        preserveBelowMin="zero"
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Memory",
    });
    for (const [draft, kept] of [
      ["0", 0],
      ["-300", -300],
      ["-1", -1],
      ["100", null],
      ["300", null],
    ] as const) {
      await act(async () =>
        fireEvent.input(input, { target: { value: draft } }),
      );
      expect(draftRef.current?.valueBelowMin(), draft).toBe(kept);
      await act(async () => fireEvent.blur(input));
      expect(input.value, draft).toBe(
        kept === null ? (draft === "100" ? "256" : "300") : draft,
      );
    }
  });

  test("lets a typed minus sign reach a zero-mode field with a nonnegative minimum", async () => {
    const draftRef = createRef<NumberInputDraft>();
    render(
      <NumberInput
        label="Memory"
        defaultValue={512}
        min={256}
        draftRef={draftRef}
        preserveBelowMin="zero"
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Memory",
    });
    await act(async () => {
      input.focus();
      input.setSelectionRange(0, input.value.length);
    });
    for (const char of ["-", "3", "0", "0"]) {
      const event = new InputEvent("beforeinput", {
        data: char,
        inputType: "insertText",
        bubbles: true,
        cancelable: true,
      });
      await act(async () => {
        // A canceled beforeinput means the browser would not insert the
        // character, so the fixture must not synthesize the insertion.
        if (!input.dispatchEvent(event)) {
          return;
        }
        const start = input.selectionStart ?? input.value.length;
        const end = input.selectionEnd ?? start;
        const next =
          input.value.slice(0, start) + char + input.value.slice(end);
        fireEvent.input(input, { target: { value: next } });
        input.setSelectionRange(next.length, next.length);
      });
    }
    expect(input.value).toBe("-300");
    expect(draftRef.current?.valueBelowMin()).toBe(-300);
  });

  test("preserves drafts outside the bounds only when bounds validation is enabled", async () => {
    const draftRef = createRef<NumberInputDraft>();
    const { rerender } = render(
      <NumberInput
        label="Tickets"
        defaultValue={5}
        min={1}
        draftRef={draftRef}
      />,
    );
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Tickets",
    });
    await act(async () => fireEvent.input(input, { target: { value: "0" } }));
    expect(draftRef.current?.isInvalid()).toBe(false);
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("1");

    rerender(
      <NumberInput
        label="Tickets"
        defaultValue={5}
        min={1}
        draftRef={draftRef}
        validateDraftBounds
      />,
    );
    await act(async () => fireEvent.input(input, { target: { value: "0" } }));
    expect(draftRef.current?.isInvalid()).toBe(true);
    await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe("0");
    await act(async () => fireEvent.input(input, { target: { value: "" } }));
    expect(draftRef.current?.isInvalid()).toBe(false);
  });

  describe("typed minus sign at a nonnegative minimum with bounds validation", () => {
    // Type each character the way a browser does: a cancelable `beforeinput`
    // first, then the input event only when nothing canceled the insertion.
    const typeText = async (input: HTMLInputElement, text: string) => {
      await act(async () => {
        input.focus();
        input.setSelectionRange(0, input.value.length);
      });
      for (const char of text) {
        await act(async () => {
          const event = new InputEvent("beforeinput", {
            data: char,
            inputType: "insertText",
            bubbles: true,
            cancelable: true,
          });
          input.dispatchEvent(event);
          if (event.defaultPrevented) return;
          const start = input.selectionStart ?? input.value.length;
          const end = input.selectionEnd ?? start;
          const next =
            input.value.slice(0, start) + char + input.value.slice(end);
          fireEvent.input(input, { target: { value: next } });
          input.setSelectionRange(next.length, next.length);
        });
      }
    };

    test("keeps a negative draft without a draft ref and reports it invalid", async () => {
      const onDraftChange = rs.fn();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Tickets"
          min={0}
          locale="en-US"
          validateDraftBounds
          onDraftChange={onDraftChange}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Tickets",
      });
      await typeText(input, "-1");
      expect(input.value).toBe("-1");
      expect(onDraftChange).toHaveBeenLastCalledWith(true);
      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      expect(input.value).toBe("-1");
      await act(async () => input.blur());
      expect(input.value).toBe("-1");
      expect(onDraftChange).toHaveBeenLastCalledWith(true);
      expect(onValueCommit).not.toHaveBeenCalled();
    });

    test("still commits a valid positive draft without a draft ref", async () => {
      const onDraftChange = rs.fn();
      const onValueCommit = rs.fn();
      render(
        <NumberInput
          label="Tickets"
          min={0}
          locale="en-US"
          validateDraftBounds
          onDraftChange={onDraftChange}
          onValueCommit={onValueCommit}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Tickets",
      });
      await typeText(input, "12");
      expect(input.value).toBe("12");
      expect(onDraftChange).toHaveBeenLastCalledWith(false);
      await act(async () => input.blur());
      expect(input.value).toBe("12");
      expect(onValueCommit).toHaveBeenLastCalledWith(12, expect.anything());
    });

    test("keeps the negative draft with a draft ref as before", async () => {
      const draftRef = createRef<NumberInputDraft>();
      render(
        <NumberInput
          label="Tickets"
          min={0}
          locale="en-US"
          validateDraftBounds
          draftRef={draftRef}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Tickets",
      });
      await typeText(input, "-1");
      expect(input.value).toBe("-1");
      expect(draftRef.current?.isInvalid()).toBe(true);
      await act(async () => input.blur());
      expect(input.value).toBe("-1");
    });

    test.each([
      { name: "max-only validation", props: { validateDraftBounds: "max" } },
      { name: "an ordinary input", props: {} },
    ] as const)(
      "drops the minus sign for $name without a draft ref",
      async ({ props }) => {
        render(
          <NumberInput
            label="Tickets"
            min={0}
            locale="en-US"
            onDraftChange={rs.fn()}
            {...props}
          />,
        );
        const input = screen.getByRole<HTMLInputElement>("textbox", {
          name: "Tickets",
        });
        await typeText(input, "-1");
        expect(input.value).toBe("1");
      },
    );
  });

  test.each([
    { text: "0", outside: 0, displayed: "0" },
    { text: "169", outside: 169, displayed: "169" },
    { text: "168.5", outside: null, displayed: "168" },
    { text: "9".repeat(309), outside: Infinity, displayed: "9".repeat(309) },
    {
      text: "-" + "9".repeat(309),
      outside: -Infinity,
      displayed: "-" + "9".repeat(309),
    },
  ])(
    "reads $text as $outside and displays $displayed after Enter and blur",
    async ({ text, outside, displayed }) => {
      const boundsDraft = createRef<NumberInputIntegerBoundsDraft>();
      render(
        <NumberInput
          label="Hours"
          defaultValue={24}
          min={1}
          max={168}
          integerBoundsDraftRef={boundsDraft}
        />,
      );
      const input = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Hours",
      });
      await act(async () =>
        fireEvent.input(input, { target: { value: text } }),
      );
      expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
      await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
      await act(async () => fireEvent.blur(input));
      expect(input.value).toBe(displayed);
    },
  );

  // An integer that is too long to parse, typed with ASCII spaces between its
  // digit groups. The SDK parser removes the spaces before it parses.
  const spaced = (digits: string) => digits.replace(/.{3}(?=.)/g, "$& ");
  const spaced310 = spaced("1234567890".repeat(31));

  describe.each(["en-US", "fr-FR", "de-CH", "ru-RU"])(
    "spaced integer drafts in %s",
    (locale) => {
      const renderHours = () => {
        const boundsDraft = createRef<NumberInputIntegerBoundsDraft>();
        render(
          <NumberInput
            label="Hours"
            locale={locale}
            defaultValue={24}
            min={1}
            max={168}
            integerBoundsDraftRef={boundsDraft}
          />,
        );
        const input = screen.getByRole<HTMLInputElement>("textbox", {
          name: "Hours",
        });
        return { boundsDraft, input };
      };
      const enterText = async (input: HTMLInputElement, text: string) => {
        await act(async () => {
          fireEvent.input(input, { target: { value: text } });
        });
      };
      const commit = async (input: HTMLInputElement) => {
        await act(async () => {
          fireEvent.keyDown(input, { key: "Enter" });
        });
        await act(async () => {
          fireEvent.blur(input);
        });
      };

      test.each([
        { name: "310 digits", text: spaced310, outside: Infinity },
        { name: "-310 digits", text: `-${spaced310}`, outside: -Infinity },
        {
          name: "309 nines",
          text: spaced("9".repeat(309)),
          outside: Infinity,
        },
        { name: "308 nines", text: spaced("9".repeat(308)), outside: 1e308 },
      ])("keeps a pasted draft of $name", async ({ text, outside }) => {
        const { boundsDraft, input } = renderHours();
        await enterText(input, text);
        expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
        await commit(input);
        expect(input.value).toBe(text);
        expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
      });

      test("keeps a draft typed key by key", async () => {
        const { boundsDraft, input } = renderHours();
        for (let length = 1; length <= spaced310.length; length++) {
          await enterText(input, spaced310.slice(0, length));
        }
        expect(boundsDraft.current?.valueOutsideBounds()).toBe(Infinity);
        await commit(input);
        expect(input.value).toBe(spaced310);
        expect(boundsDraft.current?.valueOutsideBounds()).toBe(Infinity);
      });

      test("reads a spaced integer within the bounds as null", async () => {
        const { boundsDraft, input } = renderHours();
        await enterText(input, "1 6 8");
        expect(boundsDraft.current?.valueOutsideBounds()).toBeNull();
      });

      // The SDK parser removes no-break spaces too, whether or not the locale
      // groups digits with them.
      describe.each([
        { name: "U+00A0", separator: "\u00a0" },
        { name: "U+202F", separator: "\u202f" },
      ])("grouped by $name", ({ separator }) => {
        const grouped = (digits: string) =>
          spaced(digits).replaceAll(" ", separator);
        const digits310 = grouped("1234567890".repeat(31));

        test.each([
          {
            name: "309 nines",
            text: grouped("9".repeat(309)),
            outside: Infinity,
          },
          {
            name: "310 digits after a hyphen-minus",
            text: `-${digits310}`,
            outside: -Infinity,
          },
          {
            name: "310 digits after U+2212",
            text: `\u2212${digits310}`,
            outside: -Infinity,
          },
          {
            name: "308 nines",
            text: grouped("9".repeat(308)),
            outside: 1e308,
          },
        ])("keeps a pasted draft of $name", async ({ text, outside }) => {
          const { boundsDraft, input } = renderHours();
          await enterText(input, text);
          expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
          await act(async () => {
            fireEvent.keyDown(input, { key: "Enter" });
          });
          expect(input.value).toBe(text);
          expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
          await act(async () => {
            fireEvent.blur(input);
          });
          expect(input.value).toBe(text);
          expect(boundsDraft.current?.valueOutsideBounds()).toBe(outside);
        });

        test("reads a finite integer outside the bounds", async () => {
          const { boundsDraft, input } = renderHours();
          await enterText(input, `1${separator}0000`);
          expect(boundsDraft.current?.valueOutsideBounds()).toBe(10000);
        });

        test("reads an overflowing fraction as null", async () => {
          const { boundsDraft, input } = renderHours();
          await enterText(input, `${grouped("9".repeat(309))}.5`);
          expect(boundsDraft.current?.valueOutsideBounds()).toBeNull();
        });
      });
    },
  );

  test.each(["help", "a b"])(
    "puts a caller aria-describedby %j before the description id on the input",
    async (callerIds) => {
      const { container } = render(
        <NumberInput
          label="Tickets"
          description="Help text"
          aria-describedby={callerIds}
        />,
      );
      await act(async () => {});

      const description = container.querySelector(
        ".dui-text-field-description",
      );
      expect(description?.id).toBeTruthy();
      expect(
        container.querySelector("input")?.getAttribute("aria-describedby"),
      ).toBe(`${callerIds} ${description?.id}`);
      expect(
        container
          .querySelector("[data-slot=number-input]")
          ?.hasAttribute("aria-describedby"),
      ).toBe(false);
    },
  );

  test("keeps a caller aria-describedby first when there is no description", async () => {
    const { container } = render(
      <NumberInput label="Tickets" aria-describedby="help" />,
    );
    await act(async () => {});

    // An empty hidden description element is always rendered and registered.
    const hidden = container.querySelector(".dui-text-field-description");
    expect(hidden?.id).toBeTruthy();
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(`help ${hidden?.id}`);
  });

  test("adds no empty token for an empty caller aria-describedby", async () => {
    const { container } = render(
      <NumberInput
        label="Tickets"
        description="Help text"
        aria-describedby=""
      />,
    );
    await act(async () => {});

    const description = container.querySelector(".dui-text-field-description");
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(description?.id);
  });

  test("puts a caller aria-label and aria-labelledby on the input, not the root", async () => {
    const { container } = render(
      <>
        <span id="x">Caller label target</span>
        <NumberInput
          label="Tickets"
          aria-label="Pass code"
          aria-labelledby="x"
        />
      </>,
    );
    await act(async () => {});

    const input = container.querySelector("input");
    expect(input?.getAttribute("aria-label")).toBe("Pass code");
    // The SDK may append its own label ID, so require "x" as a whole
    // whitespace-delimited token instead of a substring such as "x-other".
    expect(input?.getAttribute("aria-labelledby")?.split(/\s+/)).toContain("x");
    expect(screen.getByRole("textbox", { name: /Caller label target/ })).toBe(
      input,
    );
    const root = container.querySelector("[data-slot=number-input]");
    expect(root?.hasAttribute("aria-label")).toBe(false);
    expect(root?.hasAttribute("aria-labelledby")).toBe(false);
    expect(root?.hasAttribute("aria-describedby")).toBe(false);
  });

  describe("form association", () => {
    // The visible control enforces `required`, so it must have the form owner
    // too. The hidden input of the SDK serializes the value under `name`.
    const submitted = (form: HTMLFormElement) => {
      const submits: string[] = [];
      form.addEventListener("submit", (event) => {
        event.preventDefault();
        submits.push(String(new FormData(form).get("amount")));
      });
      return submits;
    };

    test.each([
      ["empty", null, false],
      ["filled", 5, true],
    ])(
      "validates a required field with an external form: %s",
      async (_name, defaultValue, valid) => {
        const { container } = render(
          <>
            <form id="external-form" />
            <NumberInput
              label="Amount"
              name="amount"
              form="external-form"
              required
              defaultValue={defaultValue}
            />
          </>,
        );
        await act(async () => {});

        const form = container.querySelector("form") as HTMLFormElement;
        const input = screen.getByRole("textbox", {
          name: "Amount",
        }) as HTMLInputElement;
        expect(input.form).toBe(form);
        expect(input.getAttribute("form")).toBe("external-form");
        expect(input.hasAttribute("name")).toBe(false);
        expect(form.checkValidity()).toBe(valid);

        const submits = submitted(form);
        form.requestSubmit();
        expect(submits).toEqual(valid ? ["5"] : []);

        // The hidden input keeps the association and is the only entry.
        const hidden = container.querySelector(
          "input[type=hidden]",
        ) as HTMLInputElement;
        expect(hidden.form).toBe(form);
        expect(Array.from(new FormData(form).keys())).toEqual(["amount"]);
      },
    );

    test.each([
      ["empty", null, false],
      ["filled", 5, true],
    ])(
      "validates a required field inside its form: %s",
      async (_name, defaultValue, valid) => {
        const { container } = render(
          <form>
            <NumberInput
              label="Amount"
              name="amount"
              required
              defaultValue={defaultValue}
            />
          </form>,
        );
        await act(async () => {});

        const form = container.querySelector("form") as HTMLFormElement;
        const input = screen.getByRole("textbox", { name: "Amount" });
        expect(input.hasAttribute("form")).toBe(false);
        expect(form.checkValidity()).toBe(valid);

        const submits = submitted(form);
        form.requestSubmit();
        expect(submits).toEqual(valid ? ["5"] : []);
      },
    );

    test("renders the form attribute on the control in server markup", () => {
      const html = renderToString(
        <NumberInput label="Amount" name="amount" form="external-form" />,
      );
      const document = new DOMParser().parseFromString(html, "text/html");
      expect(
        document.querySelector("input[type=text]")?.getAttribute("form"),
      ).toBe("external-form");
      expect(
        document.querySelector("input[type=hidden]")?.getAttribute("form"),
      ).toBe("external-form");
    });
  });

  describe("inputMode", () => {
    const parse = (html: string) =>
      new DOMParser().parseFromString(html, "text/html");

    test("puts a caller inputMode on the input, not the root, in server markup", () => {
      const document = parse(
        renderToString(<NumberInput label="Amount" inputMode="text" />),
      );
      expect(
        document.querySelector("input[type=text]")?.getAttribute("inputmode"),
      ).toBe("text");
      expect(
        document
          .querySelector("[data-slot=number-input]")
          ?.hasAttribute("inputmode"),
      ).toBe(false);
    });

    test("keeps the generated inputmode without a caller inputMode", async () => {
      const server = parse(renderToString(<NumberInput label="Amount" />));
      expect(
        server.querySelector("input[type=text]")?.getAttribute("inputmode"),
      ).toBe("numeric");

      const { container } = render(<NumberInput label="Amount" />);
      await act(async () => {});
      expect(container.querySelector("input")?.getAttribute("inputmode")).toBe(
        "numeric",
      );
    });

    test("keeps draft validation with a caller inputMode", async () => {
      const draftRef = createRef<NumberInputDraft>();
      render(
        <NumberInput
          label="Amount"
          inputMode="text"
          min={1}
          validateDraftBounds
          draftRef={draftRef}
        />,
      );
      await act(async () => {});

      const input = screen.getByRole("textbox", {
        name: "Amount",
      }) as HTMLInputElement;
      expect(input.getAttribute("inputmode")).toBe("text");
      await act(async () => {
        fireEvent.input(input, { target: { value: "-1" } });
      });
      expect(draftRef.current?.isInvalid()).toBe(true);
    });
  });

  test("references a description that is the number 0 or non-empty", async () => {
    for (const description of [0, "Help text"]) {
      const { container, unmount } = render(
        <NumberInput label="Tickets" description={description} />,
      );
      await act(async () => {});

      const element = container.querySelector(".dui-text-field-description");
      expect(element?.textContent).toBe(String(description));
      expect(element?.hasAttribute("hidden")).toBe(false);
      expectInputReferencesDescription(screen.getByRole("textbox"), element);
      unmount();
    }
  });
});

describe("PasswordInput", () => {
  test.each(["help", "a b"])(
    "puts a caller aria-describedby %j before the description id on the input",
    async (callerIds) => {
      const { container } = render(
        <PasswordInput
          label="Password"
          description="Help text"
          aria-describedby={callerIds}
        />,
      );
      await act(async () => {});

      const description = container.querySelector(
        ".dui-text-field-description",
      );
      expect(description?.id).toBeTruthy();
      expect(
        container.querySelector("input")?.getAttribute("aria-describedby"),
      ).toBe(`${callerIds} ${description?.id}`);
      expect(
        container
          .querySelector("[data-slot=password-input]")
          ?.hasAttribute("aria-describedby"),
      ).toBe(false);
    },
  );

  test("keeps a caller aria-describedby first when there is no description", async () => {
    const { container } = render(
      <PasswordInput label="Password" aria-describedby="help" />,
    );
    await act(async () => {});

    // An empty hidden description element is always rendered and registered.
    const hidden = container.querySelector(".dui-text-field-description");
    expect(hidden?.id).toBeTruthy();
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(`help ${hidden?.id}`);
  });

  test("adds no empty token for an empty caller aria-describedby", async () => {
    const { container } = render(
      <PasswordInput
        label="Password"
        description="Help text"
        aria-describedby=""
      />,
    );
    await act(async () => {});

    const description = container.querySelector(".dui-text-field-description");
    expect(description?.id).toBeTruthy();
    expect(
      container.querySelector("input")?.getAttribute("aria-describedby"),
    ).toBe(description?.id);
  });

  test("puts a caller aria-label and aria-labelledby on the input, not the root", async () => {
    const { container } = render(
      <>
        <span id="x">Caller label target</span>
        <PasswordInput
          label="Password"
          aria-label="Pass code"
          aria-labelledby="x"
        />
      </>,
    );
    await act(async () => {});

    const input = container.querySelector("input");
    expect(input?.getAttribute("aria-label")).toBe("Pass code");
    // The SDK may append its own label ID, so require "x" as a whole
    // whitespace-delimited token instead of a substring such as "x-other".
    expect(input?.getAttribute("aria-labelledby")?.split(/\s+/)).toContain("x");
    // A password input has no textbox role, so resolve it by its label text.
    expect(screen.getByLabelText(/Caller label target/)).toBe(input);
    const root = container.querySelector("[data-slot=password-input]");
    expect(root?.hasAttribute("aria-label")).toBe(false);
    expect(root?.hasAttribute("aria-labelledby")).toBe(false);
    expect(root?.hasAttribute("aria-describedby")).toBe(false);
  });

  test("shows and hides the password from its toggle", async () => {
    const { container } = render(
      <PasswordInput label="Password" autoComplete="current-password" />,
    );

    const input = container.querySelector("input");
    expect(input?.getAttribute("type")).toBe("password");
    const toggle = screen.getByRole("button", { name: "Show password" });
    expect(toggle.getAttribute("aria-pressed")).toBe("false");

    await act(async () => {
      fireEvent.click(toggle);
    });
    expect(input?.getAttribute("type")).toBe("text");
    // Queried again by computed name, which must not change with the state.
    const shown = screen.getByRole("button", { name: "Show password" });
    expect(shown.getAttribute("aria-pressed")).toBe("true");

    await act(async () => {
      fireEvent.click(shown);
    });
    expect(input?.getAttribute("type")).toBe("password");
    expect(
      screen
        .getByRole("button", { name: "Show password" })
        .getAttribute("aria-pressed"),
    ).toBe("false");
  });

  test("references a description that is the number 0 or non-empty", async () => {
    for (const description of [0, "Help text"]) {
      const { container, unmount } = render(
        <PasswordInput label="Password" description={description} />,
      );
      await act(async () => {});

      const element = container.querySelector(".dui-text-field-description");
      expect(element?.textContent).toBe(String(description));
      expect(element?.hasAttribute("hidden")).toBe(false);
      expectInputReferencesDescription(
        container.querySelector("input.dui-password-input-control"),
        element,
      );
      unmount();
    }
  });

  test("keeps line breaks in a multiline field and toggles its mask", async () => {
    const { container } = render(
      <PasswordInput
        label="Value"
        description="Multiline value"
        multiline
        defaultValue={"first\nsecond"}
        toggleLabel="Show value"
      />,
    );
    await act(async () => {});

    const textarea = screen.getByLabelText("Value") as HTMLTextAreaElement;
    expect(textarea.tagName).toBe("TEXTAREA");
    expect(textarea.value).toBe("first\nsecond");
    expect(container.querySelector("input")).toBeNull();
    expectInputReferencesDescription(
      textarea,
      container.querySelector(".dui-text-field-description"),
    );
    const root = container.querySelector(".dui-password-input-multiline");
    expect(root?.hasAttribute("data-visible")).toBe(false);
    const toggle = screen.getByRole("button", { name: "Show value" });
    expect(toggle.getAttribute("aria-pressed")).toBe("false");

    await act(async () => {
      fireEvent.click(toggle);
    });
    expect(root?.hasAttribute("data-visible")).toBe(true);
    expect(
      screen
        .getByRole("button", { name: "Show value" })
        .getAttribute("aria-pressed"),
    ).toBe("true");

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Show value" }));
    });
    expect(root?.hasAttribute("data-visible")).toBe(false);
  });

  test("forwards caller DOM props and ref to the multiline wrapper", async () => {
    const ref = createRef<HTMLDivElement>();
    const onKeyDown = rs.fn();
    const onPaste = rs.fn();
    const { container } = render(
      <PasswordInput
        ref={ref}
        label="Value"
        multiline
        id="secret-value"
        name="NPM_TOKEN"
        data-fixture="wrapper"
        style={{ marginTop: 4 }}
        onKeyDown={onKeyDown}
        onPaste={onPaste}
      />,
    );
    await act(async () => {});

    const textarea = screen.getByLabelText("Value") as HTMLTextAreaElement;
    const wrapper = container.querySelector(".dui-password-input-multiline");
    expect(wrapper).toBe(ref.current);
    expect(wrapper?.id).toBe("secret-value");
    expect(wrapper?.getAttribute("data-fixture")).toBe("wrapper");
    expect((wrapper as HTMLElement).style.marginTop).toBe("4px");
    expect(wrapper?.hasAttribute("name")).toBe(false);
    expect(textarea.getAttribute("name")).toBe("NPM_TOKEN");

    await act(async () => {
      fireEvent.keyDown(textarea, { key: "Enter" });
      fireEvent.paste(textarea);
    });
    expect(onKeyDown).toHaveBeenCalledTimes(1);
    expect(onPaste).toHaveBeenCalledTimes(1);
  });
});

describe("SegmentedControl", () => {
  test("checks one item at a time", async () => {
    render(
      <SegmentedControl aria-label="View" defaultValue="list">
        <SegmentedControlItem value="list">List</SegmentedControlItem>
        <SegmentedControlItem value="grid">Grid</SegmentedControlItem>
      </SegmentedControl>,
    );

    const group = screen.getByRole("radiogroup", { name: "View" });
    expect(
      group.querySelectorAll(".dui-segmented-control-indicator").length,
    ).toBe(1);
    const list = screen.getByRole("radio", { name: "List" });
    const grid = screen.getByRole("radio", { name: "Grid" });
    expect(list.getAttribute("aria-checked")).toBe("true");

    await act(async () => {
      fireEvent.click(grid);
    });
    expect(grid.getAttribute("aria-checked")).toBe("true");
    expect(list.getAttribute("aria-checked")).toBe("false");
  });

  // The patched UI SDK radio handler must not run implicit form submission
  // from a focused item once its group is disabled.
  describe("Enter in a form", () => {
    function Fixture({
      disabled,
      onSubmit,
    }: {
      disabled: boolean;
      onSubmit: () => void;
    }) {
      return (
        <form
          aria-label="View form"
          onSubmit={(event) => {
            event.preventDefault();
            onSubmit();
          }}
        >
          <SegmentedControl
            aria-label="View"
            name="view"
            defaultValue="list"
            disabled={disabled}
          >
            <SegmentedControlItem value="list">List</SegmentedControlItem>
            <SegmentedControlItem value="grid">Grid</SegmentedControlItem>
          </SegmentedControl>
          <button type="submit">Save</button>
        </form>
      );
    }

    const pressEnter = async (target: HTMLElement) => {
      await act(async () => {
        fireEvent.keyDown(target, { key: "Enter" });
      });
    };

    test("submits once when enabled and never when the group is disabled", async () => {
      const onSubmit = rs.fn();
      const { rerender } = render(
        <Fixture disabled={false} onSubmit={onSubmit} />,
      );
      const form = screen.getByRole("form", { name: "View form" });
      const list = screen.getByRole("radio", { name: "List" });
      const grid = screen.getByRole("radio", { name: "Grid" });

      list.focus();
      await act(async () => {
        fireEvent.keyDown(list, { key: "ArrowRight" });
      });
      expect(grid.getAttribute("aria-checked")).toBe("true");
      expect(new FormData(form as HTMLFormElement).getAll("view")).toEqual([
        "grid",
      ]);
      await pressEnter(screen.getByRole("radio", { name: "Grid" }));
      expect(onSubmit).toHaveBeenCalledTimes(1);

      // Return the selection and focus to List, then disable the group while
      // List keeps focus.
      onSubmit.mockClear();
      await act(async () => {
        fireEvent.keyDown(grid, { key: "ArrowLeft" });
      });
      const focused = screen.getByRole("radio", { name: "List" });
      focused.focus();
      rerender(<Fixture disabled={true} onSubmit={onSubmit} />);
      await act(async () => {});
      const disabledList = screen.getByRole("radio", { name: "List" });
      expect(document.activeElement).toBe(disabledList);
      expect(disabledList.getAttribute("aria-disabled")).toBe("true");
      expect(disabledList.getAttribute("tabindex")).toBe("-1");
      expect(Array.from(new FormData(form as HTMLFormElement))).toEqual([]);
      await pressEnter(disabledList);
      expect(onSubmit).not.toHaveBeenCalled();

      // Enabling the group again restores Enter submission.
      rerender(<Fixture disabled={false} onSubmit={onSubmit} />);
      await act(async () => {});
      const reenabled = screen.getByRole("radio", { name: "List" });
      reenabled.focus();
      await pressEnter(reenabled);
      expect(onSubmit).toHaveBeenCalledTimes(1);
      expect(new FormData(form as HTMLFormElement).getAll("view")).toEqual([
        "list",
      ]);
    });
  });

  // The forced-colors rules come after the default ones, so extract the media
  // block and search inside it.
  test("keeps the checked item visible in forced colors", () => {
    const forced = forcedColorsStyles();
    const indicator = findRuleBlock(forced, ".dui-segmented-control-indicator");
    expect(indicator).toContain("border: 2px solid Highlight;");
    expect(indicator).toContain("background: Canvas;");
    expect(
      findRuleBlock(forced, ".dui-segmented-control-item[data-checked]"),
    ).toContain("color: CanvasText;");
    const focus = findRuleBlock(
      forced,
      ".dui-segmented-control-item:focus-visible",
    );
    expect(focus).toContain("outline: 2px solid CanvasText;");
    expect(focus).toContain("outline-offset: 2px;");
  });
});
