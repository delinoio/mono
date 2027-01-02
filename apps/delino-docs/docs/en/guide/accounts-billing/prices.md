# Prices and usage

OwnSand charges for four types of usage. This page lists the prices, explains how usage is counted, gives examples and shows where to find your monthly usage.

## Prices {#prices}

Usage draws from your prepaid balance. 1 USD buys 1,000 credits before tax.

| Usage             | Price                           | What counts                                                                      |
| ----------------- | ------------------------------- | -------------------------------------------------------------------------------- |
| Relay egress      | 90 credits per GiB              | Data that the Delino relay sends to your computer or to a device                 |
| Snapshot storage  | 30 credits per GiB each month   | Exported snapshots, with a 24-hour minimum per export                            |
| Class A API calls | 4,500 credits per million calls | Calls that start a command, read or write a file, or create or change a resource |
| Class B API calls | 360 credits per million calls   | Calls that only get or list resources, such as devices and sandboxes             |

One GiB is 1,073,741,824 bytes. One month of storage is 730 hours. Prices do not include tax.

These items are free of charge:

- Devices, members and sandbox running time
- Data sent directly between your computer and a device
- Sandbox disks, and snapshots that stay on a device
- The connection between a device agent and OwnSand

### Shared organization services

- SandRun charges 5 credits when a CI job starts on a SandRun runner, even if the job fails. Queued jobs and idle runners cost no job credits. OwnSand usage still counts separately.
- SandFlow charges 1 credit for each successful command, agent, follow-up message, sandbox provision, sandbox exec (including nonzero exit codes) or snapshot step. Waiting, approvals, file reads and writes, pause, resume and release operations, failed attempts and replay are free.
- Gateway Cloud charges 0.1 credit per successful model request, or 1,000 credits for 10,000 requests. A fallback counts only once. Mock requests and batch status checks are free. You pay model providers separately. Delino does not charge for a gateway you host.
- SandFlow charges 30 credits per GiB per 730 hours for run histories stored in R2. After SandFlow verifies the archive of a successful or cancelled run, it measures the stored size every 5 minutes. Histories still in the database and SandCrew chat transcripts have no storage charge.

There is no free tier or trial.

The billing account also needs the [subscription](/guide/accounts-billing/credit), which costs $10 per month and adds up to 10,000 credits with each payment.

## How usage is counted

### Relay egress

OwnSand connects your computer directly to the device when the network allows it. Otherwise, the data goes through the relay, which counts the data that it sends:

- To your computer: command output and files that you read.
- To the device: files that you write.

Command input is not counted. A small part of the count is protocol data. If you select the relay yourself with `--transport relay` or `OWNSAND_TRANSPORT=relay`, all of this data counts.

### Snapshot storage

When an export completes, OwnSand charges for the first 24 hours of storage, starting with the 5-minute period of the export. Deleting the snapshot early does not reduce this charge. For example, a 100 GiB export costs about 99 credits even if you delete it after an hour. After the first 24 hours, OwnSand measures the stored size every 5 minutes until deletion. Storage still counts while an organization is blocked or suspended.

### API calls

The OwnSand console, the command-line tool, the SDKs and SandRun all make OwnSand API calls. Only successful calls count. You do not pay for calls that OwnSand rejects.

| Action                                                                                                                                                | Calls                                                |
| ----------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| Create, delete, pause or resume a sandbox                                                                                                             | 1 Class A for each                                   |
| Create, update or delete a warm pool                                                                                                                  | 1 Class A for each                                   |
| Create, delete or export a snapshot, create or delete a template                                                                                      | 1 Class A for each                                   |
| Enroll or remove a device, approve browser enrollment, change device limits, create or revoke a token or an API key, invite a member or change a role | 1 Class A for each                                   |
| Get or list sandboxes, warm pools, snapshots, devices, browser enrollment sessions, members or keys                                                   | 1 Class B for each call or page of results           |
| Open a direct connection to a sandbox                                                                                                                 | 1 Class A and 1 Class B                              |
| Run commands or transfer files on an open direct connection                                                                                           | None                                                 |
| Run a command or read a file through the relay                                                                                                        | 1 Class A to authorize it and 1 Class A to start it  |
| Write a file through the relay                                                                                                                        | 1 Class A to authorize it and 1 Class A for each MiB |

