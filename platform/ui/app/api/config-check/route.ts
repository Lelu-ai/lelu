import { NextResponse } from "next/server";
import { getAdminUser } from "@/lib/auth";

// Diagnostic endpoint — shows which required env vars are present/missing.
// Returns only presence (true/false), never values. Even that tells an
// attacker how production is configured, so in production only an admin
// session gets an answer; everyone else gets a plain 404.
export async function GET() {
  if (process.env.NODE_ENV === "production" && !(await getAdminUser())) {
    return NextResponse.json({ error: "Not found" }, { status: 404 });
  }
  const vars = {
    DATABASE_URL: !!(process.env.DATABASE_URL ?? process.env.POSTGRES_URL),
    JWT_SECRET: !!process.env.JWT_SECRET,
    RESEND_API_KEY: !!process.env.RESEND_API_KEY,
    NODE_ENV: process.env.NODE_ENV ?? "not set",
  };

  const missing = Object.entries(vars)
    .filter(([k, v]) => k !== "NODE_ENV" && v === false)
    .map(([k]) => k);

  return NextResponse.json({
    ok: missing.length === 0,
    vars,
    missing,
    hint: missing.length > 0
      ? "Set missing vars in Vercel → Project Settings → Environment Variables, then redeploy."
      : "All required env vars are present.",
  });
}
