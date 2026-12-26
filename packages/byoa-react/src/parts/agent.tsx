// SPDX-License-Identifier: Apache-2.0
//
// Agent.*: the list of agents and one agent.
import { createContext, useContext, useId, useMemo } from "react";
import { AgentState, type AgentView } from "../agents.ts";
import { useMessages } from "../provider.tsx";
import { type PartProps, renderPart } from "./element.tsx";

const AgentContext = createContext<AgentView | undefined>(undefined);

/** The agent of the nearest `Agent.Root`. */
export function useAgent(): AgentView {
  const agent = useContext(AgentContext);
  if (!agent) throw new Error("Agent.Root is missing");
  return agent;
}

interface Selection {
  name: string;
  value: number | undefined;
  onValueChange: ((agent: AgentView["agent"]) => void) | undefined;
}

const SelectionContext = createContext<Selection | undefined>(undefined);

export interface AgentListProps extends PartProps<"div"> {
  /** The selected agent. */
  value?: AgentView["agent"];
  onValueChange?: (agent: AgentView["agent"]) => void;
}

/** Groups the radio buttons of the agents. Give it an accessible name. */
export function List({ value, onValueChange, ...props }: AgentListProps) {
  const name = useId();
  const selection = useMemo(
    () => ({ name, value, onValueChange }),
    [name, value, onValueChange],
  );
  return (
    <SelectionContext value={selection}>
      {renderPart("div", { role: "radiogroup" }, props)}
    </SelectionContext>
  );
}

export interface AgentRootProps extends PartProps<"div"> {
  agent: AgentView;
}

/** One agent. `data-state` has its `AgentState`. */
export function Root({ agent, ...props }: AgentRootProps) {
  const selection = useContext(SelectionContext);
  const selected = selection?.value === agent.agent;
  return (
    <AgentContext value={agent}>
      {renderPart(
        "div",
        {
          "data-state": agent.state,
          "data-selected": selected ? "" : undefined,
        },
        props,
      )}
    </AgentContext>
  );
}

/** Selects the agent. Only a ready agent can be selected. */
export function Radio(props: PartProps<"input">) {
  const agent = useAgent();
  const selection = useContext(SelectionContext);
  const ready = agent.state === AgentState.Ready;
  return renderPart(
    "input",
    {
      type: "radio",
      name: selection?.name,
      value: agent.agent,
      "aria-label": agent.name,
      // A login that ended keeps the selection of the application, but the
      // agent cannot run.
      checked: ready && selection?.value === agent.agent,
      disabled: !ready,
      onChange: () => selection?.onValueChange?.(agent.agent),
      "data-state": agent.state,
    },
    props,
  );
}

export function Name(props: PartProps<"span">) {
  const agent = useAgent();
  return renderPart(
    "span",
    { children: agent.name, "data-state": agent.state },
    props,
  );
}

/** Explains the state, for example the account or the missing login. */
export function Status(props: PartProps<"span">) {
  const agent = useAgent();
  const messages = useMessages();
  return renderPart(
    "span",
    {
      children: messages.agentStatus(agent),
      "aria-live": "polite",
      "data-state": agent.state,
    },
    props,
  );
}
