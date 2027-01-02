import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Bot, Check, CircleStop, Eye, Hand, Loader2, Send, ShieldAlert, ShieldCheck, Sparkles, X } from "lucide-react";
import { useToast } from "@/components/toast";
import { api, auth, unwrap, ApiError, type AgentEvent, type AgentProposal } from "@/api/client";
import { keys } from "@/api/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input, Textarea } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { deriveRun, mergeLog, sseParser } from "./log";

/**
 * Streams a run's log. The server log is the only state: on any disconnect we
 * reconnect with ?after=<last seq> and the server replays what we missed.
 */
function useRunLog(runId: string | undefined, onEvent: (e: AgentEvent) => void) {
  const [log, setLog] = useState<AgentEvent[]>([]);
  const [conn, setConn] = useState<"connecting" | "live" | "ended" | "retrying">("connecting");
  const lastSeq = useRef(0);
  const onEventRef = useRef(onEvent);
  onEventRef.current = onEvent;

  useEffect(() => {
    setLog([]);
    lastSeq.current = 0;
    if (!runId) return;
    const ctrl = new AbortController();
    let attempt = 0;
    (async () => {
      while (!ctrl.signal.aborted) {
        try {
          setConn(attempt ? "retrying" : "connecting");
          const res = await fetch(`/api/agent/runs/${runId}/stream?after=${lastSeq.current}`, {
            headers: { "X-Session-Token": auth.token ?? "" },
            signal: ctrl.signal,
          });
          if (!res.ok || !res.body) throw new Error(`stream ${res.status}`);
          setConn("live");
          attempt = 0;
          const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
          const feed = sseParser();
          for (;;) {
            const { value, done } = await reader.read();
            if (done) break;
            const batch: AgentEvent[] = [];
            for (const m of feed(value)) {
              if (m.event === "end") {
                setConn("ended");
                ctrl.abort();
                break;
              }
              const e = JSON.parse(m.data) as AgentEvent;
              batch.push(e);
              lastSeq.current = Math.max(lastSeq.current, e.seq);
              onEventRef.current(e);
            }
            if (batch.length) setLog((l) => mergeLog(l, batch));
          }
        } catch {
          if (ctrl.signal.aborted) return;
        }
        if (ctrl.signal.aborted) return;
        attempt++;
        setConn("retrying");
        await new Promise((r) => setTimeout(r, Math.min(5000, 300 * 2 ** attempt)));
      }
    })();
    return () => ctrl.abort();
  }, [runId]);

  return { log, conn };
}

export function AgentPanel({ eventId, runId, onRun }: { eventId: string; runId?: string; onRun: (id: string | undefined) => void }) {
  const qc = useQueryClient();
  const { log, conn } = useRunLog(runId, (e) => {
    // A write the agent made changes server truth: drop cached sessions.
    if (e.type === "request_result") void qc.invalidateQueries({ queryKey: keys.event(eventId) });
  });
  const run = useMemo(() => deriveRun(log), [log]);
  const active = !!runId && !run.finished;

  const start = useMutation({
    mutationFn: async (message: string) => unwrap(await api.POST("/agent/runs", { body: { event_id: eventId, message } })),
    onSuccess: (r) => onRun(r.id),
  });
  const say = useMutation({
    mutationFn: async (text: string) =>
      unwrap(await api.POST("/agent/runs/{runID}/messages", { params: { path: { runID: runId! } }, body: { text } })),
  });
  const cancel = useMutation({
    mutationFn: async () => unwrap(await api.POST("/agent/runs/{runID}/cancel", { params: { path: { runID: runId! } } })),
  });

  const bottom = useRef<HTMLDivElement>(null);
  useEffect(() => {
    bottom.current?.scrollIntoView({ block: "end" });
  }, [log.length]);

  if (!runId) return <StartRun pending={start.isPending} error={start.error} onStart={(m) => start.mutate(m)} />;

  return (
    <div className="grid gap-4 lg:grid-cols-[1fr_300px]">
    <div className="flex flex-col gap-3 rounded-2xl border bg-card p-4 shadow-xs">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="flex items-center gap-2 text-sm font-semibold">
          <span className="flex size-7 items-center justify-center rounded-full bg-gradient-to-br from-indigo-500 to-fuchsia-500 text-white">
            <Bot className="size-4" />
          </span>
          Assistant
        </span>
        <Badge variant={run.finished ? "secondary" : run.pending ? "warning" : "outline"}>{run.pending ? "awaiting your approval" : run.status}</Badge>
        <span className="flex items-center gap-1 text-muted-foreground">
          <span className={cn("size-2 rounded-full", conn === "live" ? "bg-emerald-500" : conn === "ended" ? "bg-slate-400" : "bg-amber-500")} />
          {conn}
        </span>
        <Button size="sm" variant="outline" className="ml-auto" onClick={() => onRun(undefined)}>
          <Sparkles className="size-4" /> New request
        </Button>
      </div>

      <div className="flex max-h-[62vh] min-h-64 flex-col gap-3 overflow-auto rounded-xl bg-muted/40 p-4">
        {log.map((e) => (
          <LogEntry key={e.seq} e={e} log={log} />
        ))}
        {run.pending && <ApprovalCard key={run.pending.proposal_id} runId={runId} proposal={run.pending} />}
        {active && !run.pending && (
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <Loader2 className="size-3 animate-spin" /> working…
          </div>
        )}
        <div ref={bottom} />
      </div>

      {active && (
        <Interrupt
          busy={say.isPending}
          error={say.error ?? cancel.error}
          onSend={(t) => say.mutate(t)}
          onStop={() => cancel.mutate()}
          hasPending={!!run.pending}
        />
      )}
    </div>
    <HowItWorks />
    </div>
  );
}

