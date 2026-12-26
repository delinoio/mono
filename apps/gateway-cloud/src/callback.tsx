// SPDX-License-Identifier: Apache-2.0
import { useHandleSignInCallback } from "@logto/react";
import { useEffect, useEffectEvent, useState } from "react";
import { SignIn, Status } from "./App.tsx";
import {
  logtoSignInSessionState,
  SignInSessionState,
  takeSignInDestination,
} from "./auth.tsx";
import { useI18n } from "./i18n.tsx";

interface Props {
  appId: string;
  /** Receives the page route that the user opened before sign-in. */
  onDone: (hash: string) => void;
}

/** Completes a pending redirect, or leaves a callback that has none. */
export function CallbackPage({ appId, onDone }: Props) {
  const { t } = useI18n();
  // Read the state before the SDK can complete and remove the session.
  const [state] = useState(() =>
    logtoSignInSessionState(appId, window.location),
  );
  switch (state) {
    // The SDK reads the session before its own error handler runs.
    case SignInSessionState.Invalid:
      return <SignIn notice={t("cloud.signInIncomplete")} />;
    case SignInSessionState.None:
      return <LeaveCallback onDone={onDone} />;
    case SignInSessionState.Pending:
      return <CompleteSignIn onDone={onDone} />;
  }
}

function LeaveCallback({ onDone }: Pick<Props, "onDone">) {
  const leave = useEffectEvent(() => {
    takeSignInDestination();
    onDone("");
  });
  useEffect(() => leave(), []);
  return null;
}

function CompleteSignIn({ onDone }: Pick<Props, "onDone">) {
  const { t } = useI18n();
  const { error } = useHandleSignInCallback(() =>
    onDone(takeSignInDestination()),
  );
  return error ? (
    <SignIn notice={t("cloud.signInIncomplete")} />
  ) : (
    <Status>{t("signIn.signingIn")}</Status>
  );
}
