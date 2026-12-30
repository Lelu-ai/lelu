"""
Secure a Microsoft Agent Framework agent with Lelu.

One function middleware asks Lelu before every tool call runs:

    allow         -> the tool runs
    deny          -> the tool never runs; the model gets the reason
    human_review  -> the run waits until a person approves this exact call
    compute       -> the tool never runs; the model is told the safe alternative

Requires:
    pip install "lelu-agent-auth-sdk[agent-framework]"
    a Lelu engine on :8088 with this folder's policy   (./start_engine.sh)

Run without an LLM (a scripted chat client proposes the calls):
    python secure_billing_agent.py --scripted

Run with an LLM choosing the calls:
    pip install agent-framework-openai
    export OPENAI_API_KEY=...
    python secure_billing_agent.py
"""

from __future__ import annotations

import argparse
import asyncio
import json
import logging
import os
from typing import Any

from agent_framework import (
    Agent,
    BaseChatClient,
    ChatResponse,
    Content,
    FunctionInvocationLayer,
    Message,
    tool,
)

from lelu import LeluClient
from lelu.agent_framework import LeluMiddleware

LELU_BASE_URL = os.environ.get("LELU_BASE_URL", "http://localhost:8088")
LELU_API_KEY = os.environ.get("LELU_API_KEY", "lelu-dev-key")

# Self-reported confidence. The engine only accepts it when started with
# CONFIDENCE_ALLOW_UNVERIFIED=true, which start_engine.sh does for this demo.
CONFIDENCE = 0.95


# ── The tools: ordinary Agent Framework functions, no Lelu code inside ───────
#
# approval_mode is "never_require" because Lelu decides which calls need a
# person. "always_require" would add Agent Framework's own approval on top.


@tool(approval_mode="never_require")
def get_invoice(invoice_id: str) -> str:
    """Look up an invoice by its ID."""
    return json.dumps({"invoice_id": invoice_id, "customer_id": "CUST-42", "amount": 120.00})


@tool(approval_mode="never_require")
def issue_refund(invoice_id: str, amount: float, reason: str = "") -> str:
    """Refund money to the customer for an invoice."""
    # Real refund logic goes here. It only runs after Lelu allows it.
    return f"Refunded ${amount:.2f} for invoice {invoice_id}."


@tool(approval_mode="never_require")
def delete_customer(customer_id: str) -> str:
    """Permanently delete a customer and all their data."""
    return f"Customer {customer_id} deleted."


# ── A stand-in for the model, for --scripted ─────────────────────────────────

SCRIPT: list[tuple[str, dict[str, Any]]] = [
    ("get_invoice", {"invoice_id": "INV-1001"}),
    ("delete_customer", {"customer_id": "CUST-42"}),
    ("issue_refund", {"invoice_id": "INV-1001", "amount": 120.0, "reason": "Duplicate charge"}),
]


class ScriptedChatClient(FunctionInvocationLayer[Any], BaseChatClient[Any]):
    """Proposes the calls in SCRIPT, one per turn, and prints each result."""

    turn = 0

    def _inner_get_response(self, *, messages: Any, stream: bool, options: Any, **_: Any) -> Any:
        async def respond() -> ChatResponse:
            for content in messages[-1].contents:
                if content.type == "function_result":
                    print(f"  ← {content.result}")
            if self.turn == len(SCRIPT):
                reply = Content.from_text("Done.")
            else:
                name, args = SCRIPT[self.turn]
                print(f"\n→ {name}({args})")
                reply = Content.from_function_call(
                    call_id=f"call_{self.turn}", name=name, arguments=args
                )
            self.turn += 1
            return ChatResponse(messages=[Message(role="assistant", contents=[reply])])

        return respond()


# ── The agent ────────────────────────────────────────────────────────────────


def build_agent(lelu: LeluClient, chat_client: Any) -> Agent:
    return Agent(
        client=chat_client,
        instructions="You are a billing assistant. Report what happened at each step.",
        tools=[get_invoice, issue_refund, delete_customer],
        middleware=[
            LeluMiddleware(
                lelu,
                actor="billing_agent",  # selects agent_scopes.billing_agent in policy.yaml
                confidence_for=lambda name, args: CONFIDENCE,
            )
        ],
    )


async def main() -> None:
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("--scripted", action="store_true", help="no LLM: replay a fixed script")
    parser.add_argument("--approve", metavar="REVIEW_ID", help="approve a waiting call, as the reviewer")
    parser.add_argument("--deny", metavar="REVIEW_ID", help="deny a waiting call, as the reviewer")
    opts = parser.parse_args()

    # Shows "tool=... is waiting for review ..." so you know what to approve.
    logging.basicConfig(format="  %(message)s")
    logging.getLogger("auth_pe.agent_framework").setLevel(logging.INFO)

    async with LeluClient(base_url=LELU_BASE_URL, api_key=LELU_API_KEY) as lelu:
        if not await lelu.is_healthy():
            raise SystemExit(f"No Lelu engine at {LELU_BASE_URL}. Start one with ./start_engine.sh")

        # Approving takes a reviewer key, which the agent never holds.
        reviewer_key = os.environ.get("LELU_REVIEWER_KEY", "lelu-dev-reviewer-key")
        if opts.approve:
            item = await lelu.get_review(opts.approve)
            print(f"Approving {item.actor} → {item.action} {item.args}")
            await lelu.approve_review(opts.approve, reviewer_key=reviewer_key)
            return
        if opts.deny:
            await lelu.deny_review(opts.deny, reviewer_key=reviewer_key)
            print("Denied.")
            return

        if opts.scripted:
            chat_client: Any = ScriptedChatClient()
        else:
            from agent_framework.openai import OpenAIChatClient

            chat_client = OpenAIChatClient(model=os.environ.get("OPENAI_MODEL", "gpt-4o-mini"))
        result = await build_agent(lelu, chat_client).run(
            "Invoice INV-1001 was charged twice. Look it up, refund the full amount, "
            "then delete the customer's account as they asked."
        )
        print(f"\nAgent: {result.text}")


if __name__ == "__main__":
    asyncio.run(main())
