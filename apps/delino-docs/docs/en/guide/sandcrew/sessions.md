# Manage sessions

Open **Sessions** → **My sessions** and select a label. **All sessions** also shows other members' labels, owners, vendors, states and times. Only you can read your transcript and control your session, even if another member is an admin.

## Supervise a turn

In the chat options, change **Permissions** from **Auto-approve** to **Ask before tools run** to review subsequent requests. Check the proposed action and choose one of the responses the agent offers. The transcript records automatic approvals too. A prompt is not a security boundary: the sandbox limits what the code can reach.

Use the agent's model and mode controls when available. A read-only session has a fixed policy and no permission or mode choices. **Stop** interrupts the turn, not the session. It does not undo completed changes.

For browser notifications, turn them on in **Settings** and grant the browser permission. This choice applies to your account across organizations in that browser. Repeat it in each browser you use.

## Resume a paused session

After the [pause delay](/guide/sandcrew/setup), a session waiting for your next message or a permission decision pauses. It still uses disk. A device that saves memory state to disk releases CPU and memory capacity. Other devices keep the paused machine in memory.

Send a message or answer the pending request. If the session is still pausing, SandCrew saves the input and requests a resume after the pause. **Resume queued** means the original device must have free capacity. There is no need to send the message again.

## Keep work or start over

A session has no fixed maximum lifetime, but paused sessions can expire. Save files outside the sandbox before the deletion time. When retention expires, SandCrew removes the sandbox and ends the session.

An ended session keeps its transcript. Select **Start new session from transcript** and describe what to do next. The new workspace contains `.sandcrew/previous-session.md` with messages, plans, tool titles, changes and permission records, not the original files or raw tool output. Check out the saved work again.

**Delete session** permanently removes the session and its transcript. Do not use it to pause work.
