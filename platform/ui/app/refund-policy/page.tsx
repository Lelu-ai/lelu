import Link from "next/link";
import { FiMail } from "react-icons/fi";
import { OVERAGE_BLOCK, OVERAGE_USD_PER_BLOCK } from "@/lib/billing/plans";
import { CONTACT_EMAIL as CONTACT } from "@/lib/contact";
import { ui } from "@/lib/ui";

// Refund policy for the hosted cloud plans. Paddle, our merchant of record,
// processes every payment and refund, so this page has to agree with what
// Paddle tells buyers and is linked from the terms, pricing page and footer.

export const metadata = {
  title: "Refund Policy · Lelu",
  description: "How refunds work for Lelu's hosted cloud plans, sold through Paddle.",
};

const UPDATED = "November 23, 2026";
const OVERAGE = `$${OVERAGE_USD_PER_BLOCK.toFixed(2)} per ${OVERAGE_BLOCK.toLocaleString("en-US")} calls`;

const CARD =
  "scroll-mt-24 space-y-4 border-t border-zinc-200 pt-10 first:border-t-0 first:pt-0 dark:border-white/[0.08]";
const H2 = "text-[22px] font-semibold leading-snug tracking-[-0.02em] text-zinc-950 sm:text-[24px] dark:text-white";
const STRONG = "font-medium text-zinc-950 dark:text-white";
const LINK = "font-medium text-zinc-950 underline underline-offset-2 hover:decoration-2 dark:text-white";

export default function RefundPolicyPage() {
  return (
    <div className={ui.page}>
      <div className="mx-auto max-w-3xl px-5 pb-24 pt-20 sm:pb-32 sm:pt-28">
        <header className={`mb-14 border-b pb-12 ${ui.border}`}>
          <p className={ui.eyebrow}>
            Legal &amp; Billing <span className="text-zinc-400 dark:text-zinc-600">·</span> Last updated {UPDATED}
          </p>
          <h1 className={`mt-5 ${ui.h1}`}>Refund Policy</h1>
          <p className={`mt-6 max-w-[65ch] ${ui.lead}`}>
            This policy covers the paid plans of Lelu&apos;s hosted cloud (Starter, Growth and their usage charges).
            The open-source engine, SDKs and MCP server are free and are not sold. Lelu is operated by Lelu-ai, a business owned by Abenezer Getachew Birhane, based in Addis Ababa, Ethiopia.
          </p>
        </header>

        <main className="space-y-10 text-[16px] leading-[1.75] text-zinc-600 dark:text-zinc-400">
          <section className={CARD}>
            <h2 className={H2}>1. Who processes your payment</h2>
            <p>
              Our order process is conducted by our online reseller <strong className={STRONG}>Paddle.com</strong>. Paddle.com is
              the Merchant of Record for all our orders: it sells to you, charges your card, adds and files the applicable sales
              tax or VAT, and issues refunds. Your purchase is also covered by{" "}
              <a href="https://www.paddle.com/legal/checkout-buyer-terms" target="_blank" rel="noreferrer" className={LINK}>
                Paddle&apos;s Buyer Terms
              </a>
              , and nothing in this policy limits the rights they or the law give you.
            </p>
          </section>

          <section className={CARD}>
            <h2 className={H2}>2. 14-day money-back guarantee</h2>
            <p>
              If Lelu is not right for you, ask for a refund within <strong className={STRONG}>14 days</strong> of your first
              payment for a plan and we will refund that payment in full. No reason is needed.
            </p>
            <p>
              <strong className={STRONG}>Renewals:</strong> a plan renews every month until you cancel. If a renewal charged you
              after you meant to cancel, ask within 14 days of that renewal and we will refund it and cancel the plan.
            </p>
          </section>

          <section className={CARD}>
            <h2 className={H2}>3. Usage charges</h2>
            <p>
              Starter and Growth include a monthly number of authorize calls. Calls past that are billed at {OVERAGE} on your
              next invoice, for usage that has already happened. Usage charges are refunded when they were billed in error, for
              example a duplicate charge or calls counted that our system should not have counted. Tell us within 30 days of the
              invoice and we will check and correct it.
            </p>
          </section>

          <section className={CARD}>
            <h2 className={H2}>4. Cancelling and changing plans</h2>
            <ul className="list-disc space-y-2.5 pl-5 marker:text-zinc-400 dark:marker:text-zinc-600">
              <li>
                Cancel any time from <strong className={STRONG}>Manage billing</strong> on your dashboard. Your plan stays active
                until the end of the period you paid for, then moves to the free tier. Cancelling does not delete your account or
                data.
              </li>
              <li>
                <strong className={STRONG}>Upgrades</strong> start immediately and charge the prorated difference.
              </li>
              <li>
                <strong className={STRONG}>Downgrades</strong> also take effect immediately; the unused part of the higher price
                is credited to your next bill rather than refunded.
              </li>
            </ul>
          </section>

          <section className={CARD}>
            <h2 className={H2}>5. How to ask for a refund</h2>
            <p>
              Email{" "}
              <a href={`mailto:${CONTACT}`} className={LINK}>
                {CONTACT}
              </a>{" "}
              from the address on your account, or contact Paddle through the link in your receipt email or at{" "}
              <a href="https://paddle.net" target="_blank" rel="noreferrer" className={LINK}>
                paddle.net
              </a>
              . Approved refunds go back to the original payment method; your bank may take 5 to 10 business days to show them.
            </p>
            <div className="flex flex-col gap-3 pt-4 sm:flex-row">
              <a
                href={`mailto:${CONTACT}?subject=Refund%20request`}
                className={ui.btnPrimary}
              >
                <FiMail size={15} /> Request a refund
              </a>
              <Link
                href="/terms#billing"
                className={ui.btnSecondary}
              >
                Billing terms
              </Link>
            </div>
          </section>
        </main>
      </div>
    </div>
  );
}
