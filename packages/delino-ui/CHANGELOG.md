# delino-ui

## 0.0.2

### Patch Changes

- 2eb03c0: Fix `Select` trigger and option labels: the closed trigger no longer shows an old label for an empty-value option or an option that a custom component dropped, and an option whose only text is an ignored bigint shows its value.
- 3ad4e24: Name `TextField`, `Textarea`, `Switch`, `PasswordInput` and `NumberInput` controls from a caller `aria-label` instead of the visible label.
- 2eb03c0: Keep a typed minus sign in a `NumberInput` with a nonnegative `min`, `validateDraftBounds` and `onDraftChange` but no `draftRef`, so typing `-1` is no longer committed as `1`.
- 77523f3: Keep a `NumberInput` draft with an ASCII dot and a nonzero fraction, such as a number with hundreds of digits in a locale whose decimal separator is a comma, as a fractional draft. `draftRef.hasFraction()` and `isInvalid()` report it and Enter or blur keeps the text instead of restoring the previous value.
- 53dcda2: Keep the `100vh` toast block-size bound in browsers without `dvh`. The `100dvh` bound now applies only inside `@supports (height: 100dvh)`, so a browser that does not know `dvh` no longer drops the `max-height` of the toast region and the toasts.
- 2eb03c0: Draw the `Toggle` focus outline inside the toggle when it sits at the edge of an open `Collapsible` panel, in normal and forced colors, so the panel's overflow clip no longer hides the keyboard focus ring.
- 0249ea3: Resolve the `Select` trigger label with the same value identity as the list: the `isItemEqualToValue` comparator when given, otherwise equal `itemToValue` results, and strict equality when neither is passed.
- b534472: Keep focus on the trigger when `PopoverContent` opens with `initialFocus="none"`, even when a field inside has `autoFocus`. Other initial focus settings are unchanged. Automatic initial focus in `Dialog`, `AlertDialog`, `Drawer` and `Popover` now selects a marked top-level `contenteditable` host without a `tabindex` attribute, which Chromium reports with a DOM `tabIndex` of -1.
- 4440972: Keep the selected tab marker visible on a keyboard-focused tab. The focus ring now sits 1px inside the 2px marker (bottom edge, or inline-end edge when vertical) instead of covering it. Tab sizes are unchanged.
- e2c5ebf: Keep unit steps exact across the full signed safe-integer range of NumberInput and Slider.
- add9552: Give custom `Checkbox` controls their visible label as the accessible name in statically rendered markup, and keep an explicit `aria-label` or `aria-labelledby`. Pressing the label of a custom `Checkbox` now toggles the visible checkbox and the hidden input together, so a form reads the checked value.
- 83b179b: Keep a typed integer that is too large to parse in the sandbox TTL fields on Enter and blur, and show a field error instead of sending the previous value.
- 4e6a66f: Keep focus returning to the opener and select a native `autoFocus` input as the opening focus target in `DialogContent`, even after an earlier close button.
- 5c00b1b: Show the full text of a `SelectOption` whose children come from a one-shot iterable such as a generator in the trigger and the option list.
- fa73456: Keep the UI SDK type parameter on `ToggleGroup` and `ToggleGroupProps`, so a union toggle value types `value`, `defaultValue`, `onValueChange` and `controller` with that union instead of widening it to `string`.
- 66db4c1: Render the descriptions of `Checkbox`, `TextField`, `Textarea`, `PasswordInput`, `NumberInput`, `Slider`, `Select`, `Switch` and `RadioGroup` in a `div` instead of a `p`. A description with a list or other block content now stays inside the element that `aria-describedby` references after the HTML parser runs.
- 47aee38: Return focus to the ordinary button that opened a controlled `Popover` after dismissal when the content has an `autoFocus` field. `PopoverContent` now defers React autofocus to the UI SDK while it opens, so the SDK captures the opener before the field takes focus.
- de96a39: Select the first eligible marked field for automatic focus when a popover, dialog, drawer or alert dialog renders into a same-origin iframe document.

## 0.0.1

### Patch Changes

