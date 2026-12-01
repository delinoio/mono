# packages-delino-ui foundation contract

## Scope

This contract owns the [`delino-ui`](project-delino-ui.md) package at `packages/delino-ui/`:

- `packages/delino-ui/package.json`: package manifest, subpath exports and pinned dependencies.
- `packages/delino-ui/src/`: component source, the shared stylesheet `styles.css` and unit tests.
- `packages/delino-ui/rstest.config.ts`: unit test configuration.
- `packages/delino-ui/tsconfig.json`: TypeScript configuration for the type check.

## Runtime and Language

- Language: TypeScript with React 19 (`"jsx": "react-jsx"`).
- Component foundation: UI SDK, `@ui-sdk/core` and `@ui-sdk/react`, pinned to an exact version. UI SDK is headless: it renders unstyled parts with `data-slot` and state attributes such as `data-open`, `data-checked` and `data-pending`.
- Test runner: Rstest `@rstest/core` with the `happy-dom` environment and Testing Library.
- Runtime: the browser of the consuming app. Node.js from root `.nvmrc` runs the type check and tests. Rules that correct right-to-left layout use the `:dir()` pseudo-class (Chrome 120, Safari 16.4, Firefox 49 and newer). A consuming app whose build targets older browsers must keep `:dir()`: a build that lowers it to `:lang()` applies those rules only to pages whose `lang` is a right-to-left language.
- Distribution: TypeScript source through `package.json` `exports`. The package has no build script and writes no `dist` directory. Consumers compile it with Rsbuild or Rspress, which transpile workspace sources outside `node_modules`.
- Deviation from repository defaults: TypeScript instead of Go, because the package is consumed by React web apps.

## Users and Operators

- Maintainers of Delino web apps under `apps/` who build user interfaces.
- Users of those apps, who get consistent keyboard, focus and screen reader behavior.

## Interfaces and Contracts

Each export is a stable interface. Exported enums are the stable identifiers for variants and sizes.

- `delino-ui/button`
  - `Button`: a styled UI SDK `Button`. It accepts all UI SDK `Button` props. A Promise returned from `onClick` keeps the button pending (`data-pending`, `aria-busy`) until it settles, and further presses do nothing.
  - `ButtonVariant`: `Primary` (`primary`), `Secondary` (`secondary`), `Danger` (`danger`). The default is `Primary`.
  - `ButtonSize`: `Small` (`small`), `Medium` (`medium`), `Large` (`large`). The default is `Medium`.
  - `fullWidth`: stretches the button to the width of its container.
- `delino-ui/text-field`
  - `TextField`: a labeled text input. Props: `label` (required), `description`, `error`, and all UI SDK `Input` props such as `value`, `defaultValue`, `onValueChange`, `name`, `type`, `required` and `autoFocus`. The field connects the label, description and error to the input.
  - The default controls of `TextField`, `Textarea` and `Switch` use a nonempty caller `id` as the native label target in server-rendered markup and after hydration. When the caller omits `id`, the label refers to the generated control ID in both cases. Empty IDs and custom control renderers use UI SDK label binding.
  - An enabled field with a non-empty `error` shows the message and marks the field invalid. The error element has a stable id, so its `aria-describedby` reference resolves in statically rendered markup. When disabled, `TextField`, `Textarea`, `NumberInput`, `PasswordInput`, `Select` and `RadioGroup` keep the description and suppress the supplied error message, its reference, the invalid state and the invalid border. Reenabling the field restores those error cues if the error is still present. Without `error`, an enabled field shows the browser's validation message after a failed submit.
  - A `description` of `undefined`, `null`, `false` or `""` means no description: `TextField`, `Textarea`, `PasswordInput`, `NumberInput`, `Slider`, `Switch`, `Checkbox`, `RadioGroup` and `Select` show no description and add no `aria-describedby` reference that has no matching element in statically rendered markup. `Checkbox` renders no description element. The other components render an empty description element with the `hidden` attribute, so the id that the UI SDK predicts before the field binds still resolves, and the package styles give that element `display: none`, so the layout does not change. Any other value renders and is referenced, including the number `0`.
  - When the input is the single critical input of a form, pass `autoFocus`. Outside the panels rendered by `DialogContent`, `AlertDialogContent` and `DrawerContent`, React focuses the field on mount. This includes forms alongside a closed panel under the same root. At panel opening, the field defers autofocus to the UI SDK and sets `data-autofocus` on the input. Inside `DialogContent`, `AlertDialogContent` and `DrawerContent`, disabled fields omit the generated marker so the SDK can find the next marked field. After the SDK completes initial focus for that open Dialog, React focuses a newly mounted enabled field with `autoFocus`. Inside `AlertDialogContent` and `DrawerContent`, the field defers to the SDK throughout the open panel. A `data-autofocus` passed to `TextField` by the caller takes precedence over the generated marker. The SDK captures the opener before it focuses the marked input, even if a close button comes earlier in tab order. Focus returns to the mounted opener after dismissal, including when an ordinary button opens a controlled panel. Explicit `initialFocus` and `finalFocus` and the SDK touch focus policy still apply. For automatic opening focus, `Dialog` selects the first tabbable element marked with `autofocus` or `data-autofocus` in document order. It skips markers on controls inside an inert subtree. If no marked element is tabbable, it focuses the first tabbable descendant or the panel itself if there are none.
