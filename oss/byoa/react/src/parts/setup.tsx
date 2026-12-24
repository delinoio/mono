// SPDX-License-Identifier: Apache-2.0
//
// Setup.*: the commands that the user runs in a terminal, and the state of the
// `byoa` command.
import { createContext, useContext } from "react";
import { AgentState, agentGuide } from "../agents.ts";
import { ConnectionStatus } from "../client.ts";
import { useAgents } from "../hooks.ts";
import { useByoa, useMessages } from "../provider.tsx";
import { useAgent } from "./agent.tsx";
import { type PartProps, renderPart } from "./element.tsx";
import { CopyButton } from "./login.tsx";

interface Guide {
  hint: string;
  command: string | undefined;
}

const GuideContext = createContext<Guide | undefined>(undefined);

/**
 * The next step in a terminal for the agent in the nearest `Agent.Root`:
 * install it, update it or log in with it. It is not rendered when the agent
 * needs no such step.
 */
export function InstallGuide(props: PartProps<"div">) {
  const agent = useAgent();
  const { messages, platform } = useByoa();
  const commands = agentGuide(agent.agent);
  let guide: Guide | undefined;
  switch (agent.state) {
    case AgentState.NotInstalled:
      guide = {
        hint: messages.installHint(agent.name),
        command: commands?.install[platform],
      };
      break;
    case AgentState.Incompatible:
      guide = {
        hint: messages.updateHint(agent.name),
        command: commands?.update,
      };
      break;
    case AgentState.LoggedOut:
      if (agent.loginMethods.length === 0) {
        guide = {
          hint: messages.ownLoginHint(agent.name),
          command: commands?.login,
        };
      }
      break;
  }
  if (!guide) return null;
  return (
    <GuideContext value={guide}>
      {renderPart("div", { "data-state": agent.state }, props)}
    </GuideContext>
  );
}

function useGuide(): Guide {
  const guide = useContext(GuideContext);
  if (!guide) throw new Error("Setup.InstallGuide is missing");
  return guide;
}

export function Hint(props: PartProps<"p">) {
  return renderPart("p", { children: useGuide().hint }, props);
}

/** The command of the guide. */
export function Command(props: PartProps<"code">) {
  const { command } = useGuide();
  if (!command) return null;
  // A user with a keyboard scrolls a long command.
  return renderPart("code", { children: command, tabIndex: 0 }, props);
}

export function CopyCommand(props: PartProps<"button">) {
  const { command } = useGuide();
  return command ? <CopyButton {...props} text={command} /> : null;
}

/** Reads the state again. */
export function Refresh(props: PartProps<"button">) {
  const { refresh, refreshing } = useAgents();
  const messages = useMessages();
  return renderPart(
    "button",
    {
      type: "button",
      children: messages.checkAgain,
      // The button keeps the focus while it works.
      "aria-disabled": refreshing || undefined,
      onClick: refresh,
      "data-state": refreshing ? "active" : "idle",
    },
    props,
  );
}

export interface CommandProblem {
  title: string;
  detail: string;
  /** The command that installs `byoa`, when the application gave one. */
  command: string | undefined;
}

/** Why the `byoa` command cannot be used, or undefined when it can. */
export function useCommandProblem(): CommandProblem | undefined {
  const { connection } = useAgents();
  const { messages, installCommand } = useByoa();
  switch (connection) {
    case ConnectionStatus.CommandNotFound:
      return {
        title: messages.commandMissingTitle,
        detail: messages.commandMissingDetail,
        command: installCommand,
      };
    case ConnectionStatus.Incompatible:
      return {
        title: messages.commandIncompatibleTitle,
        detail: messages.commandIncompatibleDetail,
        command: installCommand,
      };
    case ConnectionStatus.Failed:
      return {
        title: messages.connectionFailedTitle,
        detail: messages.connectionFailedDetail,
        command: undefined,
      };
    default:
      return undefined;
  }
}