function HowItWorks() {
  const rows = [
    { icon: Eye, title: "Reads freely", body: "Looks up sessions and rooms straight away; every call and its answer is shown." },
    { icon: ShieldCheck, title: "Asks before writing", body: "Each change waits for you, showing exactly what will be sent. Deletes need you to type a word." },
    { icon: Hand, title: "You stay in charge", body: "Deny with a reason, change your mind mid-way (“use Room B”), or stop it." },
    { icon: ShieldAlert, title: "Acts as you", body: "It uses your own sign-in, so it can only do what you can. Suspicious text in event data is flagged." },
  ];
  return (
    <aside className="flex flex-col gap-3 rounded-2xl border bg-card p-4 shadow-xs">
      <div className="text-sm font-semibold">How the assistant works</div>
      {rows.map((r) => (
        <div key={r.title} className="flex gap-3">
          <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-secondary text-secondary-foreground">
            <r.icon className="size-4" />
          </span>
          <div className="text-sm">
            <div className="font-medium">{r.title}</div>
            <div className="text-xs text-muted-foreground">{r.body}</div>
          </div>
        </div>
      ))}
    </aside>
  );
}

function StartRun({ onStart, pending, error }: { onStart: (m: string) => void; pending: boolean; error: Error | null }) {
  const [text, setText] = useState("");
  // Real sessions in the seeded "Spring Forward Summit (NYC)" (the seed is deterministic).
  const examples = [
    "move Room A: Q&A to 16:00",
    "move Room A: Keynote from 2026-03-07 14:30 to 16:00 in Room B",
    "move Room A: Q&A to 15:00 and shift everything after it",
    "delete Room A: Q&A",
    "what's on 2026-03-07",
  ];
  return (
    <div className="grid gap-4 lg:grid-cols-[1fr_300px]">
      <form
        className="flex flex-col gap-4 rounded-2xl border bg-card p-6 shadow-xs"
        onSubmit={(e) => {
          e.preventDefault();
          if (text.trim()) onStart(text.trim());
        }}
      >
        <div className="flex items-center gap-3">
          <span className="flex size-11 items-center justify-center rounded-2xl bg-gradient-to-br from-indigo-500 to-fuchsia-500 text-white shadow">
            <Bot className="size-6" />
          </span>
          <div>
            <div className="text-lg font-semibold">What should I change?</div>
            <div className="text-sm text-muted-foreground">Describe it in plain words. Nothing changes until you approve it.</div>
          </div>
        </div>
        <div className="rounded-xl border bg-background focus-within:ring-2 focus-within:ring-ring">
          <Textarea
            className="min-h-24 border-0 focus-visible:ring-0"
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && text.trim()) onStart(text.trim());
            }}
            placeholder="e.g. move Room A: Q&A to 16:00"
            rows={3}
          />
          <div className="flex items-center justify-between border-t px-3 py-2">
            <span className="text-xs text-muted-foreground">⌘/Ctrl + Enter to send</span>
            <Button type="submit" size="sm" disabled={pending || !text.trim()}>
              {pending ? <Loader2 className="size-4 animate-spin" /> : <Send className="size-4" />} Start
            </Button>
          </div>
        </div>
        <div>
          <div className="mb-2 text-xs font-medium tracking-wide text-muted-foreground uppercase">Try one</div>
          <div className="flex flex-wrap gap-2">
            {examples.map((x) => (
              <button
                key={x}
                type="button"
                onClick={() => setText(x)}
                className="rounded-full border bg-background px-3 py-1 text-xs transition hover:border-primary/50 hover:bg-secondary"
              >
                {x}
              </button>
            ))}
          </div>
        </div>
        {error && <div className="rounded-md bg-red-50 px-3 py-2 text-sm text-red-700">{error.message}</div>}
        <p className="text-xs text-muted-foreground">
          Without an LLM key the server uses a deterministic planner that understands commands like the examples above.
        </p>
      </form>
      <HowItWorks />
    </div>
  );
}