- `delino-ui/switch`
  - `Switch`: a labeled on/off setting. Props: `label` (required), `description`, and all UI SDK `Switch` props such as `checked`, `defaultChecked`, `onCheckedChange`, `name` and `disabled`. It renders with role `switch` and a hidden native input for forms. The thumb travels to the inline-end edge, so it mirrors under `dir="rtl"`.
- `delino-ui/dialog`
  - `Dialog`: the modal dialog root. It accepts the UI SDK `Dialog` props except `dismissible`, `modal` and `presentation`, which are removed so that every dialog is modal with a backdrop, closes with the Escape key and is centered. Use `Drawer` for a sheet.
  - `DialogTrigger` and `DialogClose`: buttons styled like `Button`, with `variant` and `size`. The trigger defaults to `Primary`, the close button to `Secondary`. A Promise returned from the `DialogClose` `action` keeps the dialog open until it settles.
  - `DialogContent`: the dialog panel. It also renders the backdrop. It defers input autofocus to the UI SDK during opening, including fields composed through the content `render` prop.
  - `DialogTitle` (level 2 heading, names the dialog), `DialogDescription` and `DialogActions` (button row). A title with a word that has no space, such as a 100-character name, breaks inside the word instead of widening the panel; a short title stays on one line.
  - `createDialogController` and the `DialogController` type are re-exported from UI SDK for dialogs that open from outside a trigger.
- `delino-ui/textarea`
  - `Textarea`: a labeled multi-line text input. Props: `label` (required), `description`, `error`, and all UI SDK `Textarea` props such as `value`, `defaultValue`, `onValueChange`, `name`, `rows`, `autoResize` and `autoFocus`. It follows the same error and focus rules as `TextField`.
- `delino-ui/checkbox`
  - `Checkbox`: a labeled checkbox. Props: `label` (required), `description`, and all UI SDK `Checkbox` props such as `checked`, `defaultChecked`, `onCheckedChange`, `name`, `value` and `disabled`. Pressing the label toggles it. The description describes the checkbox through `aria-describedby`; a caller `aria-describedby` is added before the description id instead of replacing it. It shows a check while checked and a dash while indeterminate. It wraps the checkbox in a native `label` instead of a UI SDK `Field`, so that it also works inside `CheckboxGroup`, which assigns each checkbox its own id.
  - `CheckboxGroup`: a styled UI SDK `CheckboxGroup` that keeps one list of checked `Checkbox` values. Consumers name it with `aria-label` or `aria-labelledby`.
  - The `CheckedState` type is re-exported from UI SDK.
- `delino-ui/radio-group`
  - `RadioGroup`: a labeled group with one checked value. Props: `label` (required, names the group), `description`, `error`, and all UI SDK `RadioGroup` props such as `value`, `defaultValue`, `onValueChange`, `name`, `required` and `disabled`. It follows the same error rules as `TextField`. Arrow keys move between options.
  - `RadioGroupItem`: one option. Props: `value`, `children` (the visible option name) and the other UI SDK `Radio` props. A custom radio uses the visible option name before and after hydration. An explicit `aria-label` or `aria-labelledby` on the radio takes precedence.
