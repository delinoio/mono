# Queue and runners

SandRun has one queue for each organization. GitHub jobs, agent sessions and dev sessions all wait in it together. This page explains the order of the queue, the states of requests and runners, and the reasons why they end.

## Where to see the work

| Page in the console | Content                                                                                                                      |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| **Overview**        | The waiting requests in queue order, the runners by state, and the resources of each device. The page updates automatically. |
| **Requests**        | All requests, with filters for the kind, the runner profile and the state. Select **Show ended requests** for the history.   |
| **Runners**         | All runners with their device. Select **Show ended runners** for the history.                                                |
| **Dev sessions**    | The dev sessions of all members                                                                                              |

SandRun keeps ended requests and runners for at least 30 days.

## The order of the queue

1. SandRun starts the request with the highest priority first. Among requests with the same priority, the oldest goes first. The priority comes from the runner profile.
2. If the profile has a warm runner ready, the request gets it.
3. If not, SandRun asks OwnSand for a new sandbox. OwnSand selects a device that supports the guest system and has enough free vCPUs, memory and disk.
4. If no device has enough free resources, the request waits. SandRun deletes a warm runner of another profile, if there is one, to free capacity.
5. SandRun then continues with the next request, so a small request can start before a large one that does not fit.

SandRun never stops running work for another request. It tries waiting requests again whenever a runner ends, and at least every 15 seconds.

A large request can wait for a long time while small requests use the free capacity. To avoid this, give it a higher priority, or use limits in OwnSand to reserve a device for it.

## States of a request

| State                 | Meaning                                                                                                                                                 |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Queued**            | The request is waiting for a runner. A GitHub job stays in this state until GitHub gives the job to a runner.                                           |
| **Starting**          | An agent session or a dev session has a sandbox, and SandRun is preparing it.                                                                           |
| **Running**           | The job or session is running.                                                                                                                          |
| **Pausing**           | SandRun is pausing a dev session.                                                                                                                       |
| **Paused**            | The owner paused the dev session. It is not in the queue.                                                                                               |
| **Waiting to resume** | The owner resumed the dev session, and it is waiting in the queue for the device that holds its sandbox.                                                |
| **Resuming**          | The dev session is continuing.                                                                                                                          |
| **Ended**             | The work ended. SandRun does not show whether a GitHub job succeeded.                                                                                   |
| **Canceled**          | The request ended before it started, because of a user, the source of the work or a removed setting.                                                    |
| **Expired**           | The request waited longer than its maximum queue wait. A resumed dev session does not expire. When its maximum queue wait ends, it is **Paused** again. |
| **Failed**            | The runner could not start, or it was lost.                                                                                                             |

## End reasons of a request

| End reason                     | Cause                                                                                                                | What you can do                                                                                          |
| ------------------------------ | -------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| **Completed**                  | The job or session ended normally.                                                                                   | —                                                                                                        |
| **Canceled by source**         | GitHub or the vendor canceled the work before it started.                                                            | —                                                                                                        |
| **Canceled by user**           | An owner, an admin or the owner of the dev session canceled it.                                                      | —                                                                                                        |
| **Maximum queue wait reached** | No device had free capacity in time.                                                                                 | Increase the maximum queue wait or the priority, or add capacity.                                        |
| **No eligible device**         | No device can run the profile, even when it is idle.                                                                 | Compare the guest system, the image and the resources of the profile with your devices and their limits. |
| **Runner start failed**        | Three attempts to start a runner failed.                                                                             | Test the image. See [Runner images](/guide/sandrun/images).                                              |
| **Runner lost**                | The sandbox ended, or the agent program stopped with an error. This includes agent sessions that reach a time limit. | Check the **End reason** of the runner. If it is a time limit, increase the maximum TTL.                 |
| **Profile deleted**            | Someone deleted the runner profile.                                                                                  | Create the profile again, and restart the work.                                                          |
| **Integration removed**        | Someone removed the OwnSand link or the GitHub installation, or GitHub suspended the app.                            | Connect it again, and restart the work.                                                                  |
| **Session deleted**            | Someone deleted the dev session or its runner.                                                                       | —                                                                                                        |
| **Session TTL ended**          | The dev session reached its idle or maximum TTL.                                                                     | Increase the time limits of the profile.                                                                 |
| **Restore failed**             | OwnSand could not restore the paused dev session.                                                                    | Create a new session.                                                                                    |
| **Member removed**             | The owner of the dev session left the organization.                                                                  | —                                                                                                        |

