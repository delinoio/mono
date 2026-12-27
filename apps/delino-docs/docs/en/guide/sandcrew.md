# SandCrew

SandCrew runs Claude Code or OpenAI Codex in a sandbox on one of your organization's devices. You send messages, review file changes and answer the agent in a browser or in [DeliDev](/guide/delidev). You do not need to keep the browser open.

## Try a session

1. Open [SandCrew](https://console.delino.io/products/sandcrew) for personal work. For a team, select the organization in [Delino Console](https://console.delino.io) first. If this is the first session, [prepare a runner and a vendor credential](/guide/sandcrew/setup).
2. Select **New session**, choose the agent and check the runner profile. Give the session a label that the team can see. Choose a model or mode if the agent offers a choice.
3. Leave **Session secrets** empty. For the first message, try “Create a file named greeting.txt containing Hello, then show me the change.” Start the session.
4. Wait for the runner to start. Review the tool calls and the file change in the chat. Ask for a revision or select **Stop** to interrupt a turn.

**New sessions auto-approve tool requests.** Use a disposable workspace. Code in it can read the vendor credential and any selected secrets. See [Credentials and secrets](/guide/sandcrew/secrets) before giving an agent access to another service.

The workspace starts empty. SandCrew does not check out a repository or open a pull request for you. Tell the agent what to check out and where to save work outside the sandbox before you end the session.

- [Manage sessions](/guide/sandcrew/sessions) to change permissions, resume work or reuse a transcript.
- [Troubleshoot a session](/guide/sandcrew/troubleshooting) if it cannot start or resume.
- [Use SandFlow](/guide/sandflow) to combine agent work with commands and decisions.