- `delino-ui/select`
  - `Select`: a labeled single-value picker. Props: `label` (required), `description`, `error`, `placeholder`, `value`, `defaultValue`, `onValueChange`, `name`, `required`, `disabled` and the other UI SDK `Select` options except `multiple`. `className` applies to the trigger. It follows the same error rules as `TextField`. The value type is `string`. An untyped `multiple` value is ignored at runtime, so `Select` always stays single-value. The trigger displays changes to the selected `SelectOption`'s derived text or nonempty explicit label while the list is closed. The update leaves the selection unchanged and does not call `onValueChange`. A caller-provided `itemToLabel` supplies the trigger label when present. A long value stays on one line and is truncated with an ellipsis instead of widening the trigger. The option list is at least as wide as the trigger, up to a limit of the viewport width minus 16px (8px on each side). Long words in options can wrap within the list.
  - `SelectOption`: one option. Props: `value` (required string), `children` (the visible option name), `label` (optional text that overrides the text of `children`), `disabled` and the other UI SDK `SelectItem` props. A check marks the selected option. A nonempty `label` supplies the text for the trigger and option list. An empty explicit label keeps the existing list text from string children. When the caller omits `label`, `SelectOption` derives it from `children`. It converts strings, numbers and bigints to text and preserves every bigint digit. It reads arrays and the children of nested elements in order and skips booleans, `null` and `undefined`. Interpolated children such as `{os} base image` show their full text. If the derived text is empty or whitespace only, both the option list and the trigger show the option value.
- `delino-ui/tabs`
  - `Tabs`, `TabsList`, `TabsTab` and `TabsPanel`: styled UI SDK tabs parts with all their props. Each tab and its panel use the same `value`. `orientation="vertical"` lays the tab list out as a column beside the panel, with the selection marker on the inline-end edge (it mirrors in right-to-left text). In forced-colors mode the selected tab draws its underline (horizontal) or inline-end bar (vertical) in the `Highlight` system color and the other tabs draw none. Consumers name `TabsList` with `aria-label`.
- `delino-ui/tooltip`
  - `Tooltip`, `TooltipTrigger` and `TooltipContent`: styled UI SDK tooltip parts with all their props. `TooltipContent` defaults `sideOffset` to 8 pixels. The default tooltip is at most 280px wide, including padding. Long unbroken text wraps within that width. Tooltips hold plain text only, because they cannot receive focus; interactive content goes in a dialog.
- `delino-ui/toast`
  - `ToastRegion`: shows the toast queue at the bottom center of the viewport by default (`side`, `align`). Each toast shows its title, description, action button (`Primary`) and cancel button (`Secondary`). The message and controls share one row when space permits. Controls flow to later rows in their original order when they need more room. Text in the message and control labels can wrap within the toast, including unbroken text such as an email address. The front toast and each expanded toast grow to fit their content. The region keeps a 16px offset from each viewport edge plus the device safe area (`env(safe-area-inset-*)`, which applies when the page sets `viewport-fit=cover`; the centered region and the `start`/`end` width also subtract the horizontal insets so they stay clear of both sides), and `align="start"` and `align="end"` follow the computed CSS direction in horizontal layouts. Each physical edge uses the safe-area inset on that side. It accepts the UI SDK `ToastRegion` props except `children`. Apps render it once near the root. A toast has no outline (the package resets the UI SDK border), except that an `error` toast has a 1px border in the package color `--dui-color-danger-inverse` (`#ff6b78` in light mode and `#d22030` in dark mode, each at least 3:1 on the toast surface, which inverts with the color scheme) as its only error cue. The package draws this border itself, so apps do not need the optional UI SDK stylesheet (`@ui-sdk/core/web.css`).
  - `toast` and `createToaster` are re-exported from UI SDK. `toast()` adds a toast from anywhere; `createToaster()` creates a separate queue for a region's `toaster` prop.
  - The `ToastData`, `Toaster` and `ToastType` types are re-exported from UI SDK.
