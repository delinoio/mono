# Repository Issue Tracker Contract

## Scope

This contract defines where repository work is tracked and how pull requests reference tracked work. It applies to every project and domain in the repository.

## Tracker ownership

- File each task that would otherwise go into repository documentation in [Linear PLAN](https://linear.app/delinoio/team/PLAN). This includes outstanding checks, decisions and follow-ups. Reuse an existing issue for the same work. This rule takes precedence over the general routing rules below, including for automated documentation updates.
- Repository documentation describes behavior, constraints, acceptance criteria and repeatable procedures. Keep pending work, task lists and progress reports out of it. When moving work to Linear, preserve its scope, evidence and completion criteria in the issue.
- The Mono team at <https://linear.app/delinoio/team/ENG> is the primary issue tracker. Track other development work there, including bugs, features, tasks, chores, investigations and follow-ups from reviews, QA and static analysis.
- Automated processes must file issues in <https://linear.app/delinoio/team/AI> instead of <https://linear.app/delinoio/team/ENG>. Automated processes include scheduled tasks, automations, CI jobs, bots and agent workflows that create issues without a human directing each issue.
- GitHub Issues are disabled in this repository. Direct customer support and user issue reports to <support@delino.io>. Do not create GitHub issues for development work.
- Linear issue identifiers use the form `PLAN-<number>` for <https://linear.app/delinoio/team/PLAN>, `ENG-<number>` for <https://linear.app/delinoio/team/ENG> and `AI-<number>` for <https://linear.app/delinoio/team/AI>.

## Linear issue style

These rules apply to issues in <https://linear.app/delinoio/team/PLAN>, <https://linear.app/delinoio/team/ENG> and <https://linear.app/delinoio/team/AI>.

- Write Linear issue titles and explanatory body text in English. Preserve exact code, commands, paths, diagnostic messages, search queries, direct quotations and localized UI strings when their original text is required. Explain non-English evidence in English. Translate existing non-English issue prose without changing requirements, evidence, references, attachments or issue state.
- Use issue titles in the format `<domain>: <description>`. `<domain>` uses stable lowercase identifiers from project and domain contracts, such as `tooling` or `docs`. `<description>` is concise and specific, and starts with a lowercase verb phrase when possible.
- Do not use bracket-style project prefixes such as `[project]`.
- Use these Markdown sections in this order: `## Summary`, `## Evidence`, `## Current Gap`, `## Proposed Scope`, `## Acceptance Criteria`, `## Test Scenarios`, `## Out of Scope`. Append `## Additional Notes` only when needed.
- When existing issue prose is not in English, translate it without changing requirements, evidence, references, attachments or issue state.

## Pull request references

Linear's GitHub integration links a pull request to a Linear issue when a magic word and the issue identifier appear in the pull request title or description. Magic words in pull request comments do not create links. See [Linear's GitHub integration documentation](https://linear.app/docs/github).

- For each fully resolved Linear issue, add a standalone `Closes <identifier>` line, such as `Closes ENG-<number>` or `Closes AI-<number>`, to the pull request description. Linear moves the issue to the team's merge status when the pull request merges.
- For each partially addressed or related Linear issue, add a standalone `Refs <identifier>` line, such as `Refs ENG-<number>`, `Refs AI-<number>` or `Refs PLAN-<number>`, instead. A `Refs` line links the issue without moving it to the merge status.
- Do not use both `Closes` and `Refs` for the same issue.
- Branch names may include the Linear issue identifier.

## Traceability

The documentation rule against issue and pull request identifiers in instruction files and documentation also applies to Linear identifiers. Record traceability, implementation status and validation results in pull requests, Linear issues and CI records. A validation record includes the source revision, the commands, the results and the checks that were not performed, and distinguishes fixtures, builds and packaging from actual native, account or platform acceptance. It excludes secrets, user state and raw native content. Preserve existing validation records. `scripts/ci/repository-rules.mjs` rejects issue and pull request references in `AGENTS.md`, `docs/` and repository-owned skills. It also flags unchecked task list items and explicit TODO or FIXME markers in documentation outside code blocks.
