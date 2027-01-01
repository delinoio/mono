// SPDX-License-Identifier: Apache-2.0
import { pageLocale } from "@ui-sdk/core";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@ui-sdk/react/field";
import {
  isPartialNumber,
  numberFormatter,
  parseNumber,
} from "@ui-sdk/core/number";
import {
  NumberInputControl,
  NumberInputDecrement,
  NumberInputGroup,
  NumberInputIncrement,
  NumberInput as NumberInputRoot,
} from "@ui-sdk/react/number-input";
import { useCallback, useEffect, useImperativeHandle, useRef } from "react";
import type * as React from "react";
import { resolveAriaLabelledBy } from "./accessible-name.ts";
import { mergeClassName } from "./class-name.ts";
import { useFieldAutoFocus } from "./panel-autofocus.ts";

export interface NumberInputDraft {
  /** Whether the text currently contains a fractional value. */
  hasFraction: () => boolean;
  /** Whether the text has a digit group separator where the locale does not write one. */
  hasMalformedGrouping: () => boolean;
  /** The typed value below `min` when `preserveBelowMin` is enabled. */
  valueBelowMin: () => number | null;
  /** Whether the draft has a fraction or fails enabled bounds validation. */
  isInvalid: () => boolean;
  /** The value parsed from the visible text in the current locale, or `null`. */
  parsedValue: () => number | null;
}

export interface NumberInputIntegerBoundsDraft {
  /**
   * The typed integer outside the bounds, or `null`. A typed integer too
   * large to parse reads as `Infinity`, or `-Infinity` with a minus sign.
   */
  valueOutsideBounds: () => number | null;
}

export type NumberInputProps = Omit<
  React.ComponentProps<typeof NumberInputRoot>,
  "children"
> & {
  /** The visible name of the field. */
  label: React.ReactNode;
  /** Help text shown below the input. */
  description?: React.ReactNode;
  /**
   * An error message to show. A non-empty message marks the field as
   * invalid. Without one, the field shows the browser's message after a
   * failed submit.
   */
  error?: React.ReactNode;
  /** The accessible name of the minus button. The default is "Decrease". */
  decrementLabel?: string;
  /** The accessible name of the plus button. The default is "Increase". */
  incrementLabel?: string;
  /** Shown while the input is empty. */
  placeholder?: string;
  /** Focuses the input when it is shown. */
  autoFocus?: boolean;
  /**
   * Gives the form access to the typed draft in a plain decimal field.
   * When supplied, Enter and blur keep fractions for the form to validate.
   */
  draftRef?: React.Ref<NumberInputDraft>;
  /** Keeps typed integers outside `min` or `max` on Enter and blur. */
  integerBoundsDraftRef?: React.Ref<NumberInputIntegerBoundsDraft>;
  /**
   * With `draftRef`, keeps typed values below `min` for form validation.
   * Set to "zero" to keep only zero and negative values below the minimum,
   * so values from 1 to `min` - 1 still normalize to `min`.
   */
  preserveBelowMin?: boolean | "zero";
  /**
   * Preserves nonempty drafts outside the bounds or without a numeric value.
   * Set to "max" to let the SDK clamp drafts below the minimum.
   * Use with draftRef for a plain decimal field that requires whole numbers.
   */
  validateDraftBounds?: boolean | "max";
  /** Reports validity on text edits and when a step clears an invalid draft. */
  onDraftChange?: (invalid: boolean) => void;
};

function DraftControl({
  defaultValue,
  reconcileDraft,
  ...props
}: React.ComponentProps<"input"> & { reconcileDraft: () => void }) {
  const previousText = useRef(defaultValue);
  // The SDK control exposes its display text as defaultValue. A step can
  // rewrite it without a numeric change. The SDK writes the new text to the
  // input in a layout effect of its own component, after layout effects of
  // this child, so a layout effect here still reads the old text. A passive
  // effect runs after the SDK writes it. Remove this when the SDK reports the
  // replacement through an input event.
  useEffect(() => {
    if (previousText.current === defaultValue) return;
    previousText.current = defaultValue;
    reconcileDraft();
  }, [defaultValue, reconcileDraft]);
  return <input {...props} defaultValue={defaultValue} />;
}

function draftLocale(input: HTMLInputElement, locale: string | undefined) {
  return locale ?? pageLocale(input) ?? "en-US";
}