- `delino-ui/alert-dialog`
  - `AlertDialog`: the alert dialog root. It accepts the UI SDK `AlertDialog` props except `dismissible`, which is removed so that every alert dialog closes with the Escape key. A press outside never closes it.
  - `AlertDialogTrigger` and `AlertDialogClose`: buttons styled like `Button`, with `variant` and `size`. The trigger defaults to `Primary`, the close button to `Secondary`. `AlertDialogClose` reports its `value` as the `returnValue` of `onOpenChange`; `value="confirm"` is the agreeing answer. When the panel opens without a marked input or an explicit initial focus target, it focuses the first close button, so consumers put the least destructive answer first.
  - `AlertDialogContent` (renders the backdrop), `AlertDialogTitle` (level 2 heading, names the dialog), `AlertDialogDescription` and `AlertDialogActions` share the `Dialog` styles. The content defers input autofocus to the UI SDK and preserves focus return after Escape or Cancel.
  - `createAlertDialogController`, `createConfirm` and the `AlertDialogController` type are re-exported from UI SDK.
- `delino-ui/avatar`
  - `Avatar`: a round picture. Props: `alt` (required), `fallback` (required, usually initials), `src`, `size` and the other UI SDK `Avatar` props. An empty or whitespace-only `src` counts as no URL: no image renders and the fallback shows, and so does an untyped `null` or other non-string `src`, without throwing. The fallback shows until the image loads and stays when it fails. When a replacement image is pending, the fallback shows again and the image is hidden from assistive technology. The root, ref and focus stay in place. The loading callback receives `loading` with reason `src-change`. A replacement image that has already loaded stays visible. If `alt` is empty, the fallback is decorative and hidden from assistive technology. If `alt` is nonempty, the fallback has role `img` with the `alt` text as its name. The loaded image uses the supplied `alt` on the native `img` element.
  - `AvatarSize`: `Small` (`small`, 24px), `Medium` (`medium`, 40px), `Large` (`large`, 64px). The default is `Medium`.
- `delino-ui/progress`
  - `Progress`: a named progress bar. Props: `label` (required), `showValue` (shows the formatted value, such as `40%`), and all UI SDK `Progress` props such as `value`, `min`, `max` and `format`. Before and after hydration, the accessible name comes from a nonblank caller `aria-labelledby` first, then a nonblank caller `aria-label`, then the visible label. The visible label stays on screen in all cases. A `null` value shows an indeterminate bar, and its sweep mirrors under right-to-left text.
- `delino-ui/separator`
  - `Separator`: a styled UI SDK `Separator` with all its props, such as `orientation`.
