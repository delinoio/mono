# Runs and permissions

A run is one turn of an agent: one prompt, the agent's events and one result. This page describes how runs behave in an application, in the terminal and in the protocol.

## Start a run

A run needs an agent, a prompt and a working directory. In React, use [`useRun`](/guide/byoa/react-hooks#use-run). In a terminal, use [`byoa run`](/guide/byoa/command-line#run-a-prompt).

- The agent must be installed, new enough and logged in.
- In an application, the working directory must be an absolute path in a directory that the [policy](/guide/byoa/tauri#set-the-policy) allows. `byoa` resolves symbolic links before it compares the paths, so a link in a permitted directory does not make its target permitted. On Windows, `byoa` 0.3.0 and later also resolve junctions.
- The prompt cannot be empty.
- The model is optional. Without it, the agent uses its default model. The model names come from the agent. An unknown name fails with `INVALID_REQUEST`.

An agent can work on several runs at the same time, for example in two windows or for two sessions.

## Permission requests

A run has one of two modes:

- **Ask** is the default. The agent asks before an action that needs permission, and it waits for the answer.
- **Automatic approval** lets the agent act without asking.

A permission request has these parts:

| Part      | Meaning                                                                                                                        |
| --------- | ------------------------------------------------------------------------------------------------------------------------------ |
| Tool call | The action's kind and title, the command, the paths and the changes. For a command, it can also include the working directory. |
| Reason    | The reason that the agent gives. It can be empty.                                                                              |
| Options   | The possible answers. Each option has an ID, a label and a kind.                                                               |

The agent decides which options a request has. The kinds are:

| Kind            | Effect                                                                                                                                                                                              |
| --------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ALLOW_ONCE`    | Allows only this action.                                                                                                                                                                            |
| `ALLOW_ALWAYS`  | Allows this action and similar ones later. The label describes the scope. The agent decides how long the approval lasts and can store the rule. For Claude Code, it lasts only for the current run. |
| `REJECT_ONCE`   | Rejects this action. The agent can continue in another way, or end its turn.                                                                                                                        |
| `REJECT_ALWAYS` | Rejects this action and similar ones later.                                                                                                                                                         |

When you build your own interface:

- Show the command or the title, all paths, the changes and the reason. The user bases the decision on this information.
- For execute calls, show the reported working directory and warn when it is outside the run directory. Remove control and direction-changing characters from the path before rendering it.
- When `truncated` is true, tell the user that the action is longer than the part shown.
- Show the text as text and never as HTML.
- Do not select an option for the user, and do not move the focus to **Allow** when a request appears.
- Remove a request when it is closed. The agent can withdraw it, and a cancellation closes it. `RunView` and `useRun` do this for you.

There is no time limit for an answer. An unanswered request waits until the run ends.

Permission requests are not complete protection. [Each agent runs some actions without a request](/guide/byoa/agents#permissions).

BYOA offers permanent Codex command prefix approvals only when the host enables them. A permanent rule applies to all Codex sessions and projects, including commands with extra arguments. Codex saves the rule when the user selects the option. The label shows the full command prefix. BYOA omits the option if the label exceeds 1024 bytes. Session-only approvals can still appear, and existing Codex rules still apply.

## Automatic approval {#automatic-approval}

In an application, both parts must allow it:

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

The mode applies to one run. A later run in the same session asks again, unless you set the mode again.

**Warning:** An agent with automatic approval can run any command, change any file and use the network with the user's permissions. Codex then also works without its sandbox. Offer this mode only if the user understands this.

## Cancel a run

Call `cancel()` of `useRun`, select **Stop** in `RunView`, or press Ctrl+C in the terminal.

- `byoa` tells the agent to stop its turn. If the agent does not stop within 10 seconds, `byoa` ends the agent's process. Other active runs of the same agent in this connection then fail with `AGENT_FAILED`, because they share the process. Claude Code has one process for each run, so its other runs continue.
- All open permission requests of the run close.
- Changes that the agent has already made stay in the files.
- You can continue the session with a new run.

A run is also cancelled when the component with `useRun` unmounts, when the window closes or loads another page, and when the application exits.

## Continue a session

Each run reports a session ID when the agent starts. To continue the conversation, start a new run with this ID.

- Use the same agent. A session belongs to one agent.
- Use the same working directory. Claude Code finds a session only in the directory where it started.
- Set the model again if you do not want the default model. A run does not use the model or the permission mode of the earlier run.
- A session can have only one active run. A second one fails with `INVALID_REQUEST`.

The agent stores the session. BYOA stores nothing, so your application must keep the session IDs. You can also continue a session after the application restarts. If the agent cannot find the session, the run fails with `NOT_FOUND`. In that case, start a new session.

## Results

| Result        | Meaning                                                                             | Exit code of `byoa run` |
| ------------- | ----------------------------------------------------------------------------------- | ----------------------- |
| Completed     | The agent finished its turn. This does not mean that the task succeeded.            | 0                       |
| Refused       | The model refused the request.                                                      | 1                       |
| Limit reached | The agent stopped at its own token or step limit. Send another message to continue. | 1                       |
| Rejected      | The agent ended its turn because the user rejected an action.                       | 1                       |
| Cancelled     | The user stopped the run.                                                           | 130                     |
| Failed        | The run has an [error code](/guide/byoa/troubleshooting#error-codes).               | 1                       |

Reaching a plan's usage limit does not give the result "limit reached". It is the error `USAGE_LIMIT_REACHED`, and only Codex and Claude Code report it.

BYOA never repeats a failed run, because the agent could already have changed files. Let the user decide.

## Size limits

- `byoa` shortens the output and the changes of a tool call when the tool call is larger than 3 MiB, and sets the field `truncated` to true.
- A prompt and its request must fit in one message of 4 MiB.
- A session ID is at most 1024 characters long, and a model name at most 256. They contain only letters, digits and `. _ : / @ + [ ] -`, and start with a letter or a digit.

## Next steps

- [Security and data](/guide/byoa/security) describes what an agent can access.
- [Protocol and transports](/guide/byoa/protocol) describes the messages of a run.
