// SPDX-License-Identifier: Apache-2.0
import type { ChangeDetails } from "@ui-sdk/core";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@ui-sdk/react/field";
import {
  Select as SelectRoot,
  SelectContent,
  SelectItem,
  SelectItemIndicator,
  SelectItemText,
  type SelectProps as SelectRootProps,
  SelectTrigger,
  SelectValue,
  type SelectValueChangeReason,
} from "@ui-sdk/react/select";
import * as React from "react";
import { mergeClassName } from "./class-name.ts";

type SingleSelectProps = SelectRootProps<string, false>;

export type SelectProps = Omit<
  SingleSelectProps,
  "children" | "multiple" | "value" | "defaultValue" | "onValueChange"
> & {
  /** The selected option's value. Pass it to control the select. */
  value?: string | null;
  /** The option selected at first, when uncontrolled. */
  defaultValue?: string | null;
  /** Runs when the user or a form reset wants to change the value. */
  onValueChange?: (
    value: string | null,
    details: ChangeDetails<SelectValueChangeReason>,
  ) => void;
  /** The visible name of the field. */
  label: React.ReactNode;
  /** Help text shown below the trigger. */
  description?: React.ReactNode;
  /**
   * An error message to show. A non-empty message marks the field as
   * invalid. Without one, the field shows the browser's message after a
   * failed submit.
   */
  error?: React.ReactNode;
  /** `SelectOption` elements. */
  children: React.ReactNode;
  /** Classes for the trigger button. */
  className?: string;
  /** Disables the select. */
  disabled?: boolean;
};

/**
 * A labeled single-value picker built from UI SDK `Field` and `Select`. The
 * trigger shows the selected option, or `placeholder`, and opens a list of
 * `SelectOption` elements.
 */
