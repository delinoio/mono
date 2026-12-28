// SPDX-License-Identifier: Apache-2.0
import { type ReactNode, useId, useState } from "react";
import { AgentState, type AgentView } from "./agents.ts";
import { useAgents, useLogin } from "./hooks.ts";
import * as Agent from "./parts/agent.tsx";
import { useFocusFallback } from "./parts/element.tsx";
import * as Login from "./parts/login.tsx";
import * as Setup from "./parts/setup.tsx";
import { useMessages } from "./provider.tsx";

export interface AgentSetupProps {
  /** The selected agent. Without it, the component keeps the selection. */
  value?: AgentView["agent"];
  defaultValue?: AgentView["agent"];
  onValueChange?: (agent: AgentView["agent"]) => void;
  className?: string;
}

/**
 * The list of all agents. The user can select a ready agent. Each other agent
 * shows its next step in its row. It needs `styles.css`.
 */
export function AgentSetup({
  value,
  defaultValue,
  onValueChange,
  className,
}: AgentSetupProps) {
  const messages = useMessages();
  const { agents, error } = useAgents();
  const problem = Setup.useCommandProblem();
  const [own, setOwn] = useState(defaultValue);
  const title = useId();

  if (problem) {
    return (
      <section className={join("byoa byoa-problem", className)}>
        <h2 className="byoa-title">{problem.title}</h2>
        <p className="byoa-hint">{problem.detail}</p>
        {problem.command && <CommandLine command={problem.command} />}
        <Setup.Refresh className="byoa-button" data-variant="primary" />
      </section>
    );
  }
  return (
    <section className={join("byoa byoa-setup", className)}>
      <header className="byoa-header">
        <h2 className="byoa-title" id={title}>
          {messages.setupTitle}
        </h2>
        <Setup.Refresh className="byoa-button" data-variant="quiet" />
      </header>
      {!agents && (
        <p className="byoa-empty" role="status">
          {messages.loading}
        </p>
      )}
      {agents?.length === 0 && (
        <p className="byoa-empty">{messages.noAgents}</p>
      )}
      {agents && error && (
        <p className="byoa-error byoa-empty" role="alert">
          {messages.connectionFailedDetail}
        </p>
      )}
      {agents && agents.length > 0 && (
        <Agent.List
          aria-labelledby={title}
          value={value ?? own}
          onValueChange={(agent) => {
            setOwn(agent);
            onValueChange?.(agent);
          }}
        >
          {agents.map((agent) => (
            <AgentRow key={agent.agent} agent={agent} />
          ))}
        </Agent.List>
      )}
    </section>
  );
}

function CommandLine({ command }: { command: string }) {
  return (
    <div className="byoa-command">
      <code tabIndex={0}>{command}</code>
      <Login.CopyButton className="byoa-button" text={command} />
    </div>
  );
}

function AgentRow({ agent }: { agent: AgentView }) {
  const messages = useMessages();
  const { attempt, loggingOut } = useLogin(agent.agent);
  const [opened, setOpened] = useState<AgentState>();
  const details = useId();
  const focus = useFocusFallback<HTMLDivElement>();
  const open = opened === agent.state;
  // Forget the opening on a state change so returning to that state stays closed.
  if (opened !== undefined && !open) setOpened(undefined);
  const toggle = () => setOpened(open ? undefined : agent.state);

  let label: string | undefined;
  switch (agent.state) {
    case AgentState.NotInstalled:
      label = messages.setUp;
      break;
    case AgentState.Incompatible:
      label = messages.update;
      break;
    case AgentState.LoggedOut:
      if (agent.loginMethods.length === 0) label = messages.showLogin;
      break;
    case AgentState.Ready:
      // The details have their own button to keep the login.
      if (agent.canLogOut && !open) label = messages.logOut;
      break;
  }

  let content: ReactNode;
  if (attempt) {
    content = (
      <>
        <Login.DeviceCode className="byoa-code" />
        <Login.Hint className="byoa-hint" />
        <div className="byoa-actions">
          <Login.OpenPage className="byoa-button" data-variant="primary" />
          <Login.CopyCode className="byoa-button" />
        </div>
      </>
    );
  } else if (open && agent.state === AgentState.Ready) {
    content = (
      <>
        <Login.LogoutHint className="byoa-hint" />
        <div className="byoa-actions">
          {!loggingOut && (
            <button className="byoa-button" type="button" onClick={toggle}>
              {messages.keepLoggedIn}
            </button>
          )}
          <Login.Logout className="byoa-button" data-variant="danger" />
        </div>
      </>
    );
  } else if (open) {
    content = (
      <Setup.InstallGuide>
        <Setup.Hint className="byoa-hint" />
        <div className="byoa-command">
          <Setup.Command />
          <Setup.CopyCommand className="byoa-button" />
        </div>
        <Setup.Refresh className="byoa-button" data-variant="primary" />
      </Setup.InstallGuide>
    );
  }

  return (
    <Agent.Root agent={agent} className="byoa-agent" {...focus}>
      <div className="byoa-agent-row">
        <label className="byoa-agent-label">
          <Agent.Radio className="byoa-radio" />
          <span className="byoa-agent-text">
            <Agent.Name className="byoa-name" />
            <Agent.Status className="byoa-status" />
          </span>
        </label>
        <Login.Cancel
          className="byoa-button"
          data-variant="quiet"
          aria-label={`${messages.cancel}, ${agent.name}`}
        />
        {agent.state === AgentState.LoggedOut && (
          <Login.Trigger
            className="byoa-button"
            aria-label={`${messages.logIn}, ${agent.name}`}
          />
        )}
        {label && (
          <button
            className="byoa-button"
            type="button"
            data-variant={
              agent.state === AgentState.Ready ? "quiet" : undefined
            }
            aria-expanded={open}
            aria-controls={open ? details : undefined}
            aria-label={`${open ? messages.close : label}, ${agent.name}`}
            onClick={toggle}
          >
            {open ? messages.close : label}
          </button>
        )}
      </div>
      <Login.LoginError className="byoa-error byoa-details" />
      {content && (
        <div className="byoa-details" id={details}>
          {content}
        </div>
      )}
    </Agent.Root>
  );
}

export function join(...names: (string | undefined)[]): string {
  return names.filter(Boolean).join(" ");
}
