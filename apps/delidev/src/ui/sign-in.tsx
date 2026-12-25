// SPDX-License-Identifier: Apache-2.0
import { Button, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { errorText } from "../errors.ts";
import { useI18n } from "../i18n.ts";
import { call, ErrorCode, failedWith } from "../ipc.ts";
import type { SignIn } from "../types.ts";

/**
 * Starts a sign-in in the system browser and waits for its result.
 *
 * With a code, the user first reads the code here and compares it with the
 * page of the service, so the page opens only after another action.
 */
export function SignInButton<T>({
  service,
  children,
  variant = ButtonVariant.Primary,
  fullWidth = false,
  disabled,
  start,
  waitCommand = "sign_in_wait",
  onDone,
}: {
  /** The name of the service whose page opens. */
  service: string;
  children: ReactNode;
  variant?: ButtonVariant;
  fullWidth?: boolean;
  disabled?: boolean;
  /** Prepares the sign-in, or returns `null` when the form is not complete. */
  start: () => Promise<SignIn | null>;
  waitCommand?: "sign_in_wait" | "sync_sign_in_wait";
  onDone: (result: T) => void;
}) {
  const { t } = useI18n();
  const [signIn, setSignIn] = useState<SignIn | null>(null);
  const [waiting, setWaiting] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const current = useRef<string | null>(null);
  /** Only one command can wait for a sign-in. */
  const waiter = useRef(false);

  const end = () => {
    const id = current.current;
    waiter.current = false;
    current.current = null;
    setSignIn(null);
    setWaiting(false);
    if (id) {
      call("sign_in_cancel", { signInId: id }).catch(() => {
        // The sign-in ends by itself later.
      });
    }
  };
  const endRef = useRef(end);
  endRef.current = end;
  const left = useRef(false);
  // Leaving the screen ends the sign-in, also one that is not ready yet.
  useEffect(() => {
    left.current = false;
    return () => {
      left.current = true;
      endRef.current();
    };
  }, []);

  const open = async (id: string) => {
    setError(null);
    try {
      await call("sign_in_open", { signInId: id });
      if (waiter.current || current.current !== id) return;
      waiter.current = true;
      setWaiting(true);
      const result = await call<T>(waitCommand, {
        signInId: id,
        completedText: t("signIn.completed"),
      });
      if (current.current !== id) return;
      waiter.current = false;
      current.current = null;
      setSignIn(null);
      setWaiting(false);
      onDone(result);
    } catch (failure) {
      if (current.current !== id) return;
      // The user can open the page again only while the sign-in exists.
      if (!failedWith(failure, ErrorCode.BrowserUnavailable)) end();
      setError(failure);
    }
  };

  return (
    <div className="sign-in">
      <Button
        variant={variant}
        fullWidth={fullWidth}
        disabled={disabled}
        pendingAnnouncement={t("common.loading")}
        onClick={async () => {
          setError(null);
          try {
            const next = await start();
            if (!next) return;
            current.current = next.id;
            if (left.current) {
              end();
              return;
            }
            setSignIn(next);
            if (next.userCode === null) void open(next.id);
          } catch (failure) {
            setError(failure);
          }
        }}
      >
        {children}
      </Button>
      {error && !signIn ? (
        <p className="form-error" role="alert">
          {errorText(error, t, service)}
        </p>
      ) : null}
      <Dialog
        open={signIn !== null}
        onOpenChange={(next) => {
          if (!next) end();
        }}
      >
        <DialogContent>
          <DialogTitle>{t("signIn.title", { service })}</DialogTitle>
          <DialogDescription>
            {signIn?.userCode
              ? t("signIn.compareCode", { service })
              : t("signIn.continueInBrowser")}
          </DialogDescription>
          {signIn?.userCode ? (
            <p className="user-code" translate="no">
              {signIn.userCode}
            </p>
          ) : null}
          {error ? (
            <p className="form-error" role="alert">
              {errorText(error, t, service)}
            </p>
          ) : null}
          {waiting ? (
            <p className="muted" role="status">
              {t("signIn.waiting")}
            </p>
          ) : null}
          <DialogActions>
            <Button variant={ButtonVariant.Secondary} onClick={end}>
              {t("common.cancel")}
            </Button>
            <Button
              variant={waiting ? ButtonVariant.Secondary : undefined}
              onClick={() => {
                if (signIn) void open(signIn.id);
              }}
            >
              {waiting ? t("signIn.openAgain") : t("signIn.open")}
            </Button>
          </DialogActions>
        </DialogContent>
      </Dialog>
    </div>
  );
}