- `delino-ui/password-input`
  - `PasswordInput`: a labeled password field with a show/hide button. Props: `label` (required), `description`, `error`, `toggleLabel` (the button's accessible name, default `Show password`), `placeholder`, `autoFocus`, and all UI SDK `PasswordInput` props such as `value`, `defaultValue`, `onValueChange`, `visible`, `autoComplete`, `name`, `required` and `disabled`. The button keeps the same name in both states and reports the state with `aria-pressed`. It follows the same error and focus rules as `TextField`. With `autoFocus`, the component sets `data-autofocus` on its control so the input becomes the initial focus target inside the panel, even when the close button comes first; a `data-autofocus` passed by the caller is ignored, because only the control may be the initial focus target and a caller attribute on the non-tabbable root element would take the focus away from it. A caller `aria-describedby`, `aria-label` or `aria-labelledby` goes to the input, not to the root element, which has no role; the caller `aria-describedby` ids come before the description and error ids.
- `delino-ui/number-input`
  - `NumberInput`: a labeled number field with minus and plus buttons. Props: `label` (required), `description`, `error`, `decrementLabel` and `incrementLabel` (button names, default `Decrease` and `Increase`), `placeholder`, `autoFocus`, and all UI SDK `NumberInput` props such as `value`, `defaultValue`, `onValueChange`, `onValueCommit`, `min`, `max`, `step`, `format`, `name` and `disabled`. An empty input has the value `null`. A plain decimal field can pass `draftRef` to check the typed text with `hasFraction()`. Enter and blur keep typed fractions so the form can validate them before submission. A plain decimal field with `draftRef` can also set `preserveBelowMin` to keep typed values below `min` on Enter and blur. Set `preserveBelowMin="zero"` to keep only typed zero when it is below `min`. The form reads the retained values with `valueBelowMin()`, which returns `null` when there is no such draft. For a field that requires whole numbers in a range, set `validateDraftBounds` to preserve nonempty drafts outside `min` or `max` or without a numeric value. Set `validateDraftBounds="max"` to check the upper bound and keep nonempty drafts without a numeric value. In this mode the SDK still clamps values below `min`, except for drafts kept by `preserveBelowMin`. The draft ref checks these conditions with `isInvalid()`, and `onDraftChange` reports validity as the user types and when a step replaces an invalid draft with a valid value. Empty drafts are valid for this check. The step controls still use `min`. For a plain decimal field that needs to keep only out-of-range integers, pass `integerBoundsDraftRef`. Enter and blur preserve these integers, and the ref reads them with `valueOutsideBounds()`. The SDK still commits fractional drafts and handles step controls as usual. It follows the same error and focus rules as `TextField`. With `autoFocus`, the component sets `data-autofocus` on its control so the input becomes the initial focus target inside the panel, even when the close button comes first; a `data-autofocus` passed by the caller is ignored, because only the control may be the initial focus target and a caller attribute on the non-tabbable root element would take the focus away from it. A caller `aria-describedby`, `aria-label` or `aria-labelledby` goes to the input, not to the root element, which has no role; the caller `aria-describedby` ids come before the description and error ids. The group is as wide as its control and step buttons and is not stretched by a flex or grid parent.
- `delino-ui/slider`
  - `Slider`: a labeled slider. Props: `label` (required), `description`, `showValue` (shows the formatted value), `thumbLabels` (the accessible names of the thumbs of a range), and all UI SDK `Slider` props such as `value`, `defaultValue`, `onValueChange`, `onValueCommit`, `min`, `max`, `step`, `format`, `name` and `disabled`.
  - A number or an array of one value renders one thumb named by `label`. An array of more than one value renders a range with one thumb per value. A `thumbLabels` entry with non-whitespace text names its range thumb. An omitted, empty or whitespace-only entry uses the visible `label` and the one-based position, such as `Price 1 of 2`. The name references the rendered label, including when it is a React node.
  - In static markup and after mount, a range group uses the caller's nonblank `aria-labelledby`, then the caller's nonblank `aria-label`, then the visible `label`.
  - The first nonempty controlled value establishes single-thumb or range mode. Subsequent controlled values in the same mode apply, including scalar and one-element array updates in single-thumb mode and thumb-count changes in range mode. During active control, an incompatible value keeps the last compatible value and focused thumb in place. Omitting `value` or passing `undefined` releases control and keeps the current values and thumbs. After release, an incompatible value leaves the slider uncontrolled and preserves its live values and focus. A compatible value resumes control, including when the caller reuses the last accepted value.
  - A scalar `NaN` supplied as `value` uses the current `min` and follows the single-thumb mode rules. An empty array or scalar `NaN` supplied as `defaultValue` counts as absent. Passing `value={[]}` after a controlled value remounts the slider at the current `defaultValue`, or at `min` (0 by default) when there is no default. The focused thumb loses focus. The next nonempty controlled value establishes the mode again.
  - A compatible uncontrolled `defaultValue` changes the target of the next native form reset. It must match the original default's thumb count for the mounted mode. The live values and focus stay in place until reset. Absent, empty or incompatible defaults preserve the reset target. When control is released and the original default cannot represent the mode, a native form reset uses the first controlled value for that mode. A native reset reports the restored value through `onValueChange` with reason `reset`.
  - Controller updates to an uncontrolled slider accept a number or a one-element array in single-thumb mode and an array of two or more values in range mode. The committed range values determine the thumb count and positional names. An empty array or an update that changes the mode returns `false` from `setValue` before calling `onValueChange` and preserves the current value, form data, displayed value and focus. A caller-canceled update also returns `false` and preserves the current value.
- `delino-ui/segmented-control`
  - `SegmentedControl` and `SegmentedControlItem` present mutually exclusive choices in a row or column. The indicator slides to the checked item and draws a 2px inset stroke. The stroke contrasts at least 3:1 with both the indicator fill and track in light and dark modes. In forced-colors mode, a `Highlight` system-color border marks selection and an offset `CanvasText` outline marks keyboard focus. These cues preserve the indicator and item dimensions. The components accept all UI SDK `SegmentedControl` and `SegmentedControlItem` props. Consumers name the control with `aria-label` or a surrounding field label.
- `delino-ui/toggle`
  - `Toggle`: a styled UI SDK `Toggle` with all its props and `size` (`ButtonSize`, default `Medium`). It reports its state with `aria-pressed`.
  - `ToggleGroup`: a styled UI SDK `ToggleGroup` with all its props. Each `Toggle` inside has a `value`; one is pressed at a time unless `multiple` is set. Consumers name it with `aria-label`.
- `delino-ui/accordion`
  - `Accordion`: a styled UI SDK `Accordion` with all its props. The value is an array of open item values; one item opens at a time unless `multiple` is set.
  - `AccordionItem`: one section. Props: `title` (required, the heading text), `headingLevel` (`AccordionHeadingLevel`), `children` (the panel content) and the other UI SDK `AccordionItem` props such as `value` and `disabled`. It renders the heading, trigger button and panel; the panel height animates.
  - `AccordionHeadingLevel`: `H2` (`h2`) to `H6` (`h6`). The default is `H3`.
  - `createAccordionController` and the `AccordionController` type are re-exported from UI SDK.
- `delino-ui/collapsible`
  - `Collapsible`, `CollapsibleTrigger` and `CollapsiblePanel`: styled UI SDK collapsible parts with all their props. The trigger is styled like `Button`, with `variant` (default `Secondary`) and `size`. The panel height animates.
  - `createCollapsibleController` and the `CollapsibleController` type are re-exported from UI SDK.
- `delino-ui/popover`
  - `Popover`: the popover root. It accepts the UI SDK `Popover` props except `dismissible`, which is removed because the content has the dialog role and must close with the Escape key.
  - `PopoverTrigger` and `PopoverClose`: buttons styled like `Button`, with `variant` and `size`. Both default to `Secondary`; the close button defaults to `Small`.
  - `PopoverContent` (defaults `sideOffset` to 8 pixels), `PopoverTitle` (level 2 heading, names the popover) and `PopoverDescription`.
  - `createPopoverController` and the `PopoverController` type are re-exported from UI SDK.
- `delino-ui/menu`
  - `Menu`: a UI SDK `Menu` with all its props. Each `MenuItem` has a `value`, and `onAction` receives it. A Promise returned from `onAction` keeps the item pending and the menu open until it settles.
  - `MenuTrigger`: a button styled like `Button`, with `variant` (default `Secondary`) and `size`.
  - `MenuContent` (defaults `sideOffset` to 8 pixels), `MenuItem` (`destructive` shows the danger color), `MenuGroup`, `MenuGroupLabel` and `MenuSeparator`: styled UI SDK parts with all their props.
  - `createMenuController` and the `MenuController` type are re-exported from UI SDK.
- `delino-ui/drawer`
  - `Drawer`: a sheet that slides in from an edge of the screen. It accepts the UI SDK `Drawer` props, such as `side`, `snapPoints` and `modal`, except `dismissible`, which is removed so that every drawer closes with the Escape key.
  - `DrawerTrigger` and `DrawerClose`: buttons styled like `Button`, with `variant` and `size`. The trigger defaults to `Primary`, the close button to `Secondary`. A Promise returned from the `DrawerClose` `action` keeps the drawer open until it settles.
  - `DrawerContent` (renders the backdrop only for a modal drawer, that is when `modal` is unset or `true`; `modal={false}` and `"trap-focus"` render no backdrop, so the page stays usable and undimmed), `DrawerTitle` (level 2 heading, names the drawer), `DrawerDescription` and `DrawerActions` (button row). UI SDK moves the sheet and fades the backdrop; the styles set only size, surface and color. The content defers input autofocus to the UI SDK and preserves focus return after Escape or Cancel.
  - `createDrawerController` and the `DrawerController` and `DrawerSide` types are re-exported from UI SDK.
- `delino-ui/pagination`
  - `Pagination`: a navigation landmark with previous and next steps, page links and ellipses for long ranges. Props: `aria-label` (required), `previousLabel` and `nextLabel` (step names, default `Previous page` and `Next page`), and all UI SDK `Pagination` props such as `page`, `defaultPage`, `onPageChange`, `pageCount`, `total`, `pageSize`, `siblings`, `boundaries` and `getHref`. With `getHref` the parts are links; without it they are buttons. The current page has `aria-current="page"`. The previous and next icons mirror under `dir="rtl"`.
  - `createPaginationController` and the `PaginationController` type are re-exported from UI SDK.
- `delino-ui/meter`
  - `Meter`: a named measurement bar within a known range, such as storage used. Props: `label` (required), `showValue`, and all UI SDK `Meter` props such as `value`, `min`, `max` and `format`. Before and after hydration, the accessible name comes from a nonblank caller `aria-labelledby` first, then a nonblank caller `aria-label`, then the visible label. The visible label stays on screen in all cases. It shares the `Progress` styles. Use `Progress` for the progress of a task.
- `delino-ui/badge`
  - `Badge`: a short status or count label in a `span`, with all `span` props. It has no UI SDK part because it has no behavior. Its text must carry the meaning; color alone must not.
  - `BadgeVariant`: `Neutral` (`neutral`), `Accent` (`accent`), `Danger` (`danger`). The default is `Neutral`.
- `delino-ui/card`
  - `Card` (a `section`), `CardTitle` (level 3 heading), `CardDescription` and `CardActions` (button row): a static surface that groups related content, with all props of their elements. Consumers name the card with `aria-labelledby` pointing to its title, or with `aria-label`.
- `delino-ui/skeleton`
  - `Skeleton`: a pulsing placeholder for loading content. Props: `width` and `height` (CSS lengths; defaults `100%` and `1em`), `circle` (draws a circle; an omitted `width` or `height` follows the given side through a square `aspect-ratio`, so the placeholder stays round also for a percentage size, and both default to `1em` when both are omitted; give both to draw an ellipse; a circle keeps its size and is neither stretched nor shrunk by a flex or grid container, because the stylesheet sets `align-self: flex-start`, `justify-self: flex-start` and `flex-shrink: 0` on it, so a circle stays round in a flex row with less room than its diameter; a rectangular Skeleton can still shrink), and the other `span` props except `children`. It is hidden from screen readers; consumers mark the loading region with `aria-busy`. The pulse stops under `prefers-reduced-motion`.
- `delino-ui/styles.css`
  - Declares the cascade layer order `ui-sdk, delino-ui`. UI SDK rules are in `ui-sdk`; package rules are in `delino-ui`. Unlayered app styles override both, so an app-level global rule for `a` must exclude `.dui-button` without raising its specificity (`a:where(:not(.dui-button))`, not `a:not(.dui-button)`, which would beat one-class link rules such as `.list-link`): an anchor that renders a `Button` with `href` (for example a toast action) keeps the `Button` text color, and a bare `a { color }` rule would paint the link color on the accent background.
  - Includes the UI SDK rule that hides closed parts with `hidden`, because statically rendered pages do not get it from UI SDK before hydration.
  - Defines design tokens as `--dui-*` custom properties on `:root`, with dark values under `prefers-color-scheme: dark`. Text tokens meet a 4.5:1 contrast ratio, and control borders, focus rings and state indicators meet 3:1 (WCAG 2.1 SC 1.4.3 and SC 1.4.11). The placeholder text of `TextField`, `Textarea`, `NumberInput` and `PasswordInput` uses `--dui-color-text-muted` at full opacity instead of the browser default (`#757575` in Chromium, 3.60:1 on the dark field surface `#1e1e24`), so it meets 4.5:1 in both modes (`#4e5968` on `#ffffff` 7.11:1, `#b0b8c1` on `#1e1e24` 8.27:1). The `Select` placeholder already uses the same token. Focus rings meet 3:1 against the surface they sit on, including the inverted toast surface in dark mode, where `.dui-toast` uses the light-theme ring `#3182f6` (3.55:1 on `#f9fafb`) instead of the dark ring. The state indicators include the Progress, Meter and Slider fill, the Select option check, the SegmentedControl selection stroke and the pressed Toggle stroke. They use `--dui-color-accent-graphic` (`#1b64da` in light mode, `#4593fc` in dark mode: 3.54:1 on the dark track and 4.50:1 on the dark highlighted option) instead of `--dui-color-accent`, which stays `#1b64da` in both modes for filled controls with `#ffffff` text (Button, Badge, Switch, Checkbox).
  - Draws a 2px inset stroke on a pressed Toggle. The stroke meets 3:1 contrast against the pressed fill and the default surface in light and dark mode. It leaves room for the offset keyboard focus outline and does not change the button size.
  - Keeps state cues visible in forced-colors mode (`@media (forced-colors: active)`, one block at the end of the layer) for `SegmentedControl`, `Tabs`, `Progress`, `Meter`, `Slider`, `RadioGroup`, `Switch`, `Toggle` and the current `Pagination` link: tracks and the Switch get a `CanvasText` border, filled parts, the checked Radio dot, the on Switch, the pressed Toggle and the current page use the `Highlight` system color, and none of them changes size. A pressed Toggle uses `HighlightText` for its label and drops the inset stroke.
  - In forced-colors mode, a pressed Toggle and the current Pagination link draw a 2px solid `CanvasText` outline with a 2px offset on keyboard focus. This puts the focus cue against the surrounding `Canvas`. The `Highlight` fill and `HighlightText` label show the control's state even after focus moves away.
  - Uses `dui-` class names. Rendering parts accept `className`, and the package class comes first. `Popover`, `Menu`, `Dialog`, `AlertDialog`, `Drawer` and `Tooltip` are non-rendering roots: they accept no `className` and render no host element. `TooltipTrigger` has no package class.

## Storage

The package has no storage.

## Security

- The package contains no secrets, network calls or browser storage.
- UI SDK adds CSS at runtime. A Content Security Policy without `'unsafe-inline'` in `style-src` must give UI SDK a nonce, as the [UI SDK styling guide](https://ui-sdk.dev/docs/react/styling-and-animation) describes. Current Delino apps set no Content Security Policy.

## Logging

The package does not log. UI SDK components accept a `debug` prop that logs state changes in development builds only; do not leave it in committed code.

## Build and Test

Run from the repository root:

- `pnpm install --frozen-lockfile`
- `pnpm exec turbo run typecheck --filter=delino-ui`: TypeScript type check.
- `pnpm exec turbo run test --filter=delino-ui`: Rstest unit tests for rendering, props, naming, selection, keyboard and dismissal behavior, and for static (server-rendered) markup: description and error id references, empty descriptions, disabled-field errors, caller ARIA routing and gauge names. `src/components.test.tsx`, `src/disclosure-and-input.test.tsx`, `src/ssr-field-error.test.tsx` and `src/ssr-gauge-name.test.tsx` hold them.

Root `pnpm test` and `pnpm typecheck` include the package. The package has no `build` or `dev` script. CI runs its `typecheck` and unit `test` scripts in the `workspace-packages` job whenever a path inside the package changes and for every push to `main`, as the [workflow contract](repository-workflow-contract.md#validation) describes.

## Dependencies and Integrations

- `@ui-sdk/core` and `@ui-sdk/react` (Apache-2.0), pinned to the same exact version in `dependencies`. UI SDK is in public beta and its APIs can change before general availability, so upgrade both packages together, read their changelogs and run the unit tests.
- `react` and `react-dom` 19 as peer dependencies.
- `@rstest/core`, `happy-dom`, `@testing-library/react`, `@testing-library/dom`, `typescript` and the React type packages as development dependencies.
- Consumers: the [OwnSand console](apps-ownsand-console-foundation.md#dependencies-and-integrations) (`apps/ownsand`), [delino-accounts](apps-delino-accounts-foundation.md#dependencies-and-integrations) (`apps/delino-accounts`), and the [SandRun console](apps-sandrun-console-foundation.md#dependencies-and-integrations) (`apps/sandrun`) declare `"delino-ui": "workspace:*"` in their dependencies. An app that starts using the package adds the same entry, records the use in its own contract and is added to this list.

## Change Triggers

- Update [project-delino-ui.md](project-delino-ui.md) when exports, component IDs or the styling contract change.
- Update the contracts of consuming apps when an export changes in a way that breaks them.
- Update the consumer list in [Dependencies and Integrations](#dependencies-and-integrations) when an app adds or drops the `delino-ui` dependency.
- Update [repository-workflow-contract.md](repository-workflow-contract.md) when the package enters CI.
- Update `packages/AGENTS.md` only under the [instruction-update policy](README.md#instruction-update-policy).

## References

- [project-delino-ui.md](project-delino-ui.md)
- [repository-defaults.md](repository-defaults.md)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [repository-dependency-security-contract.md](repository-dependency-security-contract.md)
- [UI SDK documentation](https://ui-sdk.dev/docs)
- [UI SDK source](https://github.com/vercel-labs/ui)
- [Rstest documentation](https://rstest.rs/)