function hasFraction(
  text: string,
  value: number | null,
  locale: string,
  format?: Intl.NumberFormatOptions,
) {
  if (value !== null && !Number.isInteger(value)) return true;

  // Parsing can round a fractional draft to an integer. Check the typed
  // digits after the decimal separator before allowing that integer through.
  // Only the numbering system decides the digits and separators typed here.
  // Style options such as percent drop the decimal part from the sample.
  const formatter = numberFormatter(locale, {
    numberingSystem: format?.numberingSystem,
  });
  const parts = formatter.formatToParts(12345.6);
  const decimal = parts.find((part) => part.type === "decimal")?.value;
  if (!decimal) return false;

  // The SDK accepts an ASCII dot in a complete number when the dot is
  // available as a decimal separator. In some locales it marks grouping.
  // A number with hundreds of digits does not parse, so a null value cannot
  // show that the dot is accepted. Ask the SDK whether the draft is a number
  // with one dot instead. A draft with several dots is not one.
  const group = parts.find((part) => part.type === "group")?.value;
  const acceptsDot =
    value !== null ||
    (text.split(".").length === 2 && isPartialNumber(text, locale, format));
  const separator =
    acceptsDot && group !== "." && !text.includes(decimal) ? "." : decimal;
  const [, fraction] = text.split(separator);
  if (!fraction) return false;

  // Check for any nonzero digit in the fraction instead of parsing it. Parsing
  // a fraction with more digits than a double holds returns null or rounds
  // to zero and hides a real fractional draft.
  const nonzeroDigits = new Set(
    "123456789"
      .split("")
      .flatMap((digit) => [digit, formatter.format(Number(digit))]),
  );
  return [...fraction].some((char) => nonzeroDigits.has(char));
}

/**
 * Whether the text has digit group separators where the locale does not write
 * them, such as "1,2,3" or "12,5" in English. `parseNumber` removes every
 * group separator and space, so it reads such a draft as a larger number.
 */
function hasMalformedGrouping(
  text: string,
  locale: string,
  format?: Intl.NumberFormatOptions,
) {
  const parts = numberFormatter(locale, {
    numberingSystem: format?.numberingSystem,
  }).formatToParts(1234567890.1);
  const group = parts.find((part) => part.type === "group")?.value;
  if (!group) return false;
  // Treat every kind of space alike, as keyboards type a plain space where the
  // locale writes a no-break one, and both apostrophes of Swiss locales alike.
  // Direction marks carry no meaning here.
  const normalize = (value: string) =>
    value
      .replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, "")
      .replaceAll("\u2019", "'")
      .replace(/\s/g, " ");
  const draft = normalize(text).trim();
  const match = /\p{Nd}(?:.*\p{Nd})?/u.exec(draft);
  if (!match) return false;
  const [digits] = match;
  const separator = normalize(group);
  // A separator next to the number, such as ",5" or "12,", groups nothing.
  // Spaces there belong to a unit or a currency.
  if (
    separator !== " " &&
    (draft[match.index - 1] === separator ||
      draft[match.index + digits.length] === separator)
  ) {
    return true;
  }

  const decimal = parts.find((part) => part.type === "decimal")?.value;
  // As in `hasFraction`, an ASCII dot can end the integer part unless it
  // groups digits in this locale.
  const ends = [decimal, separator === "." ? undefined : "."]
    .map((mark) => (mark ? digits.indexOf(mark) : -1))
    .filter((index) => index >= 0);
  const end = Math.min(digits.length, ...ends);
  // A space also groups digits for the parser in every locale, so neither
  // the locale separator nor a space belongs in the fractional digits.
  const fraction = digits.slice(end + 1);
  if (fraction.includes(separator) || fraction.includes(" ")) return true;

  // A space also groups digits for the parser in every locale.
  const integer = digits.slice(0, end);
  const groups = integer.split(integer.includes(separator) ? separator : " ");
  if (groups.length === 1) return false;

  // The sample has the group sizes of the locale: the last group and the ones
  // before it differ in locales such as "en-IN".
  const sizes = parts
    .filter((part) => part.type === "integer")
    .map((part) => [...part.value].length);
  const lastSize = sizes.at(-1)!;
  const otherSize = sizes.at(-2)!;
  return groups.some((digitGroup, index) => {
    if (!/^\p{Nd}+$/u.test(digitGroup)) return true;
    const size = [...digitGroup].length;
    if (index === groups.length - 1) return size !== lastSize;
    return index === 0 ? size > otherSize : size !== otherSize;
  });
}

