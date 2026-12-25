# Runs and permissions

A run is one turn of an agent: one prompt, the events of the agent and one result. This page describes how runs behave in an application, in the terminal and in the protocol.

## Start a run

A run needs an agent, a prompt and a working directory. In React, use [`useRun`](/guide/byoa/react-hooks#use-run). In a terminal, use [`byoa run`](/guide/byoa/command-line#run-a-prompt).

- The agent must be installed, new enough and logged in.
- In an application, the working directory must be an absolute path in a directory that the [policy](/guide/byoa/tauri#set-the-policy) permits. `byoa` resolves symbolic links before it compares the paths. A link in a permitted directory does not permit its target.
- The prompt cannot be empty.
- The model is optional. Without it, the agent uses its default model. The names of the models come from the agent. An unknown name fails with `INVALID_REQUEST`.

An agent can work on several runs at the same time, for example in two windows or for two sessions.

## Permission requests

A run has one of two modes:

- **Ask** is the default. The agent asks before an action that needs permission, and it waits for the answer.
- **Automatic approval** lets the agent act without questions.

A permission request has these parts:

| Part      | Meaning                                                                    |
| --------- | -------------------------------------------------------------------------- |
| Tool call | The kind of the action, its title, the command, the paths and the changes. |
| Reason    | The reason that the agent gives. It can be empty.                          |
| Options   | The possible answers. Each option has an ID, a label and a kind.           |

The agent decides which options a request has. The kinds are:

| Kind            | Effect                                                                                                                                                                                           |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `ALLOW_ONCE`    | Permits only this action.                                                                                                                                                                        |
| `ALLOW_ALWAYS`  | Permits this action and similar ones later. The label describes the range. The agent decides how long it is valid and can store the rule. For Claude Code, it is valid only for the current run. |
| `REJECT_ONCE`   | Rejects this action. The agent can continue in another way, or end its turn.                                                                                                                     |
| `REJECT_ALWAYS` | Rejects this action and similar ones later.                                                                                                                                                      |

When you build your own interface:

- Show the command or the title, all paths, the changes and the reason. The user decides from this information.
- When `truncated` is true, tell the user that the action is longer than the shown part.
- Show the text as text and never as HTML.
- Do not select an option for the user, and do not move the focus to **Allow** when a request appears.
- Remove a request when it is closed. The agent can withdraw it, and a cancellation closes it. `RunView` and `useRun` do this for you.

There is no time limit for an answer. A request without an answer waits until the run ends.

A permission request is not a complete protection. [Each agent runs some actions without a request](/guide/byoa/agents#permissions).

## Automatic approval {#automatic-approval}

In an application, both parts must permit it:

1. The Rust code calls `allow_auto_approve()` on the policy.
2. The web content sets `autoApprove: true` for the run.

```tsx
import { type AgentId, useRun } from "@delino/byoa-react";

export function AutomaticRun({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const start = () =>
    run.start({
      agent,
      prompt: "Update the dependencies and run the tests",
      workingDirectory: directory,
      autoApprove: true,
    });
  return (
    <button type="button" onClick={start}>
      Run without questions
    </button>
  );
}
```

Without the first part, the run fails with `AUTO_APPROVE_NOT_ALLOWED`. In a terminal, use `byoa run --auto-approve`.

The mode is valid for one run. A later run in the same session asks again, unless you set the mode again.

**Warning:** An agent with automatic approval can run each command, change each file and use the network with the permissions of the user. Codex then also works without its sandbox. Offer this mode only when the user understands this.

## Cancel a run

Call `cancel()` of `useRun`, select **Stop** in `RunView`, or press Ctrl+C in the terminal.

- `byoa` tells the agent to stop its turn. If the agent does not stop in 10 seconds, `byoa` ends the process of the agent. Other active runs of the same agent in this connection then fail with `AGENT_FAILED`, because they share the process. Claude Code has one process for each run, so its other runs continue.
- All open permission requests of the run close.
- Changes that the agent already made stay in the files.
- You can continue the session with a new run.

A run is also cancelled when the component with `useRun` unmounts, when the window closes or loads another page, and when the application exits.

## Continue a session

Each run reports a session ID when the agent starts. To continue the conversation, start a new run with this ID.

- Use the same agent. A session belongs to one agent.
- Use the same working directory. Claude Code finds a session only in the directory in which it started.
- Set the model again when you do not want the default model. A run does not use the model or the permission mode of the earlier run.
- A session can have only one active run. A second one fails with `INVALID_REQUEST`.

The agent stores the session. BYOA stores nothing, so your application must keep the session IDs. You can also continue a session after a restart of the application. When the agent cannot find the session, the run fails with `NOT_FOUND`. Then start a new session.

## Results

| Result        | Meaning                                                                                  | Exit code of `byoa run` |
| ------------- | ---------------------------------------------------------------------------------------- | ----------------------- |
| Completed     | The agent finished its turn. It does not mean that the task was successful.              | 0                       |
| Refused       | The model refused the request.                                                           | 1                       |
| Limit reached | The agent stopped at its own limit of tokens or steps. Send another message to continue. | 1                       |
| Rejected      | The agent ended its turn because the user rejected an action.                            | 1                       |
| Cancelled     | The user stopped the run.                                                                | 130                     |
| Failed        | The run has an [error code](/guide/byoa/troubleshooting#error-codes).                    | 1                       |

The usage limit of a plan is not "limit reached". It is the error `USAGE_LIMIT_REACHED`, and only Codex and Claude Code report it.

BYOA never repeats a run that failed, because the agent could have changed files already. Let the user decide.

## Size limits

- `byoa` shortens the output and the changes of a tool call when the tool call is larger than 3 MiB. The field `truncated` is then true.
- A prompt and its request must fit in one message of 4 MiB.
- A session ID and a model name have at most 256 characters. They contain only letters, digits and `. _ : / @ + [ ] -`, and start with a letter or a digit.

## Next steps

- [Security and data](/guide/byoa/security) describes what an agent can access.
- [Protocol and transports](/guide/byoa/protocol) describes the messages of a run.
