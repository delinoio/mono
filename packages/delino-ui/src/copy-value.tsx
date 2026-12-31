// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import {
  Button,
  type ButtonProps,
  ButtonSize,
  ButtonVariant,
} from "./button.tsx";
import { toast } from "./toast.tsx";

const DEFAULT_COPIED_DURATION_MS = 2000;

export type CopyButtonProps = Omit<ButtonProps, "children" | "onClick"> & {
  /** Text written to the clipboard when activated. */
  value: string;
  /** Visible button label. */
  label: string;
  /** Optional temporary button label shown after a successful copy. */
  copiedLabel?: string;
  /** Milliseconds to display `copiedLabel`. Defaults to `2000`. */
  copiedDurationMs?: number;
  /** Optional success toast message shown via `delino-ui/toast`. */
  copiedMessage?: string;
  /** Optional failure toast message shown via `delino-ui/toast`. */
  copyFailedMessage?: string;
  /** Called after the value is written to the clipboard. */
  onCopied?: () => void;
  /** Called when clipboard access is unavailable or rejected. */
  onCopyError?: (error: unknown) => void;
};

/**
 * Button that copies `value` to the system clipboard and reports success or
 * failure via optional toast messages, temporary label feedback, and callbacks.
 */
export function CopyButton({
  value,
  label,
  copiedLabel,
  copiedDurationMs = DEFAULT_COPIED_DURATION_MS,
  copiedMessage,
  copyFailedMessage,
  onCopied,
  onCopyError,
  variant = ButtonVariant.Secondary,
  size = ButtonSize.Small,
  type = "button",
  ...props
}: CopyButtonProps) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (timerRef.current !== undefined) {
        clearTimeout(timerRef.current);
      }
    };
  }, []);

  async function handleCopy() {
    try {
      if (
        typeof navigator === "undefined" ||
        navigator.clipboard === undefined
      ) {
        throw new Error("Clipboard API is unavailable");
      }
      await navigator.clipboard.writeText(value);
      if (copiedLabel !== undefined) {
        setCopied(true);
        if (timerRef.current !== undefined) {
          clearTimeout(timerRef.current);
        }
        timerRef.current = setTimeout(() => {
          setCopied(false);
          timerRef.current = undefined;
        }, copiedDurationMs);
      }
      if (copiedMessage !== undefined) {
        toast.success(copiedMessage);
      }
      onCopied?.();
    } catch (error) {
      if (copyFailedMessage !== undefined) {
        toast.error(copyFailedMessage);
      }
      onCopyError?.(error);
    }
  }

  return (
    <Button
      type={type}
      variant={variant}
      size={size}
      onClick={handleCopy}
      {...props}
    >
      {copied && copiedLabel !== undefined ? copiedLabel : label}
    </Button>
  );
}

/** Layout presentation of `CopyValue`. */
export enum CopyValueVariant {
  /** Compact inline code value paired with a small copy button. */
  Inline = "inline",
  /** Surface-framed command or snippet box with an end-aligned copy button. */
  Block = "block",
}

export interface CopyValueProps {
  /** Accessible name of the displayed value (`aria-label` on `<code>`). */
  label: string;
  /** The copyable string value. */
  value: string;
  /** Visible text on the copy button. */
  copyLabel: string;
  /** Accessible name of the copy button. Defaults to `${copyLabel} ${label}`. */
  copyAriaLabel?: string;
  /** Optional temporary label shown on the button after copying. */
  copiedLabel?: string;
  /** Optional success toast message. */
  copiedMessage?: string;
  /** Optional failure toast message. */
  copyFailedMessage?: string;
  /** Called after copying succeeds. */
  onCopied?: () => void;
  /** Called when copying fails. */
  onCopyError?: (error: unknown) => void;
  /** Presentation variant. Defaults to `CopyValueVariant.Inline`. */
  variant?: CopyValueVariant;
  /** Button size. Defaults to `ButtonSize.Small`. */
  size?: ButtonSize;
  className?: string;
}

/**
 * Displays a monospace value alongside a `CopyButton`. The code element stays
 * selectable if clipboard access is denied.
 */
export function CopyValue({
  label,
  value,
  copyLabel,
  copyAriaLabel,
  copiedLabel,
  copiedMessage,
  copyFailedMessage,
  onCopied,
  onCopyError,
  variant = CopyValueVariant.Inline,
  size = ButtonSize.Small,
  className,
}: CopyValueProps) {
  const Container = variant === CopyValueVariant.Block ? "div" : "span";
  return (
    <Container
      data-variant={variant}
      className={className ? `dui-copy-value ${className}` : "dui-copy-value"}
    >
      <code className="dui-copy-value-code" aria-label={label} dir="ltr">
        {value}
      </code>
      <CopyButton
        value={value}
        label={copyLabel}
        aria-label={copyAriaLabel ?? `${copyLabel} ${label}`}
        copiedLabel={copiedLabel}
        copiedMessage={copiedMessage}
        copyFailedMessage={copyFailedMessage}
        onCopied={onCopied}
        onCopyError={onCopyError}
        size={size}
      />
    </Container>
  );
}
