// SPDX-License-Identifier: Apache-2.0
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { Button } from "./button.tsx";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "./dialog.tsx";
import { toast } from "./toast.tsx";

export interface SecretDialogProps {
  /** Dialog heading. */
  title: string;
  /** Explanation shown above the secret box. */
  description: ReactNode;
  /** Label and accessible name for the secret value. */
  label: string;
  /** Secret value to display. When `undefined`, the dialog is closed. */
  secret: string | undefined;
  /** Optional guidance shown below the secret box. */
  hint?: ReactNode;
  /** Label for the close button. */
  doneLabel: string;
  /** Label for the copy button. */
  copyLabel: string;
  /** Toast message announced when copying succeeds. */
  copiedMessage: string;
  /** Toast message announced when copying fails. */
  copyFailedMessage: string;
  /** Pending announcement for the copy button while the clipboard promise settles. */
  pendingAnnouncement?: string;
  /** Called when the dialog closes. */
  onClose: () => void;
  /** Called once the dialog open/close transition completes. */
  onOpenChangeComplete?: (open: boolean) => void;
  /** Optional additional class name applied to the secret `<code>` element. */
  valueClassName?: string;
}

/**
 * Modal dialog that reveals a newly created secret once with a primary copy
 * action. The copy button receives initial focus (`data-autofocus`) while the
 * close button remains first in DOM and visual order.
 */
export function SecretDialog({
  title,
  description,
  label,
  secret,
  hint,
  doneLabel,
  copyLabel,
  copiedMessage,
  copyFailedMessage,
  pendingAnnouncement,
  onClose,
  onOpenChangeComplete,
  valueClassName,
}: SecretDialogProps) {
  const value =
    secret !== undefined && secret.trim() !== "" ? secret : undefined;
  // Identifies the shown secret so that a clipboard operation that settles
  // after the dialog closed or after another secret replaced it shows no
  // feedback over the current secret.
  const copyResult = useRef(0);
  useLayoutEffect(() => {
    return () => {
      copyResult.current += 1;
    };
  }, [secret]);

  async function copy() {
    if (value === undefined) return;
    const result = copyResult.current;
    try {
      if (
        typeof navigator === "undefined" ||
        navigator.clipboard === undefined
      ) {
        throw new Error("Clipboard API is unavailable");
      }
      await navigator.clipboard.writeText(value);
      if (result !== copyResult.current) return;
      toast.success(copiedMessage);
    } catch {
      if (result !== copyResult.current) return;
      toast.error(copyFailedMessage);
    }
  }

  return (
    <Dialog
      open={secret !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
        {value !== undefined ? (
          <>
            <div className="dui-secret">
              <span className="dui-secret-label">{label}</span>
              <code
                className={
                  valueClassName
                    ? `dui-secret-value ${valueClassName}`
                    : "dui-secret-value"
                }
                aria-label={label}
                dir="ltr"
              >
                {value}
              </code>
            </div>
            {hint ? <p className="dui-secret-hint">{hint}</p> : null}
          </>
        ) : null}
        <DialogActions>
          <DialogClose>{doneLabel}</DialogClose>
          <Button
            pendingAnnouncement={pendingAnnouncement}
            onClick={copy}
            disabled={value === undefined}
            data-autofocus={value !== undefined ? "" : undefined}
          >
            {copyLabel}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}