When a runner fails to start, SandRun deletes the sandbox and puts the request back in the queue at its old position. After the third failed attempt, the request ends.

## States of a runner

| State                | Meaning                                                                                                  |
| -------------------- | -------------------------------------------------------------------------------------------------------- |
| **Creating**         | OwnSand is creating the sandbox. SandRun waits at most 30 minutes.                                       |
| **Preparing**        | SandRun is installing the runner program or creating the workspace of a dev session.                     |
| **Warm**             | The runner is ready and has no work.                                                                     |
| **Waiting for work** | The runner program is connected and waits for its job or session.                                        |
| **Busy**             | The runner is serving a request.                                                                         |
| **Deleting**         | SandRun is deleting the sandbox. If the device is offline, SandRun continues when it is available again. |
| **Deleted**          | The sandbox has been deleted.                                                                            |
| **Failed**           | The start failed, or the sandbox ended without a request from SandRun.                                   |

End reasons of a runner:

| End reason          | Cause                                                                                                                                                                                                                            |
| ------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Work done**       | The job or session ended.                                                                                                                                                                                                        |
| **Surplus**         | The pool had more waiting runners than waiting jobs, for example after you canceled a workflow.                                                                                                                                  |
| **Warm reclaimed**  | SandRun needed the capacity of a warm runner.                                                                                                                                                                                    |
| **Deleted by user** | An owner or admin deleted the runner, or a user deleted the dev session.                                                                                                                                                         |
| **Start failed**    | The sandbox or the runner program could not start.                                                                                                                                                                               |
| **Sandbox ended**   | OwnSand ended the sandbox. The text in parentheses is the OwnSand reason: `IDLE_TTL_EXPIRED`, `MAX_TTL_EXPIRED`, `DEVICE_REMOVED`, `LOST_ON_DEVICE` (the device no longer has the sandbox), `CREATE_FAILED` or `RESTORE_FAILED`. |
| **Clean up**        | SandRun removed the runner because its profile, integration, link or request no longer exists.                                                                                                                                   |

## Cancel a request

Owners and admins can cancel a request that is **Queued**. Open **Requests**, select **Cancel** in the row of the request, and confirm with **Cancel request**.

- **GitHub job:** The job stays queued in GitHub until GitHub ends it after 24 hours. Cancel the workflow in GitHub too.
- **Agent session:** SandRun returns the session to the vendor and does not take the same request again.
- **Dev session:** The session ends. Its owner can also delete it with `sandrun session delete`.

You cannot cancel a request that has already started. Instead, cancel the job in GitHub, stop the session with the vendor, delete the dev session, or delete the runner.

## Delete a runner

Owners and admins can delete a runner on the **Runners** page. The work in it stops immediately, and all its files are lost. Use this when a job stops responding. If you delete a warm runner, SandRun creates a new one.

## Device pool

**Device pool** on the **Overview** page shows how many vCPUs and how much memory and disk each device uses and is allowed to use, and the number of SandRun runners by state. The used resources include all sandboxes in the OwnSand organization. If the vCPU limit is larger than the number of vCPUs, the device uses overcommit. Change the limits in the [OwnSand console](https://ownsand.delino.io).

## Next steps

- [Runner profiles](/guide/sandrun/profiles)
- [Troubleshooting](/guide/sandrun/troubleshooting)