function isOutsideBounds(
  value: number,
  min: number | undefined,
  max: number | undefined,
) {
  return value < (min ?? -Infinity) || value > (max ?? Infinity);
}

/**
 * Returns the sign of a typed integer that is too long for `parseNumber`, or
 * `null` when the text is not such an integer. Fractions are not integers, so
 * a draft with a nonzero fraction is not one.
 */
function unparseableIntegerSign(
  text: string,
  locale: string,
  format: Intl.NumberFormatOptions | undefined,
) {
  const formatter = numberFormatter(locale, {
    numberingSystem: format?.numberingSystem,
  });
  const parts = formatter.formatToParts(-12345.6);
  const group = parts.find((part) => part.type === "group")?.value;
  const ungrouped = group ? text.split(group).join("") : text;
  // `parseNumber` also removes spaces inside a number, including the no-break
  // U+00A0 and U+202F that `\s` matches, so remove the same characters here to
  // read the same integer from a draft that only overflows.
  const compact = ungrouped.replace(/\s/g, "");
  const sign = /^[-\u2212]/.test(compact) ? -1 : 1;
  const unsigned = compact.replace(/^[-+\u2212]/, "");
  return /^\p{Nd}+$/u.test(unsigned) ? sign : null;
}

function outOfRangeInteger(
  input: HTMLInputElement,
  locale: string | undefined,
  min: number | undefined,
  max: number | undefined,
  format: Intl.NumberFormatOptions | undefined,
) {
  const inputLocale = draftLocale(input, locale);
  const value = parseNumber(input.value, inputLocale, format);
  if (value === null) {
    // An integer with hundreds of digits does not parse. It is outside any
    // bounds, so keep the text and report an infinite value in its direction.
    const sign = unparseableIntegerSign(input.value, inputLocale, format);
    return sign === null ? null : sign * Infinity;
  }
  return Number.isInteger(value) &&
    isOutsideBounds(value, min, max) &&
    !hasFraction(input.value, value, inputLocale, format)
    ? value
    : null;
}

/**
 * A labeled number field with minus and plus buttons, built from UI SDK
 * `Field` and `NumberInput`. Typing, arrow keys and the buttons change the
 * value; Enter or leaving the input clamps it to `min` and `max` and snaps
 * it to `step` unless draft validation preserves the text. Forms can use
 * `draftRef` and `preserveBelowMin` to validate fractional and below-minimum
 * drafts. An empty input has the value `null`.
 */
