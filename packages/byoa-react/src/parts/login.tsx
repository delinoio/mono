// SPDX-License-Identifier: Apache-2.0
//
// Login.*: the login and the logout of the agent in the nearest `Agent.Root`.
import type { LoginMethod } from "@delino/byoa-protocol/v1/agent_pb";
import { type LoginResult, useLogin } from "../hooks.ts";
import { useByoa, useMessages } from "../provider.tsx";
import { useAgent } from "./agent.tsx";
import { type PartProps, renderPart, useCopy } from "./element.tsx";

export enum LoginStep {
  /** The agent did not report a step yet. */
  Starting = "starting",
  Browser = "browser",
  DeviceCode = "device-code",
}

function stepOf(attempt: LoginResult["attempt"]): LoginStep | undefined {
  if (!attempt) return undefined;
  switch (attempt.progress?.case) {
    case "browser":
      return LoginStep.Browser;
    case "deviceCode":
      return LoginStep.DeviceCode;
    default:
      return LoginStep.Starting;
  }
}

function useStep() {
  const login = useLogin(useAgent().agent);
  return { login, step: stepOf(login.attempt) };
}

export interface LoginTriggerProps extends PartProps<"button"> {
  /** The default is the first method of the agent. */
  method?: LoginMethod;
}

/** Starts the login. It is not rendered when BYOA cannot start one. */
export function Trigger({ method, ...props }: LoginTriggerProps) {
  const agent = useAgent();
  const { login, step } = useStep();
  const messages = useMessages();
  const selected = method ?? agent.loginMethods[0];
  if (selected === undefined || !agent.loginMethods.includes(selected)) {
    return null;
  }
  return renderPart(
    "button",
    {
      type: "button",
      children: messages.logIn,
      disabled: step !== undefined,
      onClick: () => login.logIn(selected),
      "data-state": agent.state,
    },
    props,
  );
}

/** Stops the active login. */
export function Cancel(props: PartProps<"button">) {
  const { login, step } = useStep();
  const messages = useMessages();
  if (!step) return null;
  return renderPart(
    "button",
    {
      type: "button",
      children: messages.cancel,
      onClick: login.cancel,
      "data-state": step,
    },
    props,
  );
}

/** Tells the user what to do now. */
export function Hint(props: PartProps<"p">) {
  const { login, step } = useStep();
  const messages = useMessages();
  if (!step) return null;
  let text = messages.loginStarting;
  const progress = login.attempt?.progress;
  if (progress?.case === "deviceCode") text = messages.loginCodeHint;
  if (progress?.case === "browser") {
    text = progress.value.openedByAgent
      ? messages.loginBrowserOpenedHint
      : messages.loginBrowserHint;
  }
  return renderPart("p", { children: text, "data-state": step }, props);
}

/** The one-time code. It is rendered only in a login with a code. */
export function DeviceCode(props: PartProps<"output">) {
  const { login, step } = useStep();
  const progress = login.attempt?.progress;
  if (progress?.case !== "deviceCode") return null;
  return renderPart(
    "output",
    { children: progress.value.userCode, "data-state": step },
    props,
  );
}

/** Opens the login page of the vendor. */
export function OpenPage(props: PartProps<"button">) {
  const { login, step } = useStep();
  const { openUrl, messages } = useByoa();
  const progress = login.attempt?.progress;
  let url: string | undefined;
  if (progress?.case === "browser") url = progress.value.url;
  if (progress?.case === "deviceCode") url = progress.value.verificationUrl;
  if (!url) return null;
  return renderPart(
    "button",
    {
      type: "button",
      children: messages.openLoginPage,
      onClick: () => openUrl(url),
      "data-state": step,
    },
    props,
  );
}

export function CopyCode(props: PartProps<"button">) {
  const { login } = useStep();
  const progress = login.attempt?.progress;
  if (progress?.case !== "deviceCode") return null;
  return <CopyButton {...props} text={progress.value.userCode} code />;
}

/** The error of the last login or logout. */
export function LoginError(props: PartProps<"p">) {
  const agent = useAgent();
  const { login } = useStep();
  const messages = useMessages();
  return login.error
    ? renderPart(
        "p",
        {
          role: "alert",
          children: messages.loginError(login.error, agent.name),
        },
        props,
      )
    : null;
}

/**
 * Logs the agent out for all programs. Show `Login.LogoutHint` before the user
 * can press it.
 */
export function Logout(props: PartProps<"button">) {
  const agent = useAgent();
  const { login } = useStep();
  const messages = useMessages();
  if (!agent.canLogOut) return null;
  return renderPart(
    "button",
    {
      type: "button",
      children: login.loggingOut ? messages.loggingOut : messages.logOut,
      disabled: login.loggingOut,
      onClick: login.logOut,
      "data-state": login.loggingOut ? "active" : "idle",
    },
    props,
  );
}

export function LogoutHint(props: PartProps<"p">) {
  const agent = useAgent();
  const messages = useMessages();
  return renderPart("p", { children: messages.logOutHint(agent.name) }, props);
}

export interface CopyButtonProps extends PartProps<"button"> {
  text: string;
  code?: boolean;
}

/** Copies a text to the clipboard. */
export function CopyButton({ text, code, ...props }: CopyButtonProps) {
  const messages = useMessages();
  const { copied, copy } = useCopy(text);
  const label = code ? messages.copyCode : messages.copy;
  return renderPart(
    "button",
    {
      type: "button",
      // The changed label reports the result to a screen reader.
      children: (
        <span aria-live="polite">{copied ? messages.copied : label}</span>
      ),
      onClick: copy,
      "data-state": copied ? "copied" : "idle",
    },
    props,
  );
}
