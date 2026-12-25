# Prices and usage

OwnSand charges for four types of usage. This page gives the prices, the rules for counting, examples and the location of the monthly usage.

## Prices {#prices}

| Usage             | Price                    | What counts                                                                      |
| ----------------- | ------------------------ | -------------------------------------------------------------------------------- |
| Relay egress      | $0.09 per GiB            | Data that the Delino relay sends to your computer or to a device                 |
| Snapshot storage  | $0.03 per GiB each month | Exported snapshots, for the time that they are stored                            |
| Class A API calls | $4.50 per million calls  | Calls that start a command, read or write a file, or create or change a resource |
| Class B API calls | $0.36 per million calls  | Calls that only get or list resources, such as devices and sandboxes             |

One GiB is 1,073,741,824 bytes. One month of storage is 730 hours. Prices do not include tax.

These items have no charge:

- Devices, members and the running time of sandboxes
- Data that goes directly between your computer and a device
- Sandbox disks, and snapshots that stay on a device
- The connection between a device agent and OwnSand

There is no free tier or trial. SandRun does not charge you in this version, but its OwnSand API calls count as usage of the linked OwnSand organization. A Delino Gateway that you host has no charge from Delino.

The billing account also needs the [subscription of $10 per month](/guide/accounts-billing/credit), which adds up to $10 of credit for each payment.

## How usage is counted

### Relay egress

OwnSand connects your computer directly to the device when the network permits it. When this is not possible, the data goes through the relay. The relay counts the data that it sends:

- To your computer: command output and files that you read.
- To the device: files that you write.

The input of a command is not counted. A small part of the count is protocol data. If you select the relay yourself with `--transport relay` or `OWNSAND_TRANSPORT=relay`, all of this data counts.

### Snapshot storage

OwnSand measures the size of the exported snapshots once in each period of 5 minutes. When you delete an exported snapshot, the next period does not count it. The storage of a blocked or suspended organization still counts.

### API calls

The OwnSand console, the command-line tool, the SDKs and SandRun all make OwnSand API calls. Only successful calls count. A call that OwnSand rejects has no charge.

| Action                                                                                                                 | Calls                                                |
| ---------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| Create, delete, pause or resume a sandbox                                                                              | 1 Class A for each                                   |
| Create, delete or export a snapshot, create or delete a template                                                       | 1 Class A for each                                   |
| Enroll or remove a device, change its limits, create or revoke a token or an API key, invite a member or change a role | 1 Class A for each                                   |
| Get or list sandboxes, snapshots, devices, members or keys                                                             | 1 Class B for each page of results                   |
| Open a direct connection to a sandbox                                                                                  | 1 Class A and 1 Class B                              |
| Run commands or transfer files on an open direct connection                                                            | None                                                 |
| Run a command or read a file through the relay                                                                         | 1 Class A to authorize it and 1 Class A to start it  |
| Write a file through the relay                                                                                         | 1 Class A to authorize it and 1 Class A for each MiB |

- Each run of `ownsand sandbox exec`, `ownsand file read` or `ownsand file write` opens a new connection. A program that uses an SDK can use one connection for many commands.
- If a direct connection fails and the relay is used, the calls of the failed attempt also count.
- Long operations through the relay add Class A calls, because OwnSand opens a new stream about every 14 minutes.
- These calls have no charge: create an organization, list your organizations, accept an invitation, and read or change the billing link.

### Rounding

OwnSand counts bytes and calls exactly in periods of 5 minutes. For each period, it calculates the cost of each type of usage and rounds it up once to a whole $0.000001. In a month, this rounding adds less than $0.01 for each type of usage of an organization.

## Examples

### A small team with one exported snapshot

In a month of 30 days, an organization uses the relay for 25 GiB, stores a snapshot of 100 GiB for the full month, and makes 200,000 Class A calls and 1,000,000 Class B calls.

| Usage             | Calculation               | Cost      |
| ----------------- | ------------------------- | --------- |
| Relay egress      | 25 × $0.09                | $2.25     |
| Snapshot storage  | 100 × (720 ÷ 730) × $0.03 | $2.96     |
| Class A API calls | 0.2 × $4.50               | $0.90     |
| Class B API calls | 1 × $0.36                 | $0.36     |
| **Total**         |                           | **$6.47** |

The $10 of credit from the subscription payment covers this usage.

### A large file through the relay

You write a file of 10 GiB to a sandbox, and no direct connection is possible.

- Relay egress: 10 × $0.09 = $0.90
- Class A calls: about 10,241 calls, which cost about $0.05

If a direct connection is possible, the cost is less than $0.00001, because only the calls to open the connection count.

### A snapshot that you keep for 10 days

You export a snapshot of 100 GiB and delete it after 10 days: 100 × (240 ÷ 730) × $0.03 = $0.99.

## Read the usage of a month {#monthly-usage}

All members of the billing account can see the usage of all linked organizations:

1. In [Delino Accounts](https://accounts.delino.io), open the billing account, and then **Usage**.
2. Select the month with the arrows. **Current month** returns to this month. A month starts and ends at midnight UTC.

The table shows the service, the organization, the type of usage, the quantity and the cost, and the page shows the total of the month. Relay egress is in bytes, and snapshot storage is in byte-seconds. To convert byte-seconds to GiB-months, divide the number by 2,821,793,513,472,000.

**Ledger** on the same page shows each change of the balance, newest first: usage charges, payments, expired credit and refunds.

Owners and admins of an OwnSand organization can also see its usage of the current month:

- In the [OwnSand console](https://ownsand.delino.io), open **Settings**, and then **Billing & Usage**. This page shows GiB and GiB-months.
- The command `ownsand billing status` shows if the organization is allowed, blocked or suspended. With an API key, it does not show the balance and the usage.

The usage of about the last 10 minutes is not included yet. Amounts show 2 decimal places, and usage costs below $0.01 show up to 6. The balance itself always uses the exact amount.

The same types of usage have different names in the tools:

| Delino Accounts       | OwnSand console         | `ownsand billing status` |
| --------------------- | ----------------------- | ------------------------ |
| **Relay egress**      | **Relay egress**        | `relay egress`           |
| **Snapshot storage**  | **R2 snapshot storage** | `R2 storage`             |
| **Class A API calls** | **Class A RPCs**        | `Class A RPCs`           |
| **Class B API calls** | **Class B RPCs**        | `Class B RPCs`           |

## Reduce the cost

- Permit direct connections between your computers and the devices. The [OwnSand guide](/guide/ownsand) describes the network.
- Delete exported snapshots that you do not need. Snapshots that stay on a device have no charge.
- In a program, use one connection for many commands, and do not list resources in a fast loop.

## Next steps

- [Set up automatic top-up](/guide/accounts-billing/credit#automatic-top-up).
- [When credit ends](/guide/accounts-billing/non-payment).