function LogEntry({ e, log }: { e: AgentEvent; log: AgentEvent[] }) {
  const d = e.data as Record<string, any>;
  switch (e.type) {
    case "user_message":
      return (
        <div className="fade-up flex max-w-[80%] flex-col items-end self-end">
          {d.interrupt && <span className="mb-0.5 text-[10px] text-muted-foreground">sent mid-run</span>}
          <div className="rounded-2xl rounded-br-sm bg-primary px-4 py-2 text-sm text-primary-foreground shadow-sm">{d.text}</div>
        </div>
      );
    case "assistant":
      return (
        <div className="fade-up flex max-w-[85%] gap-2">
          <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full bg-gradient-to-br from-indigo-500 to-fuchsia-500 text-white">
            <Bot className="size-4" />
          </span>
          <div className="rounded-2xl rounded-tl-sm border bg-card px-4 py-2 text-sm whitespace-pre-wrap shadow-xs">{d.text}</div>
        </div>
      );
    case "tool_call": {
      const result = log.find((x) => x.type === "tool_result" && (x.data as any).call_id === d.call_id);
      return <ToolCall call={d} result={result?.data as any} />;
    }
    case "tool_result":
      return null; // shown with its call
    case "warning":
      return (
        <div className="flex gap-2 rounded-md border border-amber-300 bg-amber-50 px-2 py-1 text-xs text-amber-900">
          <ShieldAlert className="size-4 shrink-0" /> {d.text}
        </div>
      );
    case "approval_required":
      return <div className="text-xs text-muted-foreground">Proposed {(d.requests as unknown[]).length} change(s) for approval.</div>;
    case "decision":
      return (
        <div className={cn("text-xs", d.decision === "approved" ? "text-emerald-700" : "text-red-700")}>
          You {d.decision} the proposal{d.reason ? `: “${d.reason}”` : ""}.
        </div>
      );
    case "superseded":
      return <div className="text-xs text-muted-foreground">Pending proposal withdrawn: {d.reason}. Replanning…</div>;
    case "request_result":
      return (
        <div className={cn("font-mono text-xs", d.status >= 200 && d.status < 300 ? "text-emerald-700" : "text-red-700")}>
          → {d.status || "not sent"} {d.summary !== String(d.status) ? d.summary : ""}
          {d.status >= 400 && d.body && <Body text={d.body} />}
        </div>
      );
    case "status":
      return null;
    case "final":
      return (
        <div className="rounded-md border bg-muted px-3 py-2 text-sm">
          <div className="mb-1 flex items-center gap-2">
            <Badge variant={d.outcome === "completed" ? "success" : "warning"}>{d.outcome}</Badge>
            <span className="whitespace-pre-wrap">{d.text}</span>
          </div>
          <Outcome label="Applied" items={d.writes_applied} tone="text-emerald-800" />
          <Outcome label="Not applied" items={d.writes_not_applied} tone="text-red-800" />
        </div>
      );
  }
}

function Outcome({ label, items, tone }: { label: string; items: string[]; tone: string }) {
  if (!items?.length) return null;
  return (
    <div className={cn("text-xs", tone)}>
      <b>{label}:</b>
      <ul className="ml-4 list-disc">
        {items.map((x, i) => (
          <li key={i}>{x}</li>
        ))}
      </ul>
    </div>
  );
}

function ToolCall({ call, result }: { call: Record<string, any>; result?: Record<string, any> }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="rounded-md border px-2 py-1 font-mono text-xs">
      <button className="flex w-full items-center gap-2 text-left" onClick={() => setOpen(!open)}>
        <span className="text-blue-700">{call.name}</span>
        <span className="truncate text-muted-foreground">{JSON.stringify(call.input)}</span>
        <span className="ml-auto shrink-0">
          {result ? (
            <span className={result.status >= 400 || !result.status ? "text-red-700" : "text-emerald-700"}>
              {result.method} {result.status} · {result.summary}
            </span>
          ) : (
            <Loader2 className="size-3 animate-spin" />
          )}
        </span>
      </button>
      {open && result && (
        <div className="mt-1">
          <div className="text-muted-foreground">GET {result.path}</div>
          <Body text={result.body} />
        </div>
      )}
    </div>
  );
}

function Body({ text }: { text?: string }) {
  if (!text) return null;
  let pretty = text;
  try {
    pretty = JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    /* not JSON */
  }
  return <pre className="mt-1 max-h-60 overflow-auto rounded bg-muted p-2 text-[11px] whitespace-pre-wrap">{pretty}</pre>;
}