- b6a690e: Draw a 3:1 boundary around the unfilled Progress, Meter and Slider tracks so they stay visible against the surface in light and dark modes.
- fcf4ad0: Associate labels with explicit control IDs in server-rendered TextField, Textarea and Switch components.
- cd8c04d: Bound the toast region and each toast to the viewport height and scroll tall toasts and expanded stacks, so their text and controls stay reachable in short viewports.
- abc65e1: Cap the Select popup at the viewport width minus 16px, even when the trigger is wider.
- db22787: Give custom radio options their visible names before and after hydration. Preserve explicit accessible names. Clicking a custom option's text also updates the value submitted by the form.
- 37202d5: Bind the label of `TextField`, `Textarea` and `Switch` to the control when the caller passes an empty `id`. The control now uses the generated ID instead of an empty one.
- 86e0e4d: Stop inactive `hiddenUntilFound` tab panels from adding top padding or a flex share, so only the selected panel takes layout space in horizontal and vertical tabs while find-in-page can still reveal the hidden panels.
- d3ee340: Hide visible avatar fallbacks from assistive technology when the avatar has empty alternative text.
- 848d701: Keep the thumbs of a `Slider` range aligned with the committed values after an accepted controller update that changes the number of values.
- 75df024: Name the group of a `Slider` range by its visible label in statically rendered markup. Before, the group `aria-labelledby` pointed at an id that no element had.
- d49a1b2: Use the slider minimum for a controlled scalar `NaN` and treat a scalar `NaN` default as absent.
- 5d0a37d: Validate number drafts with the configured numbering system and keep fractional drafts whose digits exceed the number range.
- 17ccc0f: Draw the placeholder text of `TextField`, `Textarea`, `NumberInput` and `PasswordInput` with `--dui-color-text-muted` at full opacity, so it keeps a contrast ratio of at least 4.5:1 on the field surface in light and dark mode. The browser default placeholder color was only 3.60:1 on the dark surface.
- 5c1bb3e: Keep fractional number input drafts entered with an alternate decimal dot so forms can validate them after Enter or blur.
- f044103: Keep Slider edits after control is released and the parent supplies a value for a different thumb mode.
- 04632d9: Preserve Slider values and focus across compatible control changes. Use the latest compatible default for native form reset, reject invalid range updates, and resolve range group names in static and mounted markup.
- 037d54c: Fix the `Select` trigger label. It now follows the caller's `isItemEqualToValue`, drops the label of a declared option that has disappeared, leaves out `hidden` and `aria-hidden` option content, and reads options passed as iterables such as a `Set`.
- e2f9c30: Use the safe-area inset on the aligned side of a toast when its direction comes from CSS or HTML.
- afdc7d5: Add an inset stroke to pressed toggles. The stroke meets 3:1 contrast against the pressed fill and the default surface in light and dark mode. Forced-colors mode uses the system highlight colors.
- ce02d58: Wrap a long unbroken token in the title or description of a toast, such as a full email address, inside the toast width. The toast hides overflow, so the token was clipped before.
- 226eb29: Wrap long unbroken text within the tooltip so the full text stays on its background.
- 8532015: Focus the enabled autofocus field when a disabled field comes before it in a dialog. An autofocus field also receives focus when a form reveals it inside an open dialog.
- 63d1a0c: Keep typed zero values in the OwnSand sandbox vCPU and disk fields so the form can show an error before sending a create request.
- 0c49df1: Focus the first eligible `autoFocus` field when an AlertDialog, Drawer or Popover opens. An inert marked field no longer hides a later eligible field, and a close button that comes first no longer takes focus from a marked field in a Popover.
- 816fa92: Use the system `CanvasText` color for the keyboard focus outline on pressed Toggles and current Pagination links in forced-colors mode.
- b07cb6b: Honor explicit accessible names on Progress and Meter. Both use a nonblank `aria-labelledby` first, then a nonblank `aria-label`, then the visible label.
- a4463aa: Keep a circle Skeleton at its diameter in a flex row with less room than the diameter. The circle was narrowed below its size and, with one given side, shrank to a smaller circle or an oval before.
- 4b762f0: Keep the full keyboard focus outline visible on buttons at the edge of an open CollapsiblePanel, including in forced colors.
- f07b249: Keep exact step offsets for NumberInput and Slider values with 16 digits when the step is a whole number above one, so Increase from 2000000000000004 with step 2 returns 2000000000000006.
- e4cab82: Keep the checked segment of `SegmentedControl` visible in forced-colors mode with a system-color border, and keep its focus ring distinct from the selection.
- 2b5afb0: `Skeleton` now always stays hidden from assistive technology. A caller `aria-hidden` prop, including `false` or `undefined`, no longer overrides it.
- cc28a9a: Keep the state of `Progress`, `Meter`, `Slider`, `RadioGroup`, `Switch`, `Toggle` and the current `Pagination` link visible in forced-colors mode with system-color borders and fills, without changing the size of any control.
- cc28a9a: Keep the selected tab of `Tabs` visible in forced-colors mode: draw its underline (or inline-end bar) with the `Highlight` system color and hide the idle ones, without changing any tab size.
- 5d29abd: Draw a high-contrast outline around highlighted Select options and Menu items in light, dark and forced-colors modes.
- 18cbeab: Preserve exact whole-number memory values when creating an OwnSand sandbox. Show a field error for oversized input before sending the create request.
- 3150fa7: Keep typed fractions in sandbox resource fields and the device vCPU limit so the console can show the whole-number error before sending a request.
- bb2fa89: Render the modal `DrawerContent` backdrop inside the content `container` so it no longer stays in the root target or document.
- c6d1bb6: Preserve all digits from bigint children in derived Select option labels.
- c0e133b: Restore focus to the button that opened an alert dialog or drawer containing an autofocus field. Autofocus also works for fields beside a closed dialog.
- e351466: Reject controller updates that change an uncontrolled Slider between single-thumb and range modes. The current value, form data and focus stay in place.
- 29ae182: Update the selected option label when its text changes while the Select list is closed.
- d559fd3: Reject empty controller writes to uncontrolled sliders so the thumb, displayed value and form data stay in sync.
- 5403c60: Keep typed negative vCPU limits through blur and Enter so the device form can show the range error before saving. An explicit zero remains valid.
- 7df2911: Show a field error when a typed sandbox TTL is outside the allowed range. Keep the create dialog open so the user can correct the value.
- 190e47e: Reject controller writes with multiple values on an uncontrolled single-thumb Slider. Keep its current value and focus.
- d340948: Use the number field's locale fallback when validating drafts under a page language tag that Intl cannot use. Fractional text stays available for validation on Enter, blur, and form submission.
- 9c5d293: Use the visible label and thumb position when a range slider thumb label contains only whitespace.
- 21efea9: Keep a typed or pasted negative memory value in the create sandbox dialog so submitting it shows a validation error instead of sending a raised value.
- 767c9fb: Return focus to the opener when a dialog with an autofocused input closes.
- bbe6397: Disable Save when stepping the dev session limit back to its saved value.
- 507a5c6: Draw a 2px inset stroke around the selected segment. The stroke has at least 3:1 contrast against the indicator fill and track in light and dark modes.
- 5f88a90: `SelectOption` now shows the text of interpolated children (for example `{os} base image`) in the trigger and in the option list instead of the raw option value, and accepts an explicit `label` that overrides the children text. An option without text still shows its value. The OwnSand Create sandbox Source select shows the readable names on every open.
- d0a3339: Show a nonempty `SelectOption` label in both the list and the selected trigger. When the label is omitted and the child text is blank, show the option value in both places.
- 9bbafe7: Skip disabled autofocus fields in drawers and alert dialogs so the next enabled autofocus field can receive focus on open.
- b7c7d75: Skip inert autofocus fields when a dialog opens so the first eligible marked field receives focus.
- 75027d4: Suppress error-driven invalid styling and accessibility state on disabled number inputs, password inputs, selects and radio groups. Restore the error cues when the control is enabled again.
- d86d255: Suppress error-driven invalid styling and accessibility state on disabled text fields and textareas. Restore the error state when the control is enabled again.
- bd8c142: Keep invalid per-user dev session limits visible in Settings and show a validation error without saving them.
- ce6371f: Wrap the `DialogActions`, `AlertDialogActions` and `DrawerActions` rows onto further lines when their actions do not fit, so long localized actions stay fully visible in a narrow panel. A row that fits stays on one line.
- cfaa094: Wrap a dialog title that has a word without spaces (for example a 100-character organization, template or API key name) inside the dialog panel instead of widening the panel, and keep the select option list inside the viewport by capping its width at the viewport minus 16px and wrapping long option names.
- 5bdb3d9: Keep toast messages and controls visible on narrow screens. Long labels wrap within the toast, and controls move to later rows when they need more room.
