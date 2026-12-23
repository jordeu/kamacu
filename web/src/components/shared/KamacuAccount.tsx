import { useEffect, useId, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, Mail, MailCheck, UserRound } from "lucide-react";
import { sendSignInCode, serverName, useVerifySignIn, type SharingOverview } from "@/api/artifactSharing";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

export function KamacuSignIn({ server }: { server: string }) {
  const id = useId();
  const verify = useVerifySignIn();
  const [email, setEmail] = useState("");
  const [challenge, setChallenge] = useState("");
  const [code, setCode] = useState("");
  const [pending, setPending] = useState<"mail" | "verify" | null>(null);
  const [error, setError] = useState("");
  const [wait, setWait] = useState(0);
  const codeField = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (wait <= 0) return;
    const timer = window.setTimeout(() => setWait(seconds => seconds - 1), 1000);
    return () => window.clearTimeout(timer);
  }, [wait]);

  useEffect(() => {
    if (challenge && !pending) codeField.current?.focus();
  }, [challenge, pending]);

  async function submit(action: "mail" | "verify") {
    if (pending) return;
    setError("");
    setPending(action);
    try {
      if (action === "mail") {
        const response = await sendSignInCode(server, email.trim());
        setChallenge(response.challenge);
        setWait(60);
      } else {
        await verify(server, email.trim(), challenge, code);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not sign in. Try again.");
    } finally {
      setCode("");
      setPending(null);
    }
  }

  return <form data-local-only className="grid min-w-0 gap-3 rounded-lg border bg-muted/20 p-4" onSubmit={event => {
    event.preventDefault();
    void submit(challenge ? "verify" : "mail");
  }}>
    <div className="flex items-center gap-2 text-sm font-medium">
      {challenge ? <MailCheck className="size-4" /> : <Mail className="size-4" />}
      <h3 className="wrap-anywhere">{challenge ? "Verify your email for" : "Sign in to"} {serverName(server)}</h3>
    </div>
    {challenge ? <>
      <p role="status" className="text-sm text-muted-foreground">
        Enter the 8-digit code sent to <strong className="wrap-anywhere text-foreground">{email.trim()}</strong>.
        It expires in 10 minutes.
      </p>
      <Label htmlFor={id}>Verification code</Label>
      <div className="flex min-w-0 flex-wrap gap-2">
        <Input ref={codeField} id={id} type="text" inputMode="numeric" autoComplete="one-time-code" spellCheck={false}
          required pattern="[0-9]{8}" className="min-w-0 flex-1 basis-36 font-mono tracking-widest" placeholder="00000000"
          disabled={!!pending} value={code}
          onChange={event => { setError(""); setCode(event.target.value.replace(/\D/g, "").slice(0, 8)); }} />
        <Button type="submit" disabled={!!pending || code.length !== 8}>
          {pending === "verify" ? "Verifying…" : "Verify and sign in"}
        </Button>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-1">
        <Button variant="link" size="sm" type="button" className="px-0" disabled={!!pending}
          onClick={() => { setChallenge(""); setError(""); setCode(""); }}>
          <ArrowLeft /> Change email
        </Button>
        <Button variant="link" size="sm" type="button" className="px-0" disabled={!!pending || wait > 0}
          onClick={() => void submit("mail")}>
          {pending === "mail" ? "Sending…" : wait ? `Resend in ${wait}s` : "Resend code"}
        </Button>
      </div>
    </> : <>
      <p className="text-sm text-muted-foreground">
        Request a one-time code by email. Your first sign-in creates an account if the server allows registration.
        Signing back in resumes automatic updates for your existing links on this device.
      </p>
      <Label htmlFor={id}>Email address</Label>
      <div className="flex min-w-0 flex-wrap gap-2">
        <Input id={id} type="email" inputMode="email" autoComplete="email" autoCapitalize="none" spellCheck={false}
          className="min-w-0 flex-1 basis-48" required maxLength={254} placeholder="you@example.com"
          disabled={!!pending} value={email} onChange={event => { setError(""); setEmail(event.target.value); }} />
        <Button type="submit" disabled={!!pending || !email.trim()}>
          {pending ? "Sending…" : "Send code"} <ArrowRight />
        </Button>
      </div>
    </>}
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
  </form>;
}

function storage(bytes: number) {
  if (!bytes) return "0 MB";
  if (bytes < 1_000_000) return `${Math.ceil(bytes / 1000)} KB`;
  return `${Number((bytes / 1_000_000).toFixed(1))} MB`;
}

function UsageMeter({ name, used, limit, format = String }: {
  name: string;
  used: number;
  limit: number;
  format?: (v: number) => string;
}) {
  return <div className="grid gap-1.5">
    <div className="flex flex-wrap justify-between gap-2 text-xs">
      <span className="text-muted-foreground">{name}</span>
      <span className="tabular-nums">{format(used)} / {format(limit)}</span>
    </div>
    <div className="h-1 overflow-hidden rounded-full bg-muted">
      <div className={used >= limit ? "h-full bg-destructive" : "h-full bg-primary"}
        style={{ width: `${Math.min(100, used * 100 / limit)}%` }} />
    </div>
  </div>;
}

export function KamacuAccount({ overview, pending, onSignOut }: {
  overview: SharingOverview;
  pending: boolean;
  onSignOut: () => void;
}) {
  const { target: { account: email, service_url: server }, plan, usage } = overview;
  if (!email) return <KamacuSignIn key={server} server={server} />;
  return <div className="grid min-w-0 gap-4 rounded-lg border p-4">
    <div className="flex flex-wrap items-center gap-3">
      <UserRound className="size-4 shrink-0 text-muted-foreground" />
      <div className="min-w-0 flex-1 basis-36">
        <p className="wrap-anywhere text-sm font-medium">{email}</p>
        <p className="wrap-anywhere text-xs text-muted-foreground">{serverName(server)}{plan && <> · <span className="capitalize">{plan}</span> plan</>}</p>
      </div>
      <Button type="button" size="sm" variant="outline" onClick={onSignOut} disabled={pending}>
        {pending ? "Signing out…" : "Sign out"}
      </Button>
    </div>
    {usage && <>
      <div className="grid gap-4 @2xl:grid-cols-3">
        <UsageMeter name="Active links" used={usage.used.links} limit={usage.limits.links} />
        <UsageMeter name="Storage" used={usage.used.bytes} limit={usage.limits.bytes} format={storage} />
        <UsageMeter name="Uploads today" used={usage.used.daily} limit={usage.limits.daily} />
      </div>
      <p className="text-xs text-muted-foreground">
        Daily uploads reset at {new Date(usage.reset_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })} local time.
        Signing out pauses automatic updates. Links stay active and catch up when you sign back in.
      </p>
    </>}
  </div>;
}
