# Queue and runners

SandRun has one queue for each organization. GitHub jobs, agent sessions and dev sessions wait in it together. This page explains the order of the queue, the states of the work and the reasons for its end.

## Where to see the work

| Page in the console | Content                                                                                                                    |
| ------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| **Overview**        | The waiting requests in queue order, the runners by state, and the resources of each device. It updates by itself.         |
| **Requests**        | All requests, with filters for the kind, the runner profile and the state. Select **Show ended requests** for the history. |
| **Runners**         | All runners with their device. Select **Show ended runners** for the history.                                              |
| **Dev sessions**    | The dev sessions of all members                                                                                            |

SandRun keeps ended requests and runners for at least 30 days.

## The order of the queue

1. SandRun starts the request with the highest priority first. With the same priority, the oldest request is first. The priority comes from the runner profile.
2. If a warm runner of the profile is ready, the request gets it.
3. If not, SandRun asks OwnSand for a new sandbox. OwnSand selects a device that supports the guest system and has enough free vCPUs, memory and disk.
4. If no device has enough free resources, the request waits. SandRun deletes a warm runner of another profile, if there is one, to free capacity.
5. SandRun continues with the next request. A small request can start before a large one that does not fit.

SandRun never stops running work for another request. It tries again when a runner ends, and at least every 15 seconds.

A large request can wait for a long time while small requests use the free capacity. Give it a higher priority, or reserve a device for it with limits in OwnSand.

## States of a request

| State        | Meaning                                                                                                  |
| ------------ | -------------------------------------------------------------------------------------------------------- |
| **Queued**   | The request waits for a runner. A GitHub job stays in this state until GitHub gives the job to a runner. |
| **Starting** | An agent session or a dev session has a sandbox, and SandRun prepares it.                                |
| **Running**  | The job or session runs.                                                                                 |
| **Ended**    | The work ended. SandRun does not show if a GitHub job was successful.                                    |
| **Canceled** | The request ended before it started, because of a user, the source of the work or a removed setting.     |
| **Expired**  | The request waited longer than its maximum queue wait.                                                   |
| **Failed**   | The runner could not start, or it was lost.                                                              |

## End reasons of a request

| End reason                     | Cause                                                                                                                | What you can do                                                                                          |
| ------------------------------ | -------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| **Completed**                  | The job or session ended in the usual way.                                                                           | —                                                                                                        |
| **Canceled by source**         | GitHub or the vendor canceled the work before it started.                                                            | —                                                                                                        |
| **Canceled by user**           | An owner, an admin or the owner of the dev session canceled it.                                                      | —                                                                                                        |
| **Maximum queue wait reached** | No device had free capacity in time.                                                                                 | Increase the maximum queue wait or the priority, or add capacity.                                        |
| **No eligible device**         | No device can run the profile, also when it is idle.                                                                 | Compare the guest system, the image and the resources of the profile with your devices and their limits. |
| **Runner start failed**        | Three attempts to start a runner failed.                                                                             | Test the image. See [Runner images](/guide/sandrun/images).                                              |
| **Runner lost**                | The sandbox ended, or the agent program stopped with an error. This includes agent sessions that reach a time limit. | Examine the **End reason** of the runner. Increase the maximum TTL if the reason is a time limit.        |
| **Profile deleted**            | Somebody deleted the runner profile.                                                                                 | Create the profile again, and start the work again.                                                      |
| **Integration removed**        | Somebody removed the OwnSand link or the GitHub installation, or GitHub suspended the app.                           | Connect it again, and start the work again.                                                              |
| **Session deleted**            | Somebody deleted the dev session or its runner.                                                                      | —                                                                                                        |
| **Session TTL ended**          | The dev session reached its idle or maximum TTL.                                                                     | Increase the time limits of the profile.                                                                 |
| **Member removed**             | The owner of the dev session left the organization.                                                                  | —                                                                                                        |

When the start of a runner fails, SandRun deletes the sandbox and puts the request back into the queue at its old position. After the third failed attempt, the request ends.

## States of a runner

| State                | Meaning                                                                                        |
| -------------------- | ---------------------------------------------------------------------------------------------- |
| **Creating**         | OwnSand creates the sandbox. SandRun waits at most 30 minutes.                                 |
| **Preparing**        | SandRun installs the runner program, or creates the workspace of a dev session.                |
| **Warm**             | The runner is ready and has no work.                                                           |
| **Waiting for work** | The runner program is connected and waits for its job or session.                              |
| **Busy**             | The runner serves a request.                                                                   |
| **Deleting**         | SandRun deletes the sandbox. If the device is offline, SandRun continues when it is available. |
| **Deleted**          | The sandbox is deleted.                                                                        |
| **Failed**           | The start failed, or the sandbox ended without a request from SandRun.                         |

End reasons of a runner:

| End reason          | Cause                                                                                                                                                                                                             |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Work done**       | The job or session ended.                                                                                                                                                                                         |
| **Surplus**         | The pool had more waiting runners than waiting jobs, for example after you canceled a workflow.                                                                                                                   |
| **Warm reclaimed**  | SandRun needed the capacity of a warm runner.                                                                                                                                                                     |
| **Deleted by user** | An owner or admin deleted the runner, or a user deleted the dev session.                                                                                                                                          |
| **Start failed**    | The sandbox or the runner program could not start.                                                                                                                                                                |
| **Sandbox ended**   | OwnSand ended the sandbox. The text in parentheses is the reason in OwnSand: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (the device no longer has the sandbox) or `CREATE_FAILED`. |
| **Clean up**        | SandRun removed the runner because its profile, integration, link or request no longer exists.                                                                                                                    |

## Cancel a request

Owners and admins can cancel a request that is **Queued**. Open **Requests**, select **Cancel** in the row of the request, and confirm with **Cancel request**.

- **GitHub job:** The job stays queued in GitHub until GitHub ends it after 24 hours. Cancel the workflow in GitHub too.
- **Agent session:** SandRun gives the session back to the vendor and does not take the same request again.
- **Dev session:** The session ends. Its owner can also delete it with `sandrun session delete`.

You cannot cancel a request that already started. Cancel the job in GitHub, stop the session at the vendor, delete the dev session, or delete the runner.

## Delete a runner

Owners and admins can delete a runner on the **Runners** page. The work in it stops immediately, and all its files are lost. Use this when a job does not react. For warm runners, SandRun creates a new one.

## Device pool

**Device pool** on the **Overview** page shows the used and the permitted vCPUs, memory and disk of each device, and the number of SandRun runners by state. The used resources include all sandboxes of the OwnSand organization. If the vCPU limit is larger than the number of vCPUs, the device uses overcommit. You change the limits in the [OwnSand console](https://ownsand.delino.io).

## Next steps

- [Runner profiles](/guide/sandrun/profiles)
- [Troubleshooting](/guide/sandrun/troubleshooting)
