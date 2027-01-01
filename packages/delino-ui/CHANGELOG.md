# delino-ui

## 0.0.14

### Patch Changes

- e61e86e: Make a failed one-time secret copy keyboard-accessible in the secret dialog. The secret is now a read-only field that joins the Tab order and takes focus with its value selected after a failed copy, so the platform Select All shortcut selects only the displayed secret instead of unrelated dialog text.
- cdc13e8: Session secret values in the SandCrew console use a multiline password field that keeps line feeds and counts them in the 32 KiB size limit. `delino-ui` `PasswordInput` accepts a `multiline` prop for multiline password fields.
- 7e24c2d: Keep a visible boundary around `Button` controls in forced-colors mode when system colors replace their fill.
- 26f0930: Show a loading status in the Gateway Cloud translation failure notice while **Retry** runs and prevent repeated retry actions until it settles.
- 86e8c4c: The locked review of an earlier sandbox create request shows the submitted resource values even when the newer draft has typed values outside the field bounds. A disabled number input now shows its controlled value and restores the typed draft when enabled again.
- 98dae2e: Keep misplaced digit group separators visible in the OwnSand create sandbox TTL fields and show the whole-number error without sending a request, and report malformed grouping from the `NumberInput` draft ref.
- 94e8349: Keep an unsaved SandRun dev session limit draft tied to its visible text when the language changes, so an English invalid draft such as `1,00` submits the German decimal value of one session instead of the cached English value of 100.
- 8771090: Show every digit of large per-user dev session limits before saving, including 2147483647 and its decremented value, so the number control no longer clips the final digits after a one-step change.

## 0.0.13

### Patch Changes

- f3484e4: Clear the fractional draft validity of a `NumberInput` when the step controls replace an invalid draft with a valid value, so a duration corrected with the buttons or arrow keys can be saved.
- c304386: Report an explicit selection of the current language from the shared language menu, so the next selection clears a failed catalog notice in Accounts, Console and DeliDev.
- b252e72: Reject a space in the fractional digits of a validated `NumberInput` draft in every locale, so a SandRun dev session limit such as `1.0 0` in English or `1,0 0` in German stays visible with a field error and sends no update.
- fce5045: Report a missing one-time secret value in the OwnSand creation dialog and disable its Copy action, so an enrollment token response with an omitted value explains how to recover instead of copying an empty string.
- 424bbed: Discard the copy confirmation or failure of a one-time secret dialog when its clipboard operation settles after the dialog closed or another secret appeared, so a delayed copy of an earlier enrollment token does not appear over a later result.
- 2ce3358: Let the Decrease button and ArrowDown bring a number field draft above its maximum into the allowed range, and stop Increase from lowering such a draft.
- b442c5e: Keep the compact navigation drawer open when you load another page of workflows or retry a failed workflow list read from the sidebar. Before, the drawer closed.

## 0.0.12

### Patch Changes

- f2f39fe: Share the class name join of the static components instead of one copy in each module.

## 0.0.11

### Patch Changes

- 4579124: Add shared `delino-ui/copy-value`, `delino-ui/secret-dialog`, `delino-ui/language-select`, and `DialogContent wide` / `useDialogOpening` helpers.
- eaee1cd: Add explicit light and dark `[data-theme]` token overrides, standalone `delino-ui/brand-logos`, `delino-ui/icons`, `delino-ui/detail-list`, `delino-ui/short-id`, and layout enhancements (`AppMainSkeleton`, `Badge` dot, `CardHeader`/`CardRow`/`CardVariant.Danger`, `DataTable`, `EmptyStateVariant.Inset`, and `ListSkeleton`).
- 01a3031: Add shared platform tabs for shell commands. On the OwnSand Add a device page, select the operating system and architecture to see the setup guide and copy the installation and enrollment commands separately.
- 621c3b3: Expand the desktop `AppShell` and Gateway console layout containers to full viewport width while keeping narrow focused views bounded.

## 0.0.10

### Patch Changes

