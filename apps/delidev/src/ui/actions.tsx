// SPDX-License-Identifier: Apache-2.0
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { toast } from "delino-ui/toast";
import { type ReactNode, useState } from "react";
import { errorText } from "../errors.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call, ErrorCode, failedWith } from "../ipc.ts";

export interface Confirmation {
  title: string;
  description: ReactNode;
  confirmLabel: string;
  danger?: boolean;
  /** The service or connection that a failure names. */
  service: string;
  onConfirm: () => Promise<unknown>;
  /**
   * Reads the current state after a failure that does not say whether the
   * service made the change. It runs when the user closes the dialog.
   */
  onUncertain?: () => unknown;
}

/** Failures that do not say whether the service made the change. */
export function isUncertain(error: unknown): boolean {
  return failedWith(
    error,
    ErrorCode.TimedOut,
    ErrorCode.Unreachable,
    ErrorCode.ResponseTooLarge,
    ErrorCode.UnreadableResponse,
  );
}

/**
 * Asks before a change. The dialog stays open while the change runs and when
 * it fails.
 */
export function ConfirmDialog({
  open,
  onClose,
  title,
  description,
  confirmLabel,
  danger = false,
  service,
  onConfirm,
  onUncertain,
}: Confirmation & { open: boolean; onClose: () => void }) {
  const { t } = useI18n();
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const close = (failure: unknown = null) => {
    setError(null);
    onClose();
    if (isUncertain(failure)) onUncertain?.();
  };
  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !pending) close(error);
      }}
    >
      <AlertDialogContent>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription render={<div />}>
          {description}
        </AlertDialogDescription>
        {error ? (
          <p className="form-error" role="alert">
            {errorText(error, t, service)}{" "}
            {isUncertain(error) ? t("confirm.uncertain") : null}
          </p>
        ) : null}
        <AlertDialogActions>
          <AlertDialogClose disabled={pending}>
            {t("common.cancel")}
          </AlertDialogClose>
          <Button
            variant={danger ? ButtonVariant.Danger : ButtonVariant.Primary}
            pendingAnnouncement={t("common.loading")}
            onClick={async () => {
              setError(null);
              setPending(true);
              try {
                await onConfirm();
                close();
              } catch (failure) {
                setError(failure);
              } finally {
                setPending(false);
              }
            }}
          >
            {confirmLabel}
          </Button>
        </AlertDialogActions>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** A button that asks before it changes something. */
export function ConfirmButton({
  label,
  variant = ButtonVariant.Secondary,
  size,
  disabled,
  ...confirmation
}: Confirmation & {
  label: string;
  variant?: ButtonVariant;
  size?: ButtonSize;
  disabled?: boolean;
}) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button
        variant={variant}
        size={size}
        disabled={disabled}
        onClick={() => setOpen(true)}
      >
        {label}
      </Button>
      <ConfirmDialog
        {...confirmation}
        open={open}
        onClose={() => setOpen(false)}
      />
    </>
  );
}

/** Opens a web page in the system browser. */
export function OpenLink({
  url,
  children,
  className = "text-link",
}: {
  url: string | null | undefined;
  children: ReactNode;
  className?: string;
}) {
  const { t } = useI18n();
  if (!url) return null;
  return (
    <button
      type="button"
      className={className}
      onClick={() => {
        call("link_open", { url }).catch((error: unknown) => {
          toast.error(errorText(error, t, ""));
        });
      }}
    >
      {children}
    </button>
  );
}

/** Switches between the views of a screen. */
export function Segments<V extends string>({
  label,
  value,
  options,
  onSelect,
}: {
  label: string;
  value: V;
  options: readonly (readonly [value: V, text: MessageKey])[];
  onSelect: (value: V) => void;
}) {
  const { t } = useI18n();
  return (
    <SegmentedControl
      className="segments"
      aria-label={label}
      value={value}
      onValueChange={(next) => {
        const option = options.find(([candidate]) => candidate === next);
        if (option) onSelect(option[0]);
      }}
    >
      {options.map(([option, text]) => (
        <SegmentedControlItem key={option} value={option}>
          {t(text)}
        </SegmentedControlItem>
      ))}
    </SegmentedControl>
  );
}
