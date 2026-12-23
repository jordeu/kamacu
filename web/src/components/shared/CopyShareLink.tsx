import { useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";
import { revealShareURL, type ShareTarget } from "@/api/artifactSharing";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

// Existing links stay out of the DOM until the owner explicitly requests one.
// Browsers that disallow clipboard writes after a fetch get a manual fallback.
export function CopyShareLink({ id, target, url }: { id: string; target: ShareTarget; url?: string }) {
  const button = useRef<HTMLButtonElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const [status, setStatus] = useState<"ready" | "loading" | "copied" | "manual">("ready");
  const [error, setError] = useState("");
  const [manual, setManual] = useState("");
  useEffect(() => {
    if (status === "manual") field.current?.select();
  }, [status]);

  async function copy() {
    setStatus("loading");
    setError("");
    setManual("");
    try {
      const link = url ?? (await revealShareURL(id, target)).url;
      if (!button.current?.isConnected) return;
      try {
        await navigator.clipboard.writeText(link);
        setStatus("copied");
      } catch {
        setManual(link);
        setStatus("manual");
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not retrieve the link.");
      setStatus("ready");
    }
  }

  return <>
    {(url || manual) && <Input ref={field} readOnly aria-label="Share URL" autoComplete="off"
      className="min-w-0 flex-1 basis-44 font-mono" value={url || manual} onFocus={e => e.currentTarget.select()} />}
    <Button ref={button} type="button" size="sm" variant={url ? "default" : "outline"} onClick={copy} disabled={status === "loading"}>
      {status === "copied" ? <><Check /> Copied</> : <><Copy /> {status === "loading" ? "Retrieving…" : "Copy link"}</>}
    </Button>
    {status === "manual" && <p role="status" className="w-full text-xs text-muted-foreground">Select and copy the URL manually.</p>}
    {error && <p role="alert" className="w-full text-xs text-destructive">{error}</p>}
  </>;
}
