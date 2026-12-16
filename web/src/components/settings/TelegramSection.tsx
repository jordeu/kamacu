import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { get, put } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";

interface TelegramStatus {
  enabled: boolean;
  bot: string;
  paired: boolean;
  issue?: string;
  pair_url?: string;
}

export function TelegramSection({ active }: { active: boolean }) {
  const client = useQueryClient();
  const status = useQuery({
    queryKey: ["telegram"],
    queryFn: ({ signal }) => get<TelegramStatus>("/api/telegram", { signal }),
    enabled: active,
    refetchInterval: query => active && query.state.data?.enabled ? 3000 : false,
  });
  const [token, setToken] = useState("");
  const [link, setLink] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const st = status.data;

  async function configure(action: "enable" | "disable" | "disconnect" | "pair") {
    setBusy(true);
    setError("");
    try {
      await client.cancelQueries({ queryKey: ["telegram"] });
      const next = await put<TelegramStatus>("/api/telegram", {
        action, token: action === "enable" && !st?.bot ? token.trim() : undefined,
      });
      setToken("");
      setLink(next.pair_url ?? "");
      client.setQueryData(["telegram"], next);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn’t update Telegram settings.");
      void status.refetch();
    } finally {
      setBusy(false);
    }
  }

  return <section className="flex flex-col gap-3" aria-labelledby="telegram-heading">
    <h2 id="telegram-heading" tabIndex={-1} className="scroll-mt-28 text-xs font-medium tracking-wide text-muted-foreground uppercase">Telegram inbox</h2>
    <p className="text-xs text-muted-foreground">Share each new inbox item’s title, question, and explanation in one private Telegram chat. Answer agent questions and start PR reviews from your phone.</p>
    {st && <>
      {!st.bot && <div className="space-y-2">
        <label htmlFor="telegram-token" className="text-sm font-medium">Bot token</label>
        <Input id="telegram-token" type="password" autoComplete="off" spellCheck={false} value={token} onChange={event => setToken(event.target.value)} />
        <p className="text-xs text-muted-foreground">Create a dedicated bot with <a className="underline" href="https://t.me/BotFather" target="_blank" rel="noreferrer">@BotFather</a> and paste its token here.</p>
      </div>}
      <label className="flex items-center justify-between gap-3 text-sm">
        Send inbox messages to Telegram
        <Switch checked={st.enabled} disabled={busy || (!st.bot && !token.trim())} onCheckedChange={on => void configure(on ? "enable" : "disable")} />
      </label>
      {st.bot && <p className="text-xs text-muted-foreground" role="status">
        @{st.bot} · {st.enabled ? (st.issue ? "Needs attention" : st.paired ? "Connected" : "Waiting for pairing") : (st.paired ? "Paused · chat still paired" : "Paused")}
      </p>}
      {st.enabled && !st.paired && <div className="space-y-2">
        <p className="text-xs text-muted-foreground">Open the private pairing link and press Start in Telegram. The link expires in 10 minutes.</p>
        <div className="flex items-center gap-3">
          {link && <a className="text-sm font-medium underline" href={link} target="_blank" rel="noreferrer">Pair in Telegram</a>}
          <Button size="sm" variant="outline" disabled={busy} onClick={() => void configure("pair")}>{link ? "Renew link" : "Create pairing link"}</Button>
        </div>
      </div>}
      {st.bot && <Button className="self-start" size="sm" variant="outline" disabled={busy} onClick={() => void configure("disconnect")}>Disconnect and forget bot</Button>}
    </>}
    {status.isLoading && <p className="text-xs text-muted-foreground">Loading Telegram settings…</p>}
    {status.isError && <Button className="self-start" size="sm" variant="outline" onClick={() => void status.refetch()}>Retry loading Telegram settings</Button>}
    {(error || st?.issue) && <p role="alert" className="text-xs text-destructive">{error || st?.issue}</p>}
  </section>;
}
