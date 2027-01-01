# SandFlow

SandFlow runs a sequence of commands, agent conversations and decisions. Use a goal when you want an agent to choose the next step. Use TypeScript when you need a specific order or a decision rule you can inspect.

## Run a first workflow

1. Open [SandFlow](https://console.delino.io/products/sandflow) for personal work or select the team in [Delino Console](https://console.delino.io). Ask the owner for product access. SandFlow starts runs only when the organization is linked to a billing account that has an active subscription and credit, so [set up billing](/guide/accounts-billing#set-up-billing) first. Each successful command, agent, follow-up turn, sandbox provision, sandbox exec or snapshot step costs 1 credit, and archived run storage costs 30 credits per GiB per 730 hours. Use a [Linux dev session profile](/guide/sandrun/profiles) with capacity in OwnSand. For agent work, [allow the profile and connect a vendor](/guide/sandcrew/setup).
2. Select **New**. Name the workflow, select goal mode and choose the profile and agent. Enter “Report the operating system of the runner” as the goal and “Use only uname -s” as the constraint.
3. Leave unattended delegation off and both triggers empty. Select **Save**. Enter `{}` as the JSON input and select **Start run**.
4. Open the run, check the proposed work and approve only the expected command. Inspect the output in the timeline. Rejecting a proposal skips that batch and sends the decision back to the manager.

The workflow, memory and history are private to you in the selected organization, even from product administrators. Work uses your permissions and the organization's devices. Closing the tab does not stop a run.

- [Write a TypeScript workflow](/guide/sandflow/typescript) with explicit decisions and parallel steps.
- [Configure triggers and memory](/guide/sandflow/triggers) for recurring work.
- [Inspect and recover runs](/guide/sandflow/runs) without repeating a completed action.
