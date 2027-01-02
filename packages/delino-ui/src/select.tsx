// SPDX-License-Identifier: Apache-2.0
import {
  createTypeahead,
  isTypeaheadKey,
  type ChangeDetails,
} from "@ui-sdk/core";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@ui-sdk/react/field";
import {
  createSelectController,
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
import { createPortal } from "react-dom";
import { mergeClassName } from "./class-name.ts";
import { iterableChildren } from "./iterable-children.ts";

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
  const labelId = React.useId();
  // The labels that the options in the list report once they mount.
  const [listedOptions] = React.useState(createOptionReports);
  const [typeahead] = React.useState(() => createTypeahead());
  const [fallbackController] = React.useState(() => createSelectController());
  const controller = rootProps.controller ?? fallbackController;
  const matchesSelectValue = createSelectValueMatcher(
    rootProps.isItemEqualToValue,
    rootProps.itemToValue,
  );
  const declaredOptions = declaredSelectOptions(options);
  // The UI SDK remembers an option's label from when its item mounted. A
  // closed trigger searches those labels with typeahead, so a renamed option
  // with the same value keeps matching its old name. Search the current JSX
  // labels instead while the list is closed. Workaround scope: closed single
  // selects whose options are all declared `SelectOption` elements. Remove it
  // when the UI SDK refreshes remembered labels from its children on render.
  const onTriggerKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>) => {
    if (
      !isTypeaheadKey(event.nativeEvent) ||
      (event.key === " " && !typeahead.active()) ||
      disabled ||
      rootProps.readOnly ||
      rootProps.items != null ||
      declaredOptions.opaque ||
      rootProps.open === true ||
      event.currentTarget.getAttribute("aria-expanded") === "true"
    ) {
      return;
    }
    event.preventDefault();
    const labels = declaredOptions.options.map((option) =>
      option.disabled ? "" : typeaheadOptionLabel(option),
    );
    const currentValue = controller.getValue();
    const current =
      typeof currentValue === "string"
        ? declaredOptions.options.findIndex((option) =>
            matchesSelectValue(option.value, currentValue),
          )
        : -1;
    const found = typeahead(event.key, labels, current);
    const option = found === -1 ? undefined : declaredOptions.options[found];
    if (option) {
      controller.setValue(option.value, {
        reason: "list-navigation",
        event: event.nativeEvent,
      });
    }
  };

  return (
    <Field
      className="dui-text-field"
      disabled={disabled}
      invalid={hasError && !disabled ? true : undefined}
    >
      {/* Workaround: the UI SDK names the list after the trigger id
          (`${selectId}-trigger`), but the Field replaces that id with its own,
          so an initially open list in server-rendered markup points at a
          missing element. The list is named by this element instead, which
          holds only the label text. It is not the label itself, because a
          custom label id would break the Field's prediction of the reference
          from the trigger. Remove when the UI SDK names the list after the
          Field's control id before the client binds. */}
      <FieldLabel className="dui-text-field-label">
        <span id={labelId}>{label}</span>
      </FieldLabel>
      <ListedOptionContext.Provider value={listedOptions.report}>
        <SelectRoot disabled={disabled} {...rootProps} controller={controller}>
          <SelectTrigger
            className={className ? `dui-select ${className}` : "dui-select"}
            onKeyDown={onTriggerKeyDown}
          >
            {(trigger) => (
              <>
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
                        const { option, inferred, opaque } = findSelectOption(
                          options,
                          state.value,
                          matchesSelectValue,
                        );
                        if (option) {
                          // A derived empty label (an empty-string value without
                          // text) is a real label, so only `undefined` falls back to
                          // the SDK label.
                          return optionTriggerText(option) ?? state.label;
                        }
                        if (inferred) {
                          // The option only appears in the input of a custom
                          // component, which can drop or replace it. Show the label
                          // of the option that component renders.
                          return (
                            <RenderedOptionLabel
                              options={options}
                              value={state.value}
                              matches={matchesSelectValue}
                              inferred={optionTriggerText(inferred)}
                              sdkLabel={state.label}
                              listedOptions={listedOptions}
                              inItems={
                                rootProps.items != null &&
                                itemsListValue(
                                  rootProps.items,
                                  state.value,
                                  rootProps.itemToValue,
                                )
                              }
                              open={trigger.open}
                            />
                          );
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
              </>
            )}
          </SelectTrigger>
          <SelectContent
            aria-labelledby={labelId}
            className="dui-select-content"
          >
            {options}
          </SelectContent>
        </SelectRoot>
      </ListedOptionContext.Provider>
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
 * Replaces every non-array iterable in `node` and in the children of its
 * elements with the array that `iterableChildren` returns, so that React
 * renders the text that the label derivation read. Returns `node` itself when
 * nothing changes.
 */
function materializeChildren(node: React.ReactNode): React.ReactNode {
  if (Array.isArray(node)) {
    let changed = false;
    const items = node.map((child) => {
      const next = materializeChildren(child);
      changed ||= next !== child;
      return next;
    });
    return changed ? items : node;
  }
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    const children = node.props.children;
    const next = materializeChildren(children);
    return next === children
      ? node
      : React.cloneElement(node, { children: next });
  }
  const iterable = iterableChildren(node);
  return iterable ? materializeChildren(iterable) : node;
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
  /** The first matching option that no custom component wraps. */
  option?: SelectOptionProps;
  /**
   * The first matching option inside the input of a custom component. The
   * component can drop or replace it, so it only guesses the rendered label.
   */
  inferred?: SelectOptionProps;
  /**
   * Whether the scan met a component other than `SelectOption` and
   * fragments. Such a component can render options that the scan cannot see.
   */
  opaque: boolean;
};

type SelectValueMatcher = (itemValue: string, value: string) => boolean;

/**
 * Builds the comparison that the UI SDK uses to mark an item as selected: the
 * caller's `isItemEqualToValue` when given, otherwise equal item identities
 * (`itemToValue` of both values when the caller maps values, and the values
 * themselves for strings otherwise).
 */
function createSelectValueMatcher(
  isItemEqualToValue: SelectValueMatcher | undefined,
  itemToValue: ((value: string) => string) | undefined,
): SelectValueMatcher {
  if (isItemEqualToValue) {
    return isItemEqualToValue;
  }
  if (itemToValue) {
    return (itemValue, value) => itemToValue(itemValue) === itemToValue(value);
  }
  return (itemValue, value) => itemValue === value;
}

/**
 * Finds the declared `SelectOption` whose value the select treats as selected.
 * Uses the same comparison as the SDK: the caller's `isItemEqualToValue`, then
 * the identity from `itemToValue`, then strict equality. A match outside every
 * custom component wins over one inside a component's input.
 */
function findSelectOption(
  node: React.ReactNode,
  value: string,
  matches: SelectValueMatcher,
  search: SelectOptionSearch = { opaque: false },
  insideComponent = false,
): SelectOptionSearch {
  if (Array.isArray(node)) {
    for (const child of node) {
      findSelectOption(child, value, matches, search, insideComponent);
      if (search.option) return search;
    }
    return search;
  }

  if (!React.isValidElement<SelectOptionProps>(node)) {
    const iterable = iterableChildren(node);
    return iterable
      ? findSelectOption(iterable, value, matches, search, insideComponent)
      : search;
  }
  if (node.type === SelectOption) {
    if (matches(node.props.value, value)) {
      if (insideComponent) {
        search.inferred ??= node.props;
      } else {
        search.option = node.props;
      }
    }
    return search;
  }
  const isComponent =
    typeof node.type !== "string" && node.type !== React.Fragment;
  if (isComponent) {
    search.opaque = true;
  }
  return findSelectOption(
    node.props.children,
    value,
    matches,
    search,
    insideComponent || isComponent,
  );
}

/**
 * Collects every declared `SelectOption` in order, and whether a custom
 * component can contribute options that the scan cannot see.
 */
function declaredSelectOptions(
  node: React.ReactNode,
  result: { options: SelectOptionProps[]; opaque: boolean } = {
    options: [],
    opaque: false,
  },
): { options: SelectOptionProps[]; opaque: boolean } {
  if (Array.isArray(node)) {
    for (const child of node) {
      declaredSelectOptions(child, result);
    }
    return result;
  }

  if (!React.isValidElement<SelectOptionProps>(node)) {
    const iterable = iterableChildren(node);
    return iterable ? declaredSelectOptions(iterable, result) : result;
  }
  if (node.type === SelectOption) {
    result.options.push(node.props);
    return result;
  }
  const isComponent =
    typeof node.type !== "string" && node.type !== React.Fragment;
  if (isComponent) {
    result.opaque = true;
  }
  return declaredSelectOptions(node.props.children, result);
}

function typeaheadOptionLabel(
  option: Pick<SelectOptionProps, "children" | "label" | "value">,
): string {
  const { label, fallback } = getOptionText(option);
  return (
    label ?? fallback ?? nodeText(option.children).replace(/\s+/g, " ").trim()
  );
}

function getOptionText({
  children,
  label,
  value,
}: Pick<SelectOptionProps, "children" | "label" | "value">) {
  // An empty explicit label does not replace readable child text: the option
  // then derives its label as if `label` were omitted. Without child text, the
  // empty label stays, so it does not turn into the option value.
  const override =
    label === "" && nodeText(children).trim() !== "" ? undefined : label;
  const childText = override == null ? nodeText(children) : undefined;
  const fallback =
    childText?.trim() === "" && typeof value === "string" ? value : undefined;
  return { label: override ?? fallback ?? (childText || undefined), fallback };
}

/**
 * The text that the trigger shows for a selected option. `undefined` means the
 * option has no text of its own (an explicit empty label without child text),
 * so the trigger keeps the UI SDK label. A derived empty text is not
 * `undefined`: an empty-string value without text shows nothing.
 */
function optionTriggerText(
  option: Pick<SelectOptionProps, "children" | "label" | "value">,
): string | undefined {
  const { label } = getOptionText(option);
  return label === "" && option.label != null ? undefined : label;
}

/**
 * Whether the `items` list has an entry for the value, compared by the item
 * identity that the UI SDK uses to label it.
 */
function itemsListValue(
  items: NonNullable<SingleSelectProps["items"]>,
  value: string,
  itemToValue: ((value: string) => string) | undefined,
): boolean {
  const identity = (itemValue: string) => itemToValue?.(itemValue) ?? itemValue;
  const key = identity(value);
  return items.some((entry) => {
    if (typeof entry === "string") {
      return identity(entry) === key;
    }
    if (!("type" in entry)) {
      return identity(entry.value) === key;
    }
    return (
      entry.type === "group" && itemsListValue(entry.items, value, itemToValue)
    );
  });
}

type OptionReporter = (
  id: string,
  value: string,
  text: string | undefined,
) => () => void;

/**
 * Collects the trigger text that mounted `SelectOption` elements report, and
 * tells subscribers when the reports change.
 */
function createOptionReports() {
  const reports = new Map<
    string,
    { value: string; text: string | undefined }
  >();
  const listeners = new Set<() => void>();
  let version = 0;
  const notify = () => {
    version += 1;
    for (const listener of listeners) {
      listener();
    }
  };
  const report: OptionReporter = (id, value, text) => {
    reports.set(id, { value, text });
    notify();
    return () => {
      reports.delete(id);
      notify();
    };
  };
  return {
    report,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    version: () => version,
    /** The first report whose value the select treats as `value`. */
    find(value: string, matches: SelectValueMatcher) {
      for (const entry of reports.values()) {
        if (matches(entry.value, value)) {
          return entry;
        }
      }
      return undefined;
    },
  };
}

type OptionReports = ReturnType<typeof createOptionReports>;

// Set only inside the hidden copy of the options that
// `RenderedOptionLabel` mounts. A `SelectOption` there reports its text and
// renders nothing, so the copy never joins the list.
const RenderedOptionContext = React.createContext<OptionReporter | null>(null);

// Set around the whole select, so that a `SelectOption` in the list reports its
// text there. The hidden copy above takes precedence over it. It sits outside
// the UI SDK root, whose child scan treats a `value` prop as an item.
const ListedOptionContext = React.createContext<OptionReporter | null>(null);

/**
 * The trigger text of a selected option that only appears in the input of a
 * custom component. The component can drop that option, replace it, or render
 * the matching option from a sibling, and the UI SDK cannot tell before the
 * list opens. This renders the options once more in a detached element, which
 * the page never shows, and reads what the `SelectOption` elements there
 * report. That copy keeps the label current while the list is closed. While the
 * list is open, the matching option that the list mounted wins: a custom
 * component can render text that differs between its two instances, such as
 * text from `useId()`, and the trigger must agree with the selected row.
 *
 * Workaround scope: only a selected option that sits inside a custom
 * component's input needs it. Remove it when the UI SDK scans rendered items
 * instead of input JSX for the closed trigger label. Server-rendered markup and
 * the first client render keep the label from the input until the copy mounts.
 */
function RenderedOptionLabel({
  options,
  value,
  matches,
  inferred,
  sdkLabel,
  listedOptions,
  open,
  inItems,
}: {
  options: React.ReactNode;
  value: string;
  matches: SelectValueMatcher;
  inferred: string | undefined;
  sdkLabel: React.ReactNode;
  listedOptions: OptionReports;
  open: boolean;
  /** Whether the `items` list labels the value. */
  inItems: boolean;
}) {
  const [host, setHost] = React.useState<HTMLElement | null>(null);
  const [copiedOptions] = React.useState(createOptionReports);
  // True once the copy has mounted and its options have reported.
  const [scanned, setScanned] = React.useState(false);
  React.useLayoutEffect(() => {
    setHost(document.createElement("div"));
  }, []);
  // The layout effects of the portal run before this one in the same commit.
  React.useLayoutEffect(() => {
    if (host) {
      setScanned(true);
    }
  }, [host]);
  React.useSyncExternalStore(
    copiedOptions.subscribe,
    copiedOptions.version,
    copiedOptions.version,
  );
  React.useSyncExternalStore(
    listedOptions.subscribe,
    listedOptions.version,
    listedOptions.version,
  );

  // The list can keep its options mounted after it closes, so they count only
  // while it is open.
  const rendered =
    (open ? listedOptions.find(value, matches) : undefined) ??
    copiedOptions.find(value, matches);

  let label: React.ReactNode;
  if (rendered) {
    label = rendered.text ?? sdkLabel;
  } else if (!scanned) {
    label = inferred ?? sdkLabel;
  } else {
    label = inItems ? sdkLabel : value;
  }

  return (
    <>
      {label}
      {host
        ? createPortal(
            <RenderedOptionContext.Provider value={copiedOptions.report}>
              {options}
            </RenderedOptionContext.Provider>,
            host,
          )
        : null}
    </>
  );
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
  const copyReport = React.useContext(RenderedOptionContext);
  const listReport = React.useContext(ListedOptionContext);
  const report = copyReport ?? listReport;
  const reportId = React.useId();
  const triggerText = optionTriggerText({ children, label, value });
  React.useLayoutEffect(
    () => report?.(reportId, value, triggerText),
    [report, reportId, value, triggerText],
  );
  if (copyReport) {
    return null;
  }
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
      <SelectItemText>
        {itemText ?? materializeChildren(children)}
      </SelectItemText>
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