export function Select({
  label,
  description,
  error,
  className,
  disabled,
  children,
  ...props
}: SelectProps) {
  // The type already omits `multiple`, but types do not stop JS callers or
  // untyped spread objects. Drop the key at runtime, silently, so `Select`
  // always stays a single-value picker. Remove this only if the type stops
  // omitting `multiple`.
  const { multiple: _multiple, ...rootProps } = props as typeof props & {
    multiple?: unknown;
  };
  const hasDescription =
    description !== undefined &&
    description !== null &&
    description !== false &&
    description !== "";
  const hasError =
    error !== undefined && error !== null && error !== false && error !== "";
  const options = withBigintOptionLabels(children);

  return (
    <Field
      className="dui-text-field"
      disabled={disabled}
      invalid={hasError && !disabled ? true : undefined}
    >
      <FieldLabel className="dui-text-field-label">{label}</FieldLabel>
      <SelectRoot disabled={disabled} {...rootProps}>
        <SelectTrigger
          className={className ? `dui-select ${className}` : "dui-select"}
        >
          <SelectValue className="dui-select-value">
            {rootProps.itemToLabel
              ? undefined
              : (state) => {
                  if (state.placeholder) {
                    return rootProps.placeholder ?? null;
                  }
                  // The SDK can remember an older label while the list is closed.
                  // Use the current JSX until the SDK refreshes closed-item labels.
                  if (typeof state.value !== "string") {
                    return state.label;
                  }
                  const { option, opaque } = findSelectOption(
                    options,
                    state.value,
                    rootProps.isItemEqualToValue,
                  );
                  if (option) {
                    // A derived empty label (an empty-string value without
                    // text) is a real label, so only `undefined` falls back to
                    // the SDK label.
                    return optionTriggerText(option) ?? state.label;
                  }
                  // No declared option matches. When every option is a plain
                  // `SelectOption` element, the SDK's remembered label belongs to
                  // an option that has since disappeared, so show the raw value.
                  // Opaque components and an `items` list can supply options the
                  // JSX scan cannot see, so they keep the SDK label.
                  return opaque || rootProps.items != null
                    ? state.label
                    : state.value;
                }}
          </SelectValue>
          <svg
            aria-hidden="true"
            className="dui-select-icon"
            viewBox="0 0 16 16"
            fill="none"
          >
            <path
              d="M4 6l4 4 4-4"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        </SelectTrigger>
        <SelectContent className="dui-select-content">{options}</SelectContent>
      </SelectRoot>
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

export type SelectOptionProps = Omit<
  React.ComponentProps<typeof SelectItem<string>>,
  "children"
> & {
  /**
   * The visible name of the option. Strings, numbers, bigints and nested
   * elements are allowed. Without a label, blank child text falls back to the value.
   */
  children: React.ReactNode;
};

/**
 * Turns non-string iterables other than arrays and elements, such as a `Set`,
 * into arrays so every traversal reads them like array children. Returns
 * `undefined` for any other node.
 */
function iterableChildren(
  node: React.ReactNode,
): React.ReactNode[] | undefined {
  if (
    typeof node === "object" &&
    node !== null &&
    !Array.isArray(node) &&
    !React.isValidElement(node) &&
    typeof (node as Iterable<React.ReactNode>)[Symbol.iterator] === "function"
  ) {
    return Array.from(node as Iterable<React.ReactNode>);
  }
  return undefined;
}

/** Whether an element opts out of the visible tree with `hidden` or `aria-hidden`. */
function isHiddenElement(props: {
  hidden?: unknown;
  "aria-hidden"?: unknown;
}): boolean {
  const ariaHidden = props["aria-hidden"];
  return Boolean(props.hidden) || ariaHidden === true || ariaHidden === "true";
}

/**
 * Collects text from strings, numbers and bigints. Reads arrays, other
 * iterables and element children in order. Skips booleans, null, undefined and
 * elements marked `hidden` or `aria-hidden`.
 */
function nodeText(node: React.ReactNode): string {
  if (
    typeof node === "string" ||
    typeof node === "number" ||
    typeof node === "bigint"
  ) {
    return String(node);
  }
  if (Array.isArray(node)) {
    return node.map(nodeText).join("");
  }
  if (
    React.isValidElement<{
      children?: React.ReactNode;
      hidden?: unknown;
      "aria-hidden"?: unknown;
    }>(node)
  ) {
    return isHiddenElement(node.props) ? "" : nodeText(node.props.children);
  }
  const iterable = iterableChildren(node);
  return iterable ? nodeText(iterable) : "";
}

/**
 * Whether `nodeText` would read a bigint. It skips the same hidden elements, so
 * ignored bigint text does not count.
 */
function hasBigintChild(node: React.ReactNode): boolean {
  if (Array.isArray(node)) {
    return node.some(hasBigintChild);
  }
  if (
    React.isValidElement<{
      children?: React.ReactNode;
      hidden?: unknown;
      "aria-hidden"?: unknown;
    }>(node)
  ) {
    return !isHiddenElement(node.props) && hasBigintChild(node.props.children);
  }
  const iterable = iterableChildren(node);
  return iterable ? hasBigintChild(iterable) : typeof node === "bigint";
}

// UI SDK learns selected labels from the JSX tree before SelectOption renders.
// Supply the derived label for options with bigint children so closed and
// server-rendered selects show those digits. Remove this step when UI SDK
// learns bigint text from children itself.
function withBigintOptionLabels(node: React.ReactNode): React.ReactNode {
  if (Array.isArray(node)) {
    return node.map(withBigintOptionLabels);
  }
  if (
    !React.isValidElement<{ children?: React.ReactNode; label?: string }>(node)
  ) {
    const iterable = iterableChildren(node);
    return iterable ? iterable.map(withBigintOptionLabels) : node;
  }

  const { children, label } = node.props;
  if (node.type === SelectOption) {
    if (label != null || !hasBigintChild(children)) {
      return node;
    }
    // Blank text must stay unlabeled, so that `getOptionText` falls back to
    // the value. An explicit empty label would skip that fallback.
    const derived = nodeText(children);
    return derived.trim() === ""
      ? node
      : React.cloneElement(node, { label: derived });
  }

  const nested = withBigintOptionLabels(children);
  return nested === children
    ? node
    : React.cloneElement(node, { children: nested });
}

type SelectOptionSearch = {
  option?: SelectOptionProps;
  /**
   * Whether the scan met a component other than `SelectOption` and
   * fragments. Such a component can render options that the scan cannot see.
   */
  opaque: boolean;
};

/**
 * Finds the declared `SelectOption` whose value the select treats as selected.
 * Uses the caller's `isItemEqualToValue` like the SDK does, and strict
 * equality otherwise.
 */
function findSelectOption(
  node: React.ReactNode,
  value: string,
  isItemEqualToValue?: (itemValue: string, value: string) => boolean,
  search: SelectOptionSearch = { opaque: false },
): SelectOptionSearch {
  if (Array.isArray(node)) {
    for (const child of node) {
      findSelectOption(child, value, isItemEqualToValue, search);
      if (search.option) return search;
    }
    return search;
  }

  if (!React.isValidElement<SelectOptionProps>(node)) {
    const iterable = iterableChildren(node);
    return iterable
      ? findSelectOption(iterable, value, isItemEqualToValue, search)
      : search;
  }
  if (node.type === SelectOption) {
    const matches = isItemEqualToValue
      ? isItemEqualToValue(node.props.value, value)
      : node.props.value === value;
    if (matches) search.option = node.props;
    return search;
  }
  if (typeof node.type !== "string" && node.type !== React.Fragment) {
    search.opaque = true;
  }
  return findSelectOption(
    node.props.children,
    value,
    isItemEqualToValue,
    search,
  );
}

function getOptionText({
  children,
  label,
  value,
}: Pick<SelectOptionProps, "children" | "label" | "value">) {
  const childText = label == null ? nodeText(children) : undefined;
  const fallback =
    childText?.trim() === "" && typeof value === "string" ? value : undefined;
  return { label: label ?? fallback ?? (childText || undefined), fallback };
}

/**
 * The text that the trigger shows for a selected option. `undefined` means the
 * option has no text of its own (an explicit empty label), so the trigger keeps
 * the UI SDK label. A derived empty text is not `undefined`: an empty-string
 * value without text shows nothing.
 */
function optionTriggerText(
  option: Pick<SelectOptionProps, "children" | "label" | "value">,
): string | undefined {
  const { label } = getOptionText(option);
  return label === "" && option.label != null ? undefined : label;
}

/** One option of a `Select`. A check marks the selected option. */
export function SelectOption({
  children,
  className,
  label,
  value,
  ...props
}: SelectOptionProps) {
  const { label: optionLabel, fallback } = getOptionText({
    children,
    label,
    value,
  });
  // The UI SDK gives string children priority over the item label.
  // Pass the override as item text so the list and trigger agree.
  const itemText = label || fallback;
  return (
    <SelectItem
      className={mergeClassName("dui-select-option", className)}
      label={optionLabel}
      value={value}
      {...props}
    >
      <SelectItemText>{itemText ?? children}</SelectItemText>
      <SelectItemIndicator className="dui-select-option-indicator">
        <svg aria-hidden="true" viewBox="0 0 16 16" fill="none">
          <path
            d="M3.5 8.5l3 3 6-7"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      </SelectItemIndicator>
    </SelectItem>
  );
}
