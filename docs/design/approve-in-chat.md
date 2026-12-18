# Design: approve a held call in the chat

Status: built; tried in Claude Code 2.1.352, not yet in VS Code or Cursor

## Problem

When `lelu-mcp proxy` holds a call, the reviewer has to find the review ID in a
log and send a `curl` request with two keys. Most people will give up there.
The MCP client is already open in front of them, so it should ask.

## What the user sees

The proxy sends an MCP [elicitation](https://modelcontextprotocol.io/specification/2025-11-25/client/elicitation),
and the client shows it as a form:

```text
Lelu is holding a call until you decide.
    write_file on filesystem
    {"path":"/home/me/project/config.json","content":"{ \"debug\": true }"}

    Server: filesystem
    Call:   write_file
    Why:    The server marks this tool as destructive.
    Review: 4c190ef3-7d69-41f6-878c-56e4e8817d6b

    Arguments:
    {
      "path": "/home/me/project/config.json",
      "content": "{ \"debug\": true }"
    }

Approving lets this exact call run once.

Decision:  ( ) Approve this call once   ( ) Deny
```

The second and third lines repeat the call and its arguments on one line each,
cut at 100 characters. Claude Code shows only the first three lines of a
prompt, blank ones included, and can't expand the rest, so without them it
showed only the server name.

## How it works

1. The engine answers `human_review` with a review ID, as today.
2. The proxy waits on the review, as today. If `--approve-in-chat` is on and the
   client supports form elicitation, it also sends the prompt.
3. The answer becomes a normal `POST /v1/queue/{id}/approve` or `/deny`, sent
   with the reviewer key.
4. The existing wait sees the result, redeems the approval against the exact
   call and forwards it.

The prompt is only another way to answer the review. The engine still decides,
and the audit log, quorum, expiry and single-use redeem work unchanged. The
engine needs no changes. If someone answers in Slack first, the prompt is
withdrawn.

| Answer | Result |
|---|---|
| Accept, with "Approve" selected | approved once |
| Accept, with "Deny" selected | denied |
| Decline | denied |
| Cancel, timeout, error, or any other answer | not approved; the call stays held for the other channels until `--review-timeout` |

No option is selected in advance, so an empty "accept" approves nothing.

## Who is really approving?

The model can't answer the prompt: the client shows it to the user, and no tool
can approve a review. But the proxy trusts the client to ask a person, and that
has limits:

- **Hooks can answer for the user.** A Claude Code
  [`Elicitation` hook](https://code.claude.com/docs/en/hooks#elicitation) can
  accept a prompt with no dialog. An agent that can edit the client's settings
  could add one.
- **The proxy must be able to read the reviewer key.** An agent with a shell
  running as the same user can read it too. This is already true today.

So:

1. **Off by default.** The user turns it on with `--approve-in-chat`.
2. **Never available in the stronger setup.** After `lelu-mcp reviewer-key`, the
   secret is not on the machine, so the proxy can't approve. It says so at
   startup and keeps today's behaviour. The same applies to a remote engine or
   reviewers you configure yourself.
3. **Visible in the audit log.** The approval note says it came from the chat and
   names the client, as the client reported itself. With
   `LELU_AUDIT_PAYLOAD_MODE=hash` the audit log doesn't keep notes.
4. **Documented plainly:** a chat approval is only as trustworthy as the client.

A separate "chat" reviewer identity was considered and rejected. With two
reviewer keys on one machine, one agent could satisfy a two-person approval.

## Which reviews can be answered in the chat

Only reviews of a single call. Approving a review about a **changed or
suspicious tool definition** accepts that definition from then on, so "Approve
this call once" would be untrue. Those reviews keep today's path.

The proxy sends a prompt only if both are true:

- `GET /v1/queue/{id}` returns a `why`. Tool-definition reviews have none.
- The engine's tool check reports the tool as `pinned` or `first_sight_pinned`.

If either lookup fails, there is no prompt.

## The prompt must not mislead

Arguments come from the model and may be hostile.

- Lelu's own text comes first. The engine's reason can quote the call, so it is
  escaped like the arguments, which follow as JSON.
- Everything that isn't Lelu's own text is in one indented block. A client that
  renders Markdown shows it as code, so it can't become a link or an image.
- Control characters and invisible or direction-changing characters are shown
  as escapes.
- Long values are shortened, with their full length and SHA-256, and a line
  saying "Not everything is shown".
- The server's tool description is never shown: a server could use it to
  persuade the reviewer.

## Not in the first version

- "Always allow" (standing grants)
- MCP Apps approval cards
- URL mode, which opens a review page in the browser. This is the route to
  approvals that don't rely on the client.
- The 2026-07-28 form of elicitation, where the server returns the prompt and
  the client retries the call. The SDK version used here speaks 2025-11-25. The
  prompt code sits behind one interface so it can be added later.

## Changes

| File | Change |
|---|---|
| `sdk/mcp/src/chat-approval.ts` (new) | build the prompt, read the answer, resolve the review |
| `sdk/mcp/src/proxy.ts` | run the prompt next to the existing wait in `obtainVerdict` |
| `sdk/mcp/src/cli.ts`, `options.ts` | the `--approve-in-chat` flag and startup messages |
| `sdk/mcp/README.md` (and `docs/recipes/filesystem.md` after the release that ships the flag) | how to use it, and its limits |

## Tests

- Every row of the answer table
- Accept with empty, missing or unknown content approves nothing
- Client without elicitation, or with URL mode only: no prompt, same as today
- Changed tool, look-alike tool, or a review without `why`: no prompt
- Reviewer key not on disk: no prompt, and a startup message
- Slack or `curl` answers first: the prompt is withdrawn and the call runs once
- Host cancels the call: the prompt is withdrawn and nothing runs
- Hostile arguments: fake prompt text, control characters, very long values
- The reviewer key never appears in the prompt, the result or the log
- By hand, before release: Claude Code (done in 2.1.352: approve, deny,
  Decline, Esc, and an answer from a terminal that withdraws the prompt),
  VS Code and Cursor
