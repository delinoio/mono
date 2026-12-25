// SPDX-License-Identifier: Apache-2.0
import { useHandleSignInCallback } from "@logto/react";
import { useEffect, useEffectEvent, useState } from "react";
import { SignIn, Status } from "./App.tsx";
import {
  logtoSignInSessionState,
  SignInSessionState,
  takeSignInDestination,
} from "./auth.tsx";

interface Props {
  appId: string;
  /** Receives the page route that the user opened before sign-in. */
  onDone: (hash: string) => void;
}

const FAILED = "Could not complete sign-in. Try again.";

/** Completes a pending redirect, or leaves a callback that has none. */
export function CallbackPage({ appId, onDone }: Props) {
  // Read the state before the SDK can complete and remove the session.
  const [state] = useState(() =>
    logtoSignInSessionState(appId, window.location),
  );
  switch (state) {
    // The SDK reads the session before its own error handler runs.
    case SignInSessionState.Invalid:
      return <SignIn notice={FAILED} />;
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
  const { error } = useHandleSignInCallback(() =>
    onDone(takeSignInDestination()),
  );
  return error ? <SignIn notice={FAILED} /> : <Status>Signing in…</Status>;
}