export function NumberInput({
  label,
  description,
  error,
  decrementLabel = "Decrease",
  incrementLabel = "Increase",
  placeholder,
  autoFocus,
  className,
  disabled,
  draftRef,
  integerBoundsDraftRef,
  preserveBelowMin,
  validateDraftBounds = false,
  onDraftChange,
  ...props
}: NumberInputProps) {
  // A caller `data-autofocus` would be spread onto the non-tabbable root
  // `<div>`. The UI SDK Dialog takes the first `[data-autofocus]` match in
  // document order and does not try later matches, so a root match comes
  // before the control and makes the Dialog fall back to its first tabbable
  // element. Drop the attribute so only the control, which sets it from
  // `autoFocus`, can be the initial focus target. The prop types do not
  // declare it, so the cast reaches the key. Remove this when the UI SDK
  // Dialog skips non-tabbable `[data-autofocus]` matches.
  //
  // Caller `aria-describedby`, `aria-label` and `aria-labelledby` go to the
  // control too: the root `<div>` has no role, so they would name or describe
  // nothing there. The UI SDK merges the caller `aria-describedby` ahead of
  // the description and error ids on the control.
  //
  // A caller `inputMode` goes to the control too: the root `<div>` is not
  // editable, so a keyboard mode there does nothing, and the SDK sets its
  // generated mode only on the control. Without the prop, that generated mode
  // stays.
  //
  // A caller `form` goes to both the root and the control. The root passes it
  // to the hidden input that serializes the value under `name`. The visible
  // control enforces `required`, so it needs the same form owner, or an
  // external form skips its validation. The control has no `name`, so it adds
  // no second entry to the form data.
  //
  // All other caller props stay on the root.
  const {
    "data-autofocus": _dataAutofocus,
    "aria-describedby": ariaDescribedBy,
    "aria-label": ariaLabel,
    "aria-labelledby": ariaLabelledBy,
    inputMode,
    ...rootProps
  } = props as typeof props & {
    "data-autofocus"?: unknown;
  };
  const { autoFocus: forwardedAutoFocus, marker } = useFieldAutoFocus(
    autoFocus,
    disabled,
  );
  const inputRef = useRef<HTMLInputElement>(null);
  const reportedInvalidDraft = useRef(false);
  const { min, max, locale, format, form } = rootProps;
  const validateDraftMin = validateDraftBounds === true;
  const draftMin =
    draftRef && (preserveBelowMin || validateDraftMin) ? min : undefined;
  const negativeDraftMin =
    integerBoundsDraftRef ||
    (draftRef && (preserveBelowMin || validateDraftMin)) ||
    // Full draft validation reports through the callback too, so the
    // callback-only field must keep the minus sign for it to see `-1`.
    (onDraftChange && validateDraftMin)
      ? min
      : undefined;
  const valueBelowMin = useCallback(
    (input: HTMLInputElement) => {
      if (draftMin === undefined) return null;
      const value = parseNumber(
        input.value,
        draftLocale(input, locale),
        format,
      );
      return value !== null &&
        value < draftMin &&
        (preserveBelowMin !== "zero" || value <= 0)
        ? value
        : null;
    },
    [draftMin, locale, format, preserveBelowMin],
  );
  useEffect(() => {
    const input = inputRef.current;
    if (!input || negativeDraftMin === undefined || negativeDraftMin < 0)
      return;

    // The SDK blocks a minus sign at a nonnegative minimum. Let negative
    // drafts reach its input handler so a form can report them. Remove when
    // the SDK supports validating typed values before clamping.
    const allowNegativeDraft = (event: InputEvent) => {
      if (
        event.defaultPrevented ||
        event.isComposing ||
        !event.inputType.startsWith("insert") ||
        event.data === null
      ) {
        return;
      }
      const start = input.selectionStart ?? input.value.length;
      const end = input.selectionEnd ?? start;
      const next =
        input.value.slice(0, start) + event.data + input.value.slice(end);
      const inputLocale = draftLocale(input, locale);
      if (
        isPartialNumber(next, inputLocale, format) &&
        !isPartialNumber(next, inputLocale, format, { allowNegative: false })
      ) {
        event.stopImmediatePropagation();
      }
    };
    input.addEventListener("beforeinput", allowNegativeDraft, true);
    return () =>
      input.removeEventListener("beforeinput", allowNegativeDraft, true);
  }, [negativeDraftMin, format, locale]);
  const checkDraft = useCallback(
    (input: HTMLInputElement, checkBounds = validateDraftBounds) => {
      const inputLocale = draftLocale(input, locale);
      const text = input.value;
      const value = parseNumber(text, inputLocale, format);
      return (
        (checkBounds &&
          text.trim() !== "" &&
          (value === null ||
            isOutsideBounds(
              value,
              checkBounds === "max" ? undefined : min,
              max,
            ) ||
            hasMalformedGrouping(text, inputLocale, format))) ||
        hasFraction(text, value, inputLocale, format)
      );
    },
    [locale, format, min, max, validateDraftBounds],
  );
  useImperativeHandle(
    draftRef,
    () => ({
      hasFraction: () =>
        inputRef.current !== null && checkDraft(inputRef.current, false),
      hasMalformedGrouping: () => {
        const input = inputRef.current;
        return (
          input !== null &&
          hasMalformedGrouping(input.value, draftLocale(input, locale), format)
        );
      },
      valueBelowMin: () => {
        const input = inputRef.current;
        return input ? valueBelowMin(input) : null;
      },
      isInvalid: () =>
        inputRef.current !== null && checkDraft(inputRef.current),
      parsedValue: () => {
        const input = inputRef.current;
        if (!input) return null;
        return parseNumber(input.value, draftLocale(input, locale), format);
      },
    }),
    [checkDraft, valueBelowMin, locale, format],
  );
  useImperativeHandle(
    integerBoundsDraftRef,
    () => ({
      valueOutsideBounds: () => {
        const input = inputRef.current;
        return input
          ? outOfRangeInteger(input, locale, min, max, format)
          : null;
      },
    }),
    [locale, min, max, format],
  );
  const reconcileDraft = useCallback(() => {
    const input = inputRef.current;
    if (
      onDraftChange &&
      reportedInvalidDraft.current &&
      input &&
      !checkDraft(input)
    ) {
      reportedInvalidDraft.current = false;
      onDraftChange(false);
    }
  }, [checkDraft, onDraftChange]);
  const validateDraft = draftRef || onDraftChange || validateDraftBounds;
  const keepDraft = (input: HTMLInputElement) =>
    (integerBoundsDraftRef &&
      outOfRangeInteger(input, locale, min, max, format) !== null) ||
    (validateDraft && (valueBelowMin(input) !== null || checkDraft(input)));
  const hasError =
    error !== undefined && error !== null && error !== false && error !== "";
  const hasDescription =
    description !== undefined &&
    description !== null &&
    description !== false &&
    description !== "";

  return (
    <Field
      className="dui-text-field"
      disabled={disabled}
      invalid={hasError && !disabled ? true : undefined}
    >
      <FieldLabel className="dui-text-field-label">{label}</FieldLabel>
      <NumberInputRoot
        className={mergeClassName("dui-number-input", className)}
        disabled={disabled}
        {...rootProps}
      >
        <NumberInputGroup className="dui-number-input-group">
          <NumberInputDecrement
            className="dui-number-input-button"
            aria-label={decrementLabel}
          >
            <svg aria-hidden="true" viewBox="0 0 16 16" fill="none">
              <path
                d="M3.5 8h9"
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinecap="round"
              />
            </svg>
          </NumberInputDecrement>
          <NumberInputControl
            className="dui-number-input-control"
            placeholder={placeholder}
            autoFocus={forwardedAutoFocus}
            aria-describedby={ariaDescribedBy}
            aria-label={ariaLabel}
            aria-labelledby={resolveAriaLabelledBy(ariaLabel, ariaLabelledBy)}
            data-autofocus={marker}
            form={form}
            inputMode={inputMode}
            // The UI SDK snaps typed text before the form submits on Enter or
            // after blur. Skip those SDK handlers while the draft is invalid.
            // The browser still submits on Enter and the SDK still handles steps.
            // Remove when the UI SDK supports validating unsnapped typed values.
            ref={
              draftRef || integerBoundsDraftRef || onDraftChange
                ? inputRef
                : undefined
            }
            render={
              validateDraft || integerBoundsDraftRef
                ? ({ onInput, onKeyDown, onBlur, ...control }) => (
                    <DraftControl
                      {...control}
                      reconcileDraft={reconcileDraft}
                      onInput={(event) => {
                        const invalid = onDraftChange
                          ? checkDraft(event.currentTarget)
                          : false;
                        reportedInvalidDraft.current = invalid;
                        onInput?.(event);
                        onDraftChange?.(invalid);
                      }}
                      onKeyDown={(event) => {
                        if (
                          event.key !== "Enter" ||
                          !keepDraft(event.currentTarget)
                        ) {
                          onKeyDown?.(event);
                        }
                      }}
                      onBlur={(event) => {
                        if (!keepDraft(event.currentTarget)) {
                          onBlur?.(event);
                        }
                      }}
                    />
                  )
                : undefined
            }
          />
          <NumberInputIncrement
            className="dui-number-input-button"
            aria-label={incrementLabel}
          >
            <svg aria-hidden="true" viewBox="0 0 16 16" fill="none">
              <path
                d="M3.5 8h9M8 3.5v9"
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinecap="round"
              />
            </svg>
          </NumberInputIncrement>
        </NumberInputGroup>
      </NumberInputRoot>
      {/* Workaround: the UI SDK Field predicts the description id in
          aria-describedby before the field binds on the client, so static
          markup would point at a missing element. Always render the
          description and hide it when empty (display: none from the package
          styles). Remove when the UI SDK stops predicting an id for an
          unregistered description. */}
      <FieldDescription
        className="dui-text-field-description"
        hidden={!hasDescription}
        // A description can hold block content such as lists, which a paragraph
        // cannot contain in parsed HTML.
        render={<div />}
      >
        {hasDescription ? description : null}
      </FieldDescription>
      {hasError ? (
        <FieldError className="dui-text-field-error">{error}</FieldError>
      ) : (
        <FieldError className="dui-text-field-error" />
      )}
    </Field>
  );
}