- 8142a9b: Add shared console product layout primitives (`AppSidebarContextHeader`, `HostLanguageBanner`, `AppShellSkeleton`) and button/two-line sidebar navigation styles.

## 0.0.9

### Patch Changes

- fbc6d36: Fix sign-in restore, assistant requests, and the Chat, Tasks and Briefing views on older iOS and macOS system webviews. Preserve the interface theme, confirmation prompts and focus restoration on iOS 15.0–15.3.

## 0.0.8

### Patch Changes

- 2453a60: Keep one-shot iterable `Tabs` panels available when React repeats a render.
- 2bdca0e: Restore focus to the Members heading after a successful roster retry.
- fb6229a: Preserve findable inactive tab panels in server-rendered markup.

## 0.0.7

### Patch Changes

- 97e732f: Close the mobile navigation menu when you use browser Back or Forward, so that you can see and use the restored page.
- 74a9514: Show the Delino mark for product names such as "constructor" and "**proto**" instead of returning an inherited object member.
- ae92256: Reject number field text with misplaced digit group separators, such as "1,2,3" or "12,5" in English, instead of reading it as 123 or 125. The field keeps the text and shows its error.
- 273cbba: Keep the `aria-describedby` that you set on `DrawerContent` after the drawer description binds in the browser. The sheet names your elements first and then the description.
- 84d497c: Keep the mobile navigation menu closed after you widen the window to the desktop layout and return to the compact width. Before, the menu opened again and took focus.
- 4d81a5c: Keep an integer draft that is too large to parse when no-break spaces separate its digit groups, so forms show their range error instead of using the previous value.
- ce14318: Use the active Console language for the compact navigation drawer’s close button in OwnSand, SandRun, SandCrew and SandFlow.

## 0.0.6

### Patch Changes

- b5c8378: Replace the cramped mobile sidebar strip with a slide-in left navigation Drawer at 900px and below, add compact 2-column mobile StatGrid layout, 100dvh Dialog bounds, and touch-friendly mobile controls.
- 81fd9c9: Stop `DrawerContent` from guessing a description reference when the caller gave the content its own `id`, so server markup never points `aria-describedby` at an element that does not exist.
- 6d1e2a8: Ignore `hidden` and `aria-hidden` images when `TooltipTrigger` decides whether the trigger has a name, in server markup and on the mounted trigger, so the tooltip names a trigger whose only image is hidden.

## 0.0.5

### Patch Changes

- 2fca572: Keep an integer draft that is too large to parse when ASCII spaces separate its digit groups, so forms show their range error instead of submitting the previous value.

## 0.0.4

### Patch Changes

- 81eca3a: Open web links in an external browser from supported mobile apps. Offer a manual retry or let people stay in the app when the launch is blocked.

## 0.0.3

### Patch Changes

