import { useMemo } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { History as HistoryIcon, Loader2, Minus, Pencil, Plus } from "lucide-react";
import { api, unwrap, type Event } from "@/api/client";
import { Avatar } from "@/components/art";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { can } from "@/lib/perms";
import { useMembers } from "./People";

const NOISE = new Set(["version", "updated_at", "created_at", "during"]);

function changes(before: Record<string, unknown> | null, after: Record<string, unknown> | null) {
  const keys = new Set([...Object.keys(before ?? {}), ...Object.keys(after ?? {})]);
  const out: { field: string; from: unknown; to: unknown }[] = [];
  for (const k of keys) {
    if (NOISE.has(k)) continue;
    const a = before?.[k];
    const b = after?.[k];
    if (JSON.stringify(a) !== JSON.stringify(b)) out.push({ field: k, from: a, to: b });
  }
  return out;
}

const show = (v: unknown) => (v === null || v === undefined ? "—" : typeof v === "string" ? v : JSON.stringify(v));

/** The append-only audit log: who changed what, before and after. */
export function HistoryPage({ event }: { event: Event }) {
  const q = useInfiniteQuery({
    queryKey: ["event", event.id, "audit"],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) =>
      unwrap(await api.GET("/events/{eventID}/audit", { params: { path: { eventID: event.id }, query: { limit: 50, cursor: pageParam } } })),
    getNextPageParam: (p) => p.next_cursor ?? undefined,
  });
  const members = useMembers(event.id, can(event, "member.read"));
  const names = useMemo(() => {
    const m = new Map<string, string>();
    members.data?.pages.forEach((p) => p.items.forEach((x) => m.set(x.id, x.display_name)));
    return m;
  }, [members.data]);
  const entries = q.data?.pages.flatMap((p) => p.items) ?? [];

  return (
    <section className="flex flex-col gap-3 rounded-2xl border bg-card p-5 shadow-xs">
      <div>
        <h2 className="flex items-center gap-2 font-semibold">
          <HistoryIcon className="size-5 text-primary" /> History
        </h2>
        <p className="text-sm text-muted-foreground">Every change to this event, newest first. The log is append-only: the database refuses edits and deletes to it.</p>
      </div>
      {q.isPending && <Loader2 className="size-5 animate-spin" />}
      <ol className="flex flex-col">
        {entries.map((e) => {
          const who = e.actor_id ? (names.get(e.actor_id) ?? "Someone") : "System (seed)";
          const diff = e.action === "update" ? changes(e.before, e.after) : [];
          const row = (e.after ?? e.before) as Record<string, unknown> | null;
          const person = typeof row?.user_id === "string" ? names.get(row.user_id) : undefined;
          const label = person
            ? `${person}${row?.role ? ` (${show(row.role)})` : ""}`
            : show(row?.title ?? row?.name ?? row?.email ?? e.entity_id.slice(0, 8));
          const Icon = e.action === "insert" ? Plus : e.action === "delete" ? Minus : Pencil;
          return (
            <li key={e.id} className="relative flex gap-3 border-l pb-4 pl-5 last:pb-0">
              <span
                className={cn(
                  "absolute top-0 -left-3 flex size-6 items-center justify-center rounded-full ring-4 ring-card",
                  e.action === "insert" ? "bg-emerald-100 text-emerald-700" : e.action === "delete" ? "bg-red-100 text-red-700" : "bg-indigo-100 text-indigo-700",
                )}
              >
                <Icon className="size-3.5" />
              </span>
              <div className="min-w-0 flex-1 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  <Avatar name={who} className="size-6 text-[9px]" />
                  <b>{who}</b>
                  <span className="text-muted-foreground">
                    {e.action === "insert" ? "created" : e.action === "delete" ? "deleted" : "changed"} {e.entity.replace(/_/g, " ").replace(/s$/, "")}
                  </span>
                  <span className="truncate font-medium">{label}</span>
                  <span className="ml-auto text-xs text-muted-foreground">{new Date(e.at).toLocaleString()}</span>
                </div>
                {diff.length > 0 && (
                  <div className="mt-1 flex flex-col gap-0.5 rounded-lg bg-muted/60 p-2 font-mono text-xs">
                    {diff.slice(0, 6).map((d) => (
                      <div key={d.field} className="truncate">
                        <span className="text-muted-foreground">{d.field}:</span> <span className="text-red-700 line-through">{show(d.from)}</span> →{" "}
                        <span className="text-emerald-700">{show(d.to)}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </li>
          );
        })}
      </ol>
      {q.hasNextPage && (
        <Button variant="outline" size="sm" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
          {q.isFetchingNextPage && <Loader2 className="size-4 animate-spin" />} Older changes
        </Button>
      )}
    </section>
  );
}
