// SPDX-License-Identifier: Apache-2.0
//
// Text of one job of a GitHub Actions workflow, for the fixtures that check
// `.github/workflows/deploy.yml`.

// Returns the job `name`, from its header line to the next job or top-level
// key, or undefined when the workflow has no such job. A standalone comment is
// legal YAML at any indentation, so it never ends the job. `workflow` must use
// LF line endings.
export function workflowJob(workflow, name) {
  return workflow.match(
    new RegExp(`^ {2}${name}:\\n(?:(?: {4}.*| *#.*)?\\n)*`, "m"),
  )?.[0];
}