- b966cba: Stop a disabled `SegmentedControl` from submitting its form when Enter is pressed on an item that kept focus.
- 0fc7b05: Keep a `Slider` on its last grid point when a keyboard step or a pointer at the end passes the safe-integer range with a step above one.
- 8fb89e6: Show the selected value in the closed `Select` trigger after a custom component drops the option that supplied its label.
- 8e291da: `Accordion` without `multiple` now opens only the first item when `value` or `defaultValue` lists several items, in client and server rendering. Before, it opened every listed item.
- 81a5af6: Forward the `form` and `inputMode` props of `NumberInput` to its input. A required field now blocks a form outside its DOM ancestry, and a caller keyboard mode reaches the input.
- eccaed2: Focus a native `autoFocus` control when `DialogContent` with the default `initialFocus` opens in a same-origin iframe, instead of an earlier tabbable element.
- ef53dc7: Forward the label click of a custom `Checkbox` to the visible checkbox when it renders into a same-origin iframe, so the hidden input and the submitted form value match the visible state.
- 2840c38: Keep inactive findable tab panels out of the vertical `Tabs` gap, so the selected panel keeps its 24px spacing and its width.
- 7d8c30c: Name `Progress`, `Meter` and a range `Slider` group with the `aria-label` or `aria-labelledby` of a custom `render` element when the component has no accessible name prop. The visible label no longer replaces that name.
- 33b9567: Press only the first listed value of a `ToggleGroup` without `multiple` when `defaultValue` or `value` lists several, in server markup, after hydration and after a controlled update.
- 1196e1b: Show the label of the selected row in the trigger of an open `Select`, also when a custom component renders a different label in each instance.
- ab1741b: Keep focus on the previous element when `PopoverContent` with `initialFocus="none"` opens in a same-origin iframe and contains a native `autoFocus` control.
- 0869d1c: Keep the form value of a custom radio in sync when its label is clicked in a same-origin iframe.
- a825667: Show the visible child text of a selected `SelectOption` that has an empty `label`, instead of a blank `Select` trigger or option row.
- 93a660a: Exclude `tabIndex` from `SkeletonProps` and drop it at render time, so a decorative `Skeleton`, which is hidden from screen readers, can no longer become an empty keyboard tab stop.
- cbd412f: Keep a caller `aria-describedby` on a `TooltipTrigger` next to the tooltip reference, so the trigger is described by both.
- cbd412f: Name an icon-only `TooltipTrigger` from its tooltip in server markup and after hydration, and switch between name and description when the mounted trigger gains or loses its own name.
- a171b4f: Give each accordion trigger `aria-controls` for its panel in the server markup and the first hydration render, so assistive technology can follow the reference before and without client scripts. A trigger without a mounted panel still has no reference.
- 497093e: Link a `DrawerDescription` from the sheet with `aria-describedby` in server-rendered markup, instead of only after hydration.
- 5acaaed: Give each tab `aria-controls` for its panel in the server markup and the first hydration render when the panel is in the page and `Tabs` finds the `TabsPanel` in its own children, so assistive technology can follow the reference before and without client scripts. A tab without a mounted panel still has no reference.
- 8ea7e99: Name the option list of an initially open `Select` by its visible label in server-rendered markup, instead of pointing `aria-labelledby` at a missing element.
- de2fdf7: Name an initially open menu and its labeled groups in server-rendered markup, and keep a caller `aria-label` on the menu or a group.
- 0d1e364: Name and describe an initially open popover by its title and description in server-rendered markup, without references to missing elements.
- 967ce1f: Let page controls under an always-expanded `ToastRegion` receive clicks while its toast list is empty.
- 4985a07: Render the `DialogContent` and `AlertDialogContent` backdrop inside the content `container`, so it no longer stays in the root target or document when the content uses a custom portal.
- 5c24a31: Keep the UI SDK payload type parameter on `DialogContent` and `DialogContentProps`, so a `render` callback reads a typed `state.payload`.
- 5c24a31: Keep the UI SDK payload type parameter on `DrawerContent`, `DrawerContentProps`, `MenuContent` and `MenuContentProps`, so a `render` callback reads a typed `state.payload`.
- ed0cdf7: Measure an open toast again when the viewport grows or the on-screen keyboard closes, so it grows to its content instead of keeping the height of the smaller viewport.
- 760806a: Scroll an expanded `ToastRegion` so that the toast focused by the notification shortcut (`F6`) is fully visible in a short viewport.
- 1f28367: Let a touch user scroll a toast that is taller than the viewport bound. A vertical pan on an overflowing toast scrolls it and keeps it open, so tall text and the action and cancel buttons are reachable. A toast that does not overflow still closes with its swipe.
- 9ccfe1f: Skip marked elements with a noneditable `contenteditable` value when a dialog or panel chooses its opening focus.
- 8260c0c: Skip controls that a shadow tree places in an inert slot when a dialog or panel chooses its opening focus.
- fa4e462: Remove `aria-invalid` and `data-invalid`, and with them the danger border, from a field that a native disabled `<fieldset>` disables, as the field already does for the `disabled` prop. The field keeps its description, and the supplied error and its cues return when the fieldset is enabled again.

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
