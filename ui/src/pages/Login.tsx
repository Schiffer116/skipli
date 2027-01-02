import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Loader2 } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";

import AuthShell from "@/components/AuthShell";
import { setGuestState } from "@/offline/session";
import { finishSignOut } from "@/offline/signOut";
import { SOMEONE_ELSE } from "@/utils/throwIfNotOk";
import { boardInAddress, keepBoard } from "./boardAfterSignIn";
import { forgetMe } from "./Boards/loaders";
import { sendCode } from "./sendCode";

export default function Login() {
  const [email, setEmail] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const navigate = useNavigate();
  const [address] = useSearchParams();
  const someoneElse = address.has(SOMEONE_ELSE);

  // Going back to the boards then opens those of whoever is signed in.
  useEffect(() => {
    if (someoneElse) forgetMe();
  }, [someoneElse]);

  const handleSubmit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (submitting) return;

    setSubmitting(true);
    // End a session signed out while offline before starting a new one.
    await finishSignOut();
    const result = await sendCode(email).finally(() => setSubmitting(false));
    if (!result.ok) {
      setError(result.message);
      return;
    }

    sessionStorage.setItem("email", email);
    sessionStorage.setItem("session", result.session);
    keepBoard(boardInAddress(address));
    navigate("/verify");
  };

  return (
    <AuthShell>
      <div className="flex flex-col gap-3">
        <h2 className="text-[34px] leading-tight font-bold tracking-tight text-nav-foreground">
          Sign in to Skipli
        </h2>
        <p className="text-nav-muted">
          Enter your email and we'll send you an 8-digit code.
        </p>
        {someoneElse && (
          <p role="status">
            Someone else signed in to Skipli on this browser. Sign in again to
            get back to your boards. Changes waiting on this device are kept.
          </p>
        )}
      </div>
      <form onSubmit={handleSubmit} className="flex flex-col gap-3">
        <Label htmlFor="email">Email</Label>
        <Input
          id="email"
          type="email"
          required
          autoComplete="email"
          placeholder="you@company.com"
          className="h-12 text-base"
          aria-invalid={error !== ""}
          aria-describedby={error ? "email-error" : undefined}
          onChange={(e) => {
            setEmail(e.target.value);
            setError("");
          }}
          value={email}
        />
        {error && (
          <p id="email-error" role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <Button
          className="mt-2 h-12 text-base font-bold"
          type="submit"
          disabled={submitting}
        >
          {submitting && <Loader2 className="animate-spin" />}
          {submitting ? "Sending code…" : "Continue"}
        </Button>
        <p className="text-center text-sm text-nav-muted">
          New here? Your account is created when you sign in.
        </p>
      </form>
      <div className="flex flex-col items-center gap-1 border-t pt-5 text-center">
        <Link
          to="/boards"
          onClick={() => {
            setGuestState("active");
            forgetMe();
          }}
          className="rounded-sm px-0.5 py-1 font-bold text-link outline-none hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50"
        >
          Continue without an account
        </Link>
        <p className="text-sm text-nav-muted">
          Your boards stay in this browser until you sign in.
        </p>
      </div>
    </AuthShell>
  );
}