/**
 * The prompt shows the stored requests verbatim: method, path, headers and
 * body are exactly what the server will send if you approve, because the
 * server sends those stored bytes, not a re-generation.
 */
function ApprovalCard({ runId, proposal }: { runId: string; proposal: AgentProposal & { seq: number } }) {
  const [reason, setReason] = useState("");
  const [confirm, setConfirm] = useState("");
  const toast = useToast();
  const decide = useMutation({
    mutationFn: async (decision: "approve" | "deny") =>
      unwrap(
        await api.POST("/agent/runs/{runID}/decisions", {
          params: { path: { runID: runId } },
          body: { proposal_id: proposal.proposal_id, decision, reason: reason || null, confirm: confirm || null },
        }),
      ),
    onSuccess: (_, decision) =>
      toast(decision === "approve" ? { tone: "success", title: "Approved", body: "Sending the change now." } : { tone: "info", title: "Denied", body: "The assistant will replan or ask." }),
  });
  const needConfirm = proposal.destructive;
  const err = decide.error instanceof ApiError ? decide.error : null;
  return (
    <div className={cn("rounded-lg border-2 p-3", needConfirm ? "border-red-400 bg-red-50/50" : "border-amber-400 bg-amber-50/50")}>
      <div className="mb-2 flex items-center gap-2 text-sm font-semibold">
        <AlertTriangle className="size-4" />
        {proposal.requests.length > 1 ? `Approve all ${proposal.requests.length} changes? None is sent until you approve.` : "Approve this change?"}
      </div>
      <ol className="flex flex-col gap-2">
        {proposal.requests.map((r, i) => (
          <li key={r.call_id} className="rounded border bg-background p-2">
            <div className="text-sm">
              {i + 1}. {r.summary}
            </div>
            <div className="mt-1 font-mono text-xs">
              <span className={cn("font-bold", r.method === "DELETE" ? "text-red-700" : "text-blue-700")}>{r.method}</span> /api{r.path}
            </div>
            {r.headers &&
              Object.entries(r.headers).map(([k, v]) => (
                <div key={k} className="font-mono text-xs text-muted-foreground">
                  {k}: {v}
                </div>
              ))}
            {r.body && <pre className="mt-1 rounded bg-muted p-1.5 font-mono text-[11px]">{JSON.stringify(r.body, null, 2)}</pre>}
          </li>
        ))}
      </ol>
      <div className="mt-3 flex flex-wrap items-center gap-2">
        {needConfirm && (
          <Input
            className="h-8 w-56"
            placeholder={`type "${proposal.confirm_phrase}" to confirm`}
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
          />
        )}
        <Button
          size="sm"
          variant={needConfirm ? "destructive" : "default"}
          disabled={decide.isPending || (needConfirm && confirm.trim().toLowerCase() !== proposal.confirm_phrase)}
          onClick={() => decide.mutate("approve")}
        >
          <Check className="size-4" /> Approve{proposal.requests.length > 1 ? " all" : ""}
        </Button>
        <Input className="h-8 w-56" placeholder="reason (optional)" value={reason} onChange={(e) => setReason(e.target.value)} />
        <Button size="sm" variant="outline" disabled={decide.isPending} onClick={() => decide.mutate("deny")}>
          <X className="size-4" /> Deny
        </Button>
        {decide.isPending && <Loader2 className="size-4 animate-spin" />}
      </div>
      {err && (
        <div className="mt-2 text-xs text-red-700">
          {err.problem.code === "not_pending" ? "This proposal is no longer pending (it was superseded or already decided)." : err.message}
        </div>
      )}
    </div>
  );
}

function Interrupt({
  onSend,
  onStop,
  busy,
  error,
  hasPending,
}: {
  onSend: (t: string) => void;
  onStop: () => void;
  busy: boolean;
  error: Error | null;
  hasPending: boolean;
}) {
  const [text, setText] = useState("");
  return (
    <form
      className="flex flex-col gap-1"
      onSubmit={(e) => {
        e.preventDefault();
        if (!text.trim()) return;
        onSend(text.trim());
        setText("");
      }}
    >
      <div className="flex gap-2">
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={hasPending ? "Change of plan? e.g. “wait, use Room B” (withdraws the pending proposal)" : "Steer the agent mid-run…"}
        />
        <Button type="submit" variant="secondary" disabled={busy || !text.trim()}>
          <Send className="size-4" /> Send
        </Button>
        <Button type="button" variant="outline" onClick={onStop}>
          <CircleStop className="size-4" /> Stop
        </Button>
      </div>
      {error && <div className="text-xs text-red-700">{error.message}</div>}
    </form>
  );
}
