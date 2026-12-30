import type { AgentEvent, AgentProposal } from "@/api/client";

// The run's state on the client is derived only from the server's log. There
// is no client-side "awaiting approval" flag to get out of sync: reload the
// page, open the run in a second tab, or reconnect after a network drop, and
// the same log produces the same prompt.

/** Incremental parser for text/event-stream. Feed it chunks; it returns whole events. */
export function sseParser() {
  let buf = "";
  return (chunk: string): { id?: string; event?: string; data: string }[] => {
    buf += chunk.replace(/\r\n/g, "\n");
    const out: { id?: string; event?: string; data: string }[] = [];
    let i: number;
    while ((i = buf.indexOf("\n\n")) >= 0) {
      const block = buf.slice(0, i);
      buf = buf.slice(i + 2);
      let id: string | undefined;
      let event: string | undefined;
      const data: string[] = [];
      for (const line of block.split("\n")) {
        if (!line || line.startsWith(":")) continue;
        const c = line.indexOf(":");
        const field = c < 0 ? line : line.slice(0, c);
        const value = c < 0 ? "" : line.slice(c + 1).replace(/^ /, "");
        if (field === "id") id = value;
        else if (field === "event") event = value;
        else if (field === "data") data.push(value);
      }
      if (id !== undefined || event !== undefined || data.length) out.push({ id, event, data: data.join("\n") });
    }
    return out;
  };
}

/** Merge new events into a seq-ordered log, ignoring duplicates (reconnects replay). */
export function mergeLog(log: AgentEvent[], incoming: AgentEvent[]): AgentEvent[] {
  if (!incoming.length) return log;
  const seen = new Set(log.map((e) => e.seq));
  const add = incoming.filter((e) => !seen.has(e.seq));
  if (!add.length) return log;
  return [...log, ...add].sort((a, b) => a.seq - b.seq);
}

export type RunView = {
  status: string;
  pending?: AgentProposal & { seq: number };
  finished: boolean;
  lastSeq: number;
  appliedWrites: number;
};

export function deriveRun(log: AgentEvent[]): RunView {
  let status = "running";
  let pending: RunView["pending"];
  let finished = false;
  let appliedWrites = 0;
  for (const e of log) {
    const d = e.data as Record<string, unknown>;
    switch (e.type) {
      case "status":
        status = String(d.status);
        break;
      case "approval_required":
        pending = { ...(d as unknown as AgentProposal), seq: e.seq };
        break;
      case "decision":
      case "superseded":
        if (pending && d.proposal_id === pending.proposal_id) pending = undefined;
        break;
      case "request_result":
        if (typeof d.status === "number" && d.status >= 200 && d.status < 300) appliedWrites++;
        break;
      case "final":
        finished = true;
        pending = undefined;
        break;
    }
  }
  return { status, pending, finished, lastSeq: log.at(-1)?.seq ?? 0, appliedWrites };
}
