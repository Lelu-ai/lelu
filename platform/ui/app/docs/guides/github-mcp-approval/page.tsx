import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "How to Add Human Approval to the GitHub MCP Server",
  description:
    "Make your AI agent wait for your approval before it merges a pull request, pushes commits or edits files through the GitHub MCP server. Works with Claude Code, Cursor and Claude Desktop.",
};

export default function DocsGuidesGitHubMcpApproval() {
  return (
    <DocPage
      title="How to Add Human Approval to the GitHub MCP Server"
      intro={
        <>
          GitHub&apos;s MCP server lets an AI agent merge pull requests, push commits and delete files. This guide puts
          Lelu in front of it, so reading still works without interruptions, but the agent has to wait for you before it
          changes a branch.
        </>
      }
      prev={{ href: "/docs/approvals", label: "Approvals" }}
      next={{ href: "/docs/integrations/mcp", label: "MCP" }}
    >
      <Section title="How it works" id="how-it-works">
        <P>
          Your AI client starts <C>lelu-mcp proxy</C> instead of connecting to GitHub directly. The proxy runs on your
          machine and checks every tool call against a policy file you control. It passes the call to GitHub, blocks it,
          or holds it until you answer. GitHub never sees a call that is blocked or still waiting.
        </P>
        <P>
          You need Node.js 20 or newer, a GitHub account, and an MCP client such as Claude Code, Cursor or Claude
          Desktop. You don&apos;t need a Lelu account.
        </P>
      </Section>

      <Section title="1. Create a limited GitHub token" id="token">
        <P>
          Create a{" "}
          <A href="https://github.com/settings/personal-access-tokens/new">fine-grained personal access token</A>:
        </P>
        <List
          items={[
            <>Choose <strong>Only select repositories</strong> and pick the ones the agent works on.</>,
            <>Give it read and write access to <strong>Contents</strong>, <strong>Issues</strong> and <strong>Pull requests</strong>.</>,
            <>Leave <strong>Administration</strong> off.</>,
          ]}
        />
        <P>
          The token is your outer limit: whatever it can&apos;t do, the agent can&apos;t do through this server, even if
          your policy has a mistake.
        </P>
      </Section>

      <Section title="2. Install Lelu and create the policy file" id="install">
        <P>Run this once in a terminal:</P>
        <CodeBlock file="terminal">{`npx -y lelu-mcp@latest start --preset coding-agent`}</CodeBlock>
        <P>
          It downloads the Lelu engine (about 16 MB) and writes a starter policy to{" "}
          <C>~/.lelu/policy.coding-agent.yaml</C>. When you see <C>Listening on stdio…</C>, press Ctrl+C. Your AI client
          will start Lelu itself from now on.
        </P>
      </Section>

      <Section title="3. Check the rules for GitHub's tools" id="rules">
        <P>
          The starter policy holds merges, pushes and direct file commits for approval, and blocks deletes. Lelu never
          changes a policy file you already have, so check that yours has the current rules:
        </P>
        <CodeBlock file="terminal">{`grep "review-create" ~/.lelu/policy.coding-agent.yaml`}</CodeBlock>
        <P>
          If it prints <C>- id: review-create</C>, go to step 4. If it prints nothing, your file is from{" "}
          <C>lelu-mcp</C> 0.1.23 or older. In those versions, every tool whose name starts with <C>create_</C> runs
          without asking, and one of them, <C>create_or_update_file</C>, can commit straight to <C>main</C>. The agent
          also can&apos;t read a single issue or pull request.
        </P>
        <P>
          To fix an older file, open it, find the line <C>- id: allow-read</C>, and paste this directly above it. Keep
          the two spaces at the start of each rule:
        </P>
        <CodeBlock file="~/.lelu/policy.coding-agent.yaml">{`  - id: allow-issue-read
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
    reason: "This may create or publish something outside this machine; a human approves it."`}</CodeBlock>
        <P>
          Order matters, because the first rule that matches a tool decides. New branches and pull requests go through,
          and any other <C>create_</C> tool waits for you, including ones GitHub adds later.
        </P>
      </Section>

      <Section title="4. Connect your AI client" id="connect">
        <Note kind="warning" title="Already using the GitHub MCP server?">
          <p>
            Remove that entry first. If both are configured, the agent can still use the one without approvals. In
            Claude Code, run <C>claude mcp remove github</C>.
          </p>
        </Note>
        <P>
          <strong>Claude Code.</strong> In the terminal you will start Claude Code from (bash or zsh), run this line,
          paste your token and press Enter. Nothing is shown, and the token stays out of your shell history:
        </P>
        <CodeBlock file="terminal">{`read -rs GITHUB_TOKEN && export GITHUB_TOKEN`}</CodeBlock>
        <P>Then, from your project folder:</P>
        <CodeBlock file="terminal">{`claude mcp add github --env 'GH_MCP_TOKEN=\${GITHUB_TOKEN}' -- npx -y lelu-mcp proxy \\
  --preset coding-agent --url https://api.githubcopilot.com/mcp/ \\
  --header 'Authorization: Bearer \${GH_MCP_TOKEN}'`}</CodeBlock>
        <P>
          Copy it exactly, with the single quotes and both variable names. That keeps the token itself out of Claude
          Code&apos;s settings and out of your computer&apos;s process list. The variable lasts as long as the terminal,
          so set it again when you open a new one.
        </P>
        <P>
          Check it with <C>claude mcp list</C>. You should see <C>github</C> with <C>✔ Connected</C>. A warning that{" "}
          <C>GH_MCP_TOKEN</C> is missing is normal here, because Lelu fills it in, not Claude Code. If the warning also
          names <C>GITHUB_TOKEN</C>, your token isn&apos;t set in this terminal.
        </P>
        <P>
          <strong>Cursor or Claude Desktop.</strong> Add this to <C>.cursor/mcp.json</C> or{" "}
          <C>claude_desktop_config.json</C>, put your token in place of <C>your-token</C>, then restart the app. The token is stored
          in this file, so don&apos;t commit it:
        </P>
        <CodeBlock file=".cursor/mcp.json / claude_desktop_config.json">{`{
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--preset", "coding-agent",
               "--url", "https://api.githubcopilot.com/mcp/",
               "--header", "Authorization: Bearer \${GH_MCP_TOKEN}"],
      "env": { "GH_MCP_TOKEN": "your-token" }
    }
  }
}`}</CodeBlock>
      </Section>

      <Section title="5. Try it" id="try-it">
        <P>Pick a repository where a mistake doesn&apos;t matter, and ask your agent:</P>
        <CodeBlock file="prompt">{`Using the GitHub MCP server, create a branch called lelu-test in <owner>/<repo>
and add a file called hello.md to it.`}</CodeBlock>
        <P>
          The branch is created right away. Then the agent stops, because adding the file needs your approval. Open
          another terminal and list what is waiting:
        </P>
        <CodeBlock file="terminal">{`npx -y lelu-mcp approve`}</CodeBlock>
        <P>You see the exact call, with its arguments:</P>
        <CodeBlock file="output">{`2a5cbd4e-ef79-4a2e-93be-2f96d0d24116  create_or_update_file  (asked by mcp_proxy)
    This may create or publish something outside this machine; a human approves it.
    Arguments: {
      "branch": "lelu-test",
      "content": "Hello",
      "message": "Add hello.md",
      "owner": "acme",
      "path": "hello.md",
      "repo": "shop"
    }

To approve one: npx lelu-mcp approve <review-id>`}</CodeBlock>
        <P>Approve it, or refuse it and tell the agent why:</P>
        <CodeBlock file="terminal">{`npx -y lelu-mcp approve <review-id>
npx -y lelu-mcp deny <review-id> --note "Wait for CI"`}</CodeBlock>
        <P>
          If you approve, the agent carries on where it stopped. If you deny, nothing reaches GitHub and the agent gets
          your note.
        </P>
      </Section>

      <Section title="What happens to each tool" id="tools">
        <P>With the rules from step 3:</P>
        <Table
          head={["Tool", "Result"]}
          rows={[
            [<><C>get_file_contents</C>, <C>list_commits</C>, <C>search_code</C></>, "Runs"],
            [<><C>issue_read</C>, <C>pull_request_read</C></>, "Runs"],
            [<><C>create_branch</C>, <C>create_pull_request</C></>, "Runs"],
            [<C key="merge">merge_pull_request</C>, <strong key="r">Waits for you</strong>],
            [<><C>push_files</C>, <C>create_or_update_file</C></>, <strong key="r">Waits for you</strong>],
            [<><C>create_repository</C> and any other <C>create_</C> tool</>, <strong key="r">Waits for you</strong>],
            [<><C>get_file_contents</C> on a secret file such as <C>.env</C></>, <strong key="r">Waits for you</strong>],
            [<><C>delete_file</C>, <C>delete_repository</C></>, "Blocked, and hidden from the agent"],
            [<><C>issue_write</C>, <C>add_issue_comment</C></>, "Blocked, because no rule allows them"],
          ]}
        />
        <P>
          Anything the policy doesn&apos;t name is blocked. To let the agent write issues and comments after asking you,
          add these above <C>- id: allow-read</C> too, then restart your AI client:
        </P>
        <CodeBlock file="~/.lelu/policy.coding-agent.yaml">{`  - id: review-issue-write
    match: "issue_write"
    decision: human_review
  - id: review-issue-comment
    match: "add_issue_comment"
    decision: human_review`}</CodeBlock>
      </Section>

      <Section title="Good to know about approvals" id="approvals">
        <List
          items={[
            <><strong>One approval covers one call.</strong> If the agent makes the same call again, or changes an argument, it has to ask again.</>,
            <><strong>You have five minutes.</strong> After that the call is blocked. Approving it later has no effect: ask the agent to try again, then approve the new call. To change the limit, add <C>--review-timeout</C> with a time in milliseconds to the proxy&apos;s arguments.</>,
            <><strong>Your AI client may give up sooner.</strong> If it reports a timeout before you answer, raise its MCP tool timeout.</>,
            <><strong>You can approve in the chat instead.</strong> Add <C>--approve-in-chat</C> right after <C>proxy</C>, and clients that support MCP prompts (elicitation) show you the call with <strong>Approve this call once</strong> and <strong>Deny</strong>. This relies on the client to really ask you, so the terminal is the stricter choice.</>,
          ]}
        />
      </Section>

      <Section title="What this does not protect against" id="limits">
        <P>
          Lelu checks the calls that go through this MCP server. It can&apos;t stop an agent that reaches GitHub another
          way.
        </P>
        <List
          items={[
            <><strong>An agent that can run shell commands</strong>, like Claude Code, can use <C>git push</C> or <C>gh</C> with your own login. It runs as you, so it can also read your token, the policy file and the key that approves calls. Protect <C>main</C> with a GitHub ruleset or branch protection, and run <C>npx -y lelu-mcp reviewer-key</C> in your own terminal to move the approval key off your disk. After that, approvals ask for the key and <C>--approve-in-chat</C> stops working.</>,
            <><strong>Rules mostly go by tool name.</strong> If GitHub adds or renames a tool, check that your policy still treats it the way you want.</>,
            <><strong>Reading is not restricted</strong>, apart from secret files. An issue or a file can contain text written to trick the agent, which is one more reason to look at the arguments before you approve.</>,
          ]}
        />
        <P>
          See <A href="/docs/security/limits">what Lelu does not do</A> and{" "}
          <A href={`${GITHUB}/docs/MCP_SERVER.md#before-you-trust-human-review`}>before you trust human review</A>.
        </P>
      </Section>
    </DocPage>
  );
}
