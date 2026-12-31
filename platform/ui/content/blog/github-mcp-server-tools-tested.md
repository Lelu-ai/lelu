---
title: "We tested GitHub's 47 default MCP tools, and our own policy let one commit to main"
description: "19 of the 47 tools GitHub's MCP server gives an AI agent by default can change things. We ran all of them through Lelu's starter policy, and it missed one that matters."
date: 2026-12-31
updated: 2026-12-31
author: Abenezer Getachew
---

> **Update:** we fixed this in `lelu-mcp` 0.1.24. The starter policy now holds `create_or_update_file` until a person approves it. Lelu never changes a policy file you already have, so if yours is from an older version, [add the rules yourself](#the-fix-is-five-short-rules). The rest of this post describes version 0.1.23, the one we tested.

Connect GitHub's MCP server to an AI agent and, with a token that allows it, the agent can merge pull requests, push commits and delete files. Most people know that. What's harder to see is which tools do what, and which ones your safety rules really cover.

So we took every tool that server offers by default and ran it through [Lelu](/), the open-source tool we build to check what agents do. Our own starter policy blocked or held most of the risky ones, but it let an agent commit straight to `main` without asking anyone.

## What an agent gets by default

We used the tool list from GitHub MCP server v2.4.2, released on December 22, 2026. If you don't change any settings, an agent gets 47 tools:

- **28 only read:** files, commits, issues, pull requests, search.
- **19 can change something:** from adding a comment to deleting a repository.

An MCP server can mark a tool as destructive, so that the agent's app knows to be careful. Of those 19 tools:

- **2 are marked destructive:** `delete_file` and `delete_repository`.
- **1 is marked as not destructive:** `update_issue_status`.
- **16 have no mark at all,** including `merge_pull_request`, `push_files` and `create_or_update_file`.

The MCP specification says a missing mark should be read as "may be destructive". That's a safe default, but it puts a comment on an issue and a merge into `main` in the same group. The marks alone can't tell you which calls deserve a person's attention.

## What our starter policy did

Lelu sits between the agent and the server, and checks each call against a policy. It can let the call run, block it, or hold it until a person approves. We made one call to each of the 47 tools with our `coding-agent` starter policy, which decides mostly by tool name.

For the 19 tools that can change something:

| Result | Tools |
|---|---|
| **Ran without asking (4)** | `create_branch`, `create_pull_request`, `create_repository`, `create_or_update_file` |
| **Waited for a person (2)** | `merge_pull_request`, `push_files` |
| **Blocked (13)** | both delete tools, `fork_repository`, and every tool that edits issues, comments, reviews or existing pull requests |

Thirteen blocked and two held looks good, until you read the first row again.

`create_or_update_file` writes a file to whichever branch the agent names, as a commit. If the agent names `main`, and no branch protection stops it, the change is on `main`. There is no pull request and no review.

Our policy allowed it because of its name. The policy has a rule that says tools starting with `create_` are fine, since creating a branch or a draft is usually harmless. It holds anything with `push` in its name. `push_files` and `create_or_update_file` both put commits on a branch, but only one of them says so in its name.

## It was too strict in places, too

The same problem works in the other direction:

- `issue_read` and `pull_request_read` were blocked. They only read, but our policy expected names like `read_issue`.
- `list_releases` and two other tools that only look up releases were held for approval, because the policy watches for the word `release`.

A policy that gets in the way for no reason is a safety problem as well. People switch it off.

## The fix is five short rules

Name the tools you trust, and hold the rest of the group:

```yaml
  - id: allow-issue-read
    match: "issue_read"
    decision: allow
  - id: allow-pull-request-read
    match: "pull_request_read"
    decision: allow
  - id: allow-create-branch
    match: "create_branch"
    decision: allow
  - id: allow-create-pull-request
    match: "create_pull_request"
    decision: allow
  - id: review-create
    match: "create_*"
    decision: human_review
```

We ran all 47 tools again with these rules in place:

| Tools that can change something | Before | After |
|---|---|---|
| Ran without asking | 4 | 2 |
| Waited for a person | 2 | 4 |
| Blocked | 13 | 13 |

The two that still run are `create_branch` and `create_pull_request`, which leave `main` alone. The agent can now read issues and pull requests, too. The three release lookups are still held, and one small read tool, `ui_get`, is still blocked.

Since `lelu-mcp` 0.1.24, the starter policy works this way without any changes: it lets a few everyday `create_` tools run by name and holds the rest. It no longer holds the release lookups either. If your policy file is from an older version, add the five rules above. Our guide shows [how to add human approval to the GitHub MCP server](/docs/guides/github-mcp-approval), step by step.

## What to take from this, even if you never use Lelu

1. **List the tools before you write rules.** Look at what the server really offers, not what you think it offers.
2. **Don't trust a name.** Read what the tool does. Two tools with very different names can do the same thing.
3. **Allow by name, hold by group.** When the server adds a tool, it should land in the careful group.
4. **Protect the branch as well.** A GitHub ruleset on `main` still works when an agent goes around the MCP server and runs `git push` itself. Lelu's proxy can't see that.
5. **Limit the token.** What the token can't do, the agent can't do with it.

## How we tested

We ran `lelu-mcp` 0.1.23 with engine 0.4.17 in front of a local stand-in server that offers GitHub's 47 published tool definitions and records which calls reach it. We didn't run this against real repositories, so the results show what Lelu lets through, not what GitHub does next. GitHub also says its hosted server has some tools that aren't in the public list, so yours may show more.

Lelu is open source, and the starter policy is [on GitHub](https://github.com/Lelu-ai/lelu/blob/main/sdk/mcp/testdata/starter-policy.coding-agent.yaml). If you find another gap in it, please [open an issue](https://github.com/Lelu-ai/lelu/issues).
