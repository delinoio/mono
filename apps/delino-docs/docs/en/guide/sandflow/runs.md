# Inspect and recover runs

Open **Runs**, select the run and expand the affected step in **Run timeline**. Compare attempts, times, devices, errors and results. Check related parallel steps and substeps. **Open conversation** opens the SandCrew session in the organization used for that attempt.

## Waiting for input or capacity

Check the next wake time for a timer or a pending poll. If work is queued, check [runner capacity](/guide/sandrun/queue). For an approval, review the prompt and approve or reject. For an event, select the exact waiting step and use **Send event** with valid JSON. A terminal run cannot accept more input.

## A step paused

1. Check the error and any captured output. A nonzero exit, timeout, missing output or output over 512 KiB can fail a command. An agent's output also has a 512 KiB limit. If the script cannot start, check SJE on the Linux image.
2. Verify whether an external action already happened. If it is safe to repeat, choose **Retry** on the paused step. Successful parallel steps do not repeat.
3. If the action succeeded, choose **Enter result** instead. Supply the verified result as JSON, up to 64 KiB. For example, a successful command can return `{"exitCode":0,"stdout":"Linux","stderr":""}`. An agent needs nonempty `text` and an empty `sessionId`. History retains the failure and marks the new attempt as manual.

You cannot enter a manager or script decision. If [replay](/guide/sandflow/typescript) fails because the code is not deterministic, correct the workflow and start a new run. Edits do not change a running definition. **Cancel run** stops future dispatch, not submitted work, and cannot undo external effects.

## Get help

If the problem continues, email [support@delino.io](mailto:support@delino.io). Include the workflow and run IDs, the failed step and the error message. Do not include credentials, secrets or private workflow inputs. See [Get help](/guide/getting-started#get-help) for general reporting guidance.