- Each run of `delino ownsand sandbox exec`, `delino ownsand file read` or `delino ownsand file write` opens a new connection. A program that uses an SDK can use one connection for many commands.
- If a direct connection fails and the relay is used, the calls from the failed attempt also count.
- Long operations through the relay add Class A calls, because OwnSand opens a new stream about every 14 minutes.
- These calls are free: creating an organization, listing your organizations, accepting an invitation, and reading or changing the billing link.

### Rounding

OwnSand counts bytes and calls exactly in 5-minute periods. For each period, it calculates the cost of each type of usage and rounds it up once to the next multiple of 0.001 credit. Over a month, this rounding adds less than 10 credits for each type of usage in an organization.

## Examples

### A small team with one exported snapshot

The example costs are rounded to whole credits. In a 30-day month, an organization uses the relay for 25 GiB, stores a 100 GiB snapshot for the full month, and makes 200,000 Class A calls and 1,000,000 Class B calls.

| Usage             | Calculation (credits)  | Cost (credits) |
| ----------------- | ---------------------- | -------------- |
| Relay egress      | 25 × 90                | 2,250          |
| Snapshot storage  | 100 × (720 ÷ 730) × 30 | 2,959          |
| Class A API calls | 0.2 × 4,500            | 900            |
| Class B API calls | 1 × 360                | 360            |
| **Total**         |                        | **6,469**      |

The 10,000 credits from the subscription payment cover this usage.

### A large file through the relay

You write a 10 GiB file to a sandbox, and no direct connection is possible.

- Relay egress: 10 × 90 = 900 credits
- Class A calls: about 10,241 calls, which cost about 46 credits

If a direct connection is possible, the cost is less than 0.01 credit, because only the calls that open the connection count.

### A snapshot that you keep for 10 days

You export a 100 GiB snapshot and delete it after 10 days: 100 × (240 ÷ 730) × 30 ≈ 986 credits.

## Check the monthly usage {#monthly-usage}

All members of the billing account can see the usage of all linked organizations:

1. In [Delino Accounts](https://accounts.delino.io), open the billing account, and then **Usage**.
2. Select the month with the arrows. **Current month** returns to this month. A month starts and ends at midnight UTC.

The table shows the service, organization, type of usage, quantity and cost, and the page shows the total for the month. Relay egress is in bytes, and snapshot storage is in byte-seconds. To convert byte-seconds to GiB-months, divide the number by 2,821,793,513,472,000.

**Ledger** on the same page shows every balance change, newest first: usage charges, payments, expired credit and refunds.

Owners and admins of an OwnSand organization can also see its usage for the current month:

- In the [OwnSand console](https://console.delino.io/products/ownsand), open **Settings**, then **Billing & Usage**. This page shows GiB and GiB-months.
- The command `delino ownsand billing status` shows whether the organization is allowed, blocked or suspended. With an API key, it does not show the balance or the usage.

Usage from about the last 10 minutes is not included yet. Balances and costs show the exact number of credits with up to three decimal places.

The same types of usage have different names in the tools:

| Delino Accounts       | OwnSand console         | `delino ownsand billing status` |
| --------------------- | ----------------------- | ------------------------------- |
| **Relay egress**      | **Relay egress**        | `relay egress`                  |
| **Snapshot storage**  | **R2 snapshot storage** | `R2 storage`                    |
| **Class A API calls** | **Class A RPCs**        | `Class A RPCs`                  |
| **Class B API calls** | **Class B RPCs**        | `Class B RPCs`                  |

## Reduce the cost

- Allow direct connections between your computers and the devices. The [OwnSand guide](/guide/ownsand) describes the network.
- Delete exported snapshots that you do not need. Snapshots that stay on a device are free.
- In a program, use one connection for many commands, and do not list resources in a fast loop.

## Next steps

- [Set up automatic top-up](/guide/accounts-billing/credit#automatic-top-up).
- [When credit ends](/guide/accounts-billing/non-payment).
