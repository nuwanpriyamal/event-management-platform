import { useEffect, useMemo, useReducer, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ArrowRight, Loader2, Pencil, Repeat, Undo2 } from "lucide-react";
import { SessionDialog } from "./AddSession";
import { hueOf } from "@/components/art";
import { useToast } from "@/components/toast";
import { api, etagOf, unwrap, ApiError, type Event, type Room, type Session } from "@/api/client";
import { keys } from "@/api/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { addDays, dateOf, dayLabel, fmtHM, minutesOf, wallAt, type Wall } from "@/lib/time";
import {
  NO_ROOM,
  dependencyEdges,
  draftsReducer,
  durationOf,
  hourWindow,
  lanesFor,
  overlay,
  predictConflicts,
  type Draft,
  type Item,
  type Target,
} from "./model";

const HOUR_PX = 52;
const LANE_W = 104;
const SNAP = 15;
const GUTTER = 52;

type Props = {
  event: Event;
  rooms: Room[];
  sessions: Session[];
  monday: string;
  weekKey: readonly unknown[];
  canEdit: boolean;
};

type Drag = {
  item: Item;
  grabY: number; // pointer offset from the card top, in px
  startX: number;
  startY: number;
  moved: boolean;
  ghost?: { day: number; lane: number; start: Wall; end: Wall };
};

export function ScheduleWeek({ event, rooms, sessions, monday, weekKey, canEdit }: Props) {
  const qc = useQueryClient();
  const toast = useToast();
  const roomHue = (roomId: string) => (roomId === NO_ROOM ? -1 : hueOf(roomId));
  const [drafts, dispatch] = useReducer(draftsReducer, {});
  const [drag, setDrag] = useState<Drag | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [editing, setEditing] = useState<Session | null>(null);
  const gridRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);

  const days = useMemo(() => Array.from({ length: 7 }, (_, i) => addDays(monday, i)), [monday]);
  const items = useMemo(() => overlay(sessions, drafts).filter((i) => days.includes(dateOf(i.start))), [sessions, drafts, days]);
  const lanes = useMemo(() => lanesFor(rooms, items), [rooms, items]);
  const [lo, hi] = useMemo(() => hourWindow(items, days), [items, days]);
  const dayW = Math.max(1, lanes.length) * LANE_W;
  const height = ((hi - lo) / 60) * HOUR_PX;

  // A week of several rooms is wider than the screen: open at the first day that has sessions.
  const firstDay = days.findIndex((d) => items.some((i) => dateOf(i.start) === d));
  useEffect(() => {
    if (scrollRef.current && firstDay > 0) scrollRef.current.scrollLeft = firstDay * dayW;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [monday, firstDay > 0]);

  const pos = (i: { start: Wall; end: Wall; roomId: string }) => {
    const day = days.indexOf(dateOf(i.start));
    const lane = Math.max(0, lanes.findIndex((l) => l.id === i.roomId));
    const top = ((minutesOf(i.start) - lo) / 60) * HOUR_PX;
    const endMin = dateOf(i.end) === dateOf(i.start) ? minutesOf(i.end) : 24 * 60;
    return { left: day * dayW + lane * LANE_W, top, height: Math.max(14, ((endMin - minutesOf(i.start)) / 60) * HOUR_PX), width: LANE_W };
  };

  // -------------------------------------------------------------------------
  // Saving: PATCH with If-Match from the version on screen. The server is the
  // judge; the draft overlay shows the move until it answers.
  // -------------------------------------------------------------------------
  const move = useMutation({
    mutationFn: async ({ session, target }: { session: Session; target: Target }) =>
      unwrap(
        await api.PATCH("/events/{eventID}/sessions/{sessionID}", {
          params: { path: { eventID: event.id, sessionID: session.id }, header: { "If-Match": etagOf(session.version) } },
          body: { local_start: target.local_start, local_end: target.local_end, room_id: target.room_id },
        }),
      ),
    onMutate: ({ session, target }) => dispatch({ type: "start", session, target }),
    onSuccess: (saved) => {
      // Put the confirmed row into the cache first so there is no flicker,
      // then refetch: other weeks and other people's changes may be affected.
      qc.setQueryData<Session[]>(weekKey, (old) => old?.map((s) => (s.id === saved.id ? saved : s)));
      dispatch({ type: "saved", sessionId: saved.id });
      toast({
        tone: "success",
        title: "Session moved",
        body: `${saved.title} · ${saved.starts_at_local.slice(0, 16).replace("T", " ")}${saved.room_id ? " · " + (rooms.find((r) => r.id === saved.room_id)?.name ?? "") : ""}`,
      });
    },
    onError: (err, { session }) => {
      const e = err instanceof ApiError ? err : new ApiError(0, { type: "about:blank", title: String(err), status: 0, code: "network" });
      dispatch({ type: "failed", sessionId: session.id, error: e });
      toast({ tone: "error", title: "Not saved", body: e.problem.detail ?? e.problem.title });
      const current = (e.problem.details as { current?: Session } | undefined)?.current;
      if (e.status === 412 && current) {
        // Someone else's edit is the truth now; show it rather than our stale copy.
        qc.setQueryData<Session[]>(weekKey, (old) => old?.map((s) => (s.id === current.id ? current : s)));
      }
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.sessions(event.id) }),
  });

  const commit = (session: Session, target: Target) => move.mutate({ session, target });
  const latest = (id: string) => sessions.find((s) => s.id === id);

  // -------------------------------------------------------------------------
  // Pointer drag, snapped to 15 minutes, with live conflict prediction.
  // -------------------------------------------------------------------------
  const toGrid = (clientX: number, clientY: number) => {
    const r = gridRef.current!.getBoundingClientRect();
    return { x: clientX - r.left, y: clientY - r.top };
  };

  const onPointerDown = (e: React.PointerEvent, item: Item) => {
    if (item.state === "rejected-ghost") return;
    const card = (e.currentTarget as HTMLElement).getBoundingClientRect();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    setDrag({ item, grabY: e.clientY - card.top, startX: e.clientX, startY: e.clientY, moved: false });
  };

  const onPointerMove = (e: React.PointerEvent) => {
    if (!drag || !canEdit || drag.item.state === "saving") return;
    if (!drag.moved && Math.hypot(e.clientX - drag.startX, e.clientY - drag.startY) < 4) return;
    const { x, y } = toGrid(e.clientX, e.clientY);
    const day = Math.min(6, Math.max(0, Math.floor(x / dayW)));
    const lane = Math.min(lanes.length - 1, Math.max(0, Math.floor((x - day * dayW) / LANE_W)));
    const dur = durationOf(drag.item);
    let startMin = lo + Math.round((((y - drag.grabY) / HOUR_PX) * 60) / SNAP) * SNAP;
    startMin = Math.max(0, Math.min(24 * 60 - SNAP, startMin));
    const date = days[day]!;
    setDrag({ ...drag, moved: true, ghost: { day, lane, start: wallAt(date, startMin), end: wallAt(date, startMin + dur) } });
  };

  const onPointerUp = () => {
    if (!drag) return;
    const { item, ghost, moved } = drag;
    setDrag(null);
    if (!moved || !ghost) {
      setSelected(item.session.id);
      return;
    }
    const roomId = lanes[ghost.lane]!.id;
    if (ghost.start === item.start && roomId === item.roomId) return;
    commit(item.session, { local_start: ghost.start, local_end: ghost.end, room_id: roomId === NO_ROOM ? null : roomId });
  };

  const ghostPrediction = drag?.ghost
    ? predictConflicts(items, drag.item.session, { start: drag.ghost.start, end: drag.ghost.end, roomId: lanes[drag.ghost.lane]!.id })
    : [];

  const edges = useMemo(() => dependencyEdges(items), [items]);
  const violated = edges.filter((e) => e.violated);
  const rejected = Object.values(drafts).filter((d) => d.status === "rejected");
  const selectedItem = items.find((i) => i.session.id === selected && i.state !== "rejected-ghost");

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span>
          Times are wall-clock in <b className="text-foreground">{event.timezone}</b> (the event's zone), whatever yours is.
        </span>
        <Legend />
        {violated.length > 0 && <Badge variant="destructive">{violated.length} dependency violation{violated.length > 1 ? "s" : ""}</Badge>}
        {move.isPending && (
          <Badge variant="secondary">
            <Loader2 className="mr-1 size-3 animate-spin" /> saving
          </Badge>
        )}
      </div>

      {rejected.map((d) => (
        <RejectionBar
          key={d.sessionId}
          draft={d}
          rooms={rooms}
          onRetry={(target) => {
            const s = latest(d.sessionId);
            if (s) commit(s, target);
          }}
          onDiscard={() => dispatch({ type: "discard", sessionId: d.sessionId })}
        />
      ))}

      <div ref={scrollRef} className="overflow-auto rounded-lg border" style={{ maxHeight: "70vh" }}>
        <div style={{ width: GUTTER + 7 * dayW }}>
          {/* Day and room headers */}
          <div className="sticky top-0 z-20 flex border-b bg-background">
            <div style={{ width: GUTTER }} className="sticky left-0 z-30 shrink-0 bg-background" />
            {days.map((d) => (
              <div key={d} style={{ width: dayW }} className="shrink-0 border-l">
                <div className="flex items-center gap-1 px-2 py-1 text-xs font-semibold">
                  {dayLabel(d)}
                  <DstBadge date={d} tz={event.timezone} />
                </div>
                <div className="flex">
                  {lanes.map((l) => (
                    <div key={l.id} style={{ width: LANE_W }} className="flex items-center gap-1 truncate border-t px-1.5 py-1 text-[10px] text-muted-foreground">
                      <span
                        className="size-2 shrink-0 rounded-full"
                        style={{ background: roomHue(l.id) < 0 ? "#94a3b8" : `hsl(${roomHue(l.id)} 65% 55%)` }}
                      />
                      {l.name}
                    </div>
                  ))}
                </div>
              </div>
            ))}
          </div>

          <div className="flex">
            {/* Hour gutter */}
            <div style={{ width: GUTTER, height }} className="sticky left-0 z-20 shrink-0 bg-background">
              {Array.from({ length: (hi - lo) / 60 }, (_, h) => (
                <div key={h} className="absolute right-1 text-[10px] text-muted-foreground" style={{ top: h * HOUR_PX - 6 }}>
                  {fmtHM(lo + h * 60)}
                </div>
              ))}
            </div>

            <div
              ref={gridRef}
              className="relative select-none"
              style={{ width: 7 * dayW, height }}
              onPointerMove={onPointerMove}
              onPointerUp={onPointerUp}
              onPointerCancel={() => setDrag(null)}
            >
              {/* Grid lines */}
              {Array.from({ length: (hi - lo) / 60 }, (_, h) => (
                <div key={h} className="absolute inset-x-0 border-t border-dashed border-border/70" style={{ top: h * HOUR_PX }} />
              ))}
              {days.map((d, di) =>
                lanes.map((l, li) => (
                  <div
                    key={d + l.id}
                    className={cn("absolute top-0 bottom-0", li === 0 ? "border-l border-border" : "border-l border-border/40")}
                    style={{ left: di * dayW + li * LANE_W }}
                  />
                )),
              )}

              {/* Sessions */}
              {items.map((it) => (
                <SessionCard
                  key={it.session.id + it.state}
                  item={it}
                  style={pos(it)}
                  dragging={drag?.item.session.id === it.session.id && !!drag.ghost}
                  selected={selected === it.session.id}
                  violated={violated.some((e) => e.to.session.id === it.session.id && it.state !== "rejected-ghost")}
                  canEdit={canEdit}
                  hue={roomHue(it.roomId)}
                  onPointerDown={(e) => onPointerDown(e, it)}
                  onDoubleClick={canEdit && it.state === "saved" ? () => setEditing(it.session) : undefined}
                />
              ))}

              {/* Drag ghost with predicted conflicts */}
              {drag?.ghost && (
                <div
                  className={cn(
                    "pointer-events-none absolute z-30 rounded-md border-2 border-dashed p-1 text-[11px]",
                    ghostPrediction.length ? "border-red-500 bg-red-50/90" : "border-blue-500 bg-blue-50/90",
                  )}
                  style={pos({ start: drag.ghost.start, end: drag.ghost.end, roomId: lanes[drag.ghost.lane]!.id })}
                >
                  <div className="font-medium">
                    {drag.ghost.start.slice(11)}–{drag.ghost.end.slice(11)}
                  </div>
                  {ghostPrediction.map((p) => (
                    <div key={p.session.id} className="text-red-700">
                      {p.why === "room" ? "Room busy" : "Speaker busy"}: {p.session.title}
                    </div>
                  ))}
                </div>
              )}

              {/* Dependency arrows */}
              <svg className="pointer-events-none absolute inset-0 z-10" width={7 * dayW} height={height}>
                <defs>
                  {["ok", "bad"].map((k) => (
                    <marker key={k} id={`arrow-${k}`} viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                      <path d="M 0 0 L 10 5 L 0 10 z" fill={k === "ok" ? "#64748b" : "#dc2626"} />
                    </marker>
                  ))}
                </defs>
                {edges.map((e) => {
                  const a = pos(e.from);
                  const b = pos(e.to);
                  const x1 = a.left + a.width / 2;
                  const y1 = a.top + a.height;
                  const x2 = b.left + b.width / 2;
                  const y2 = b.top;
                  const mid = (y1 + y2) / 2;
                  return (
                    <path
                      key={e.from.session.id + e.to.session.id}
                      d={`M ${x1} ${y1} C ${x1} ${mid}, ${x2} ${mid}, ${x2} ${y2}`}
                      fill="none"
                      stroke={e.violated ? "#dc2626" : "#64748b"}
                      strokeWidth={e.violated ? 2 : 1.25}
                      strokeDasharray={e.violated ? "4 3" : undefined}
                      markerEnd={`url(#arrow-${e.violated ? "bad" : "ok"})`}
                    />
                  );
                })}
              </svg>
            </div>
          </div>
        </div>
      </div>

      {selectedItem && (
        <Details
          item={selectedItem}
          items={items}
          event={event}
          rooms={rooms}
          onClose={() => setSelected(null)}
          onEdit={canEdit ? () => setEditing(selectedItem.session) : undefined}
        />
      )}
      {editing && (
        <SessionDialog
          event={event}
          rooms={rooms}
          sessions={sessions}
          session={latest(editing.id) ?? editing}
          defaultDate={monday}
          onClose={() => {
            setEditing(null);
            setSelected(null);
          }}
        />
      )}
    </div>
  );
}

function SessionCard({
  item,
  style,
  dragging,
  selected,
  violated,
  canEdit,
  hue,
  onPointerDown,
  onDoubleClick,
}: {
  item: Item;
  style: React.CSSProperties;
  dragging: boolean;
  selected: boolean;
  violated: boolean;
  canEdit: boolean;
  hue: number;
  onPointerDown: (e: React.PointerEvent) => void;
  onDoubleClick?: () => void;
}) {
  const ghost = item.state === "rejected-ghost";
  const saved = item.state === "saved";
  // Each room has its own color, so a glance shows which room a session is in.
  const tint =
    saved && hue >= 0
      ? { background: `hsl(${hue} 90% 96%)`, borderColor: `hsl(${hue} 55% 80%)`, borderLeft: `3px solid hsl(${hue} 60% 52%)`, color: `hsl(${hue} 45% 22%)` }
      : saved
        ? { background: "#f1f5f9", borderColor: "#cbd5e1", borderLeft: "3px solid #94a3b8", color: "#1e293b" }
        : {};
  return (
    <div
      onPointerDown={onPointerDown}
      onDoubleClick={onDoubleClick}
      title={item.session.title}
      className={cn(
        "absolute z-[15] overflow-hidden rounded-lg border px-1.5 py-1 text-[11px] leading-tight shadow-xs transition-shadow",
        saved && canEdit && "cursor-grab hover:shadow-md active:cursor-grabbing",
        item.state === "saving" && "border-2 border-dashed border-blue-500 bg-blue-50 text-blue-950",
        ghost && "pointer-events-none border-2 border-dashed border-red-500 bg-red-50/80 text-red-950 opacity-90",
        violated && "ring-2 ring-red-500",
        selected && "ring-2 ring-primary",
        dragging && "opacity-40",
      )}
      style={{ ...style, ...tint }}
    >
      <div className="flex items-center gap-1 truncate font-semibold">
        {item.session.series_id && <Repeat className="size-3 shrink-0 opacity-70" aria-label="recurring" />}
        <span className="truncate">{item.session.title}</span>
      </div>
      <div className="opacity-70">
        {item.start.slice(11)}–{item.end.slice(11)}
        {item.state === "saving" && " · saving…"}
        {ghost && " · rejected"}
      </div>
    </div>
  );
}

function RejectionBar({ draft, rooms, onRetry, onDiscard }: { draft: Draft; rooms: Room[]; onRetry: (t: Target) => void; onDiscard: () => void }) {
  const r = draft.rejection!;
  const roomName = (id: string | null) => (id ? (rooms.find((x) => x.id === id)?.name ?? "?") : "no room");
  const when = `${draft.target.local_start.replace("T", " ")}–${draft.target.local_end.slice(11)} in ${roomName(draft.target.room_id)}`;
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-md border border-red-300 bg-red-50 px-3 py-2 text-sm">
      <AlertTriangle className="size-4 text-red-600" />
      <span>
        Not saved: moving <b>{draft.title}</b> to {when}. <span className="text-red-800">{r.message}</span>
      </span>
      {(r.kind === "room_conflict" || r.kind === "speaker_conflict") && r.conflicts.length > 0 && (
        <span className="text-xs text-muted-foreground">In the way: {r.conflicts.map((c) => c.title).join(", ")}</span>
      )}
      <span className="ml-auto flex flex-wrap gap-1">
        {r.kind === "room_conflict" &&
          r.freeRooms.slice(0, 3).map((room) => (
            <Button key={room.id} size="xs" onClick={() => onRetry({ ...draft.target, room_id: room.id })}>
              Use {room.name} (free) <ArrowRight className="size-3" />
            </Button>
          ))}
        {r.kind === "stale" && (
          <>
            <span className="text-xs">
              Now: “{r.current.title}” {r.current.starts_at_local.slice(0, 16).replace("T", " ")} in {roomName(r.current.room_id)} (v{r.current.version})
            </span>
            <Button size="xs" onClick={() => onRetry(draft.target)}>
              Re-apply my move on their version
            </Button>
          </>
        )}
        {(r.kind === "other" || r.kind === "time") && (
          <Button size="xs" variant="outline" onClick={() => onRetry(draft.target)}>
            Try again
          </Button>
        )}
        <Button size="xs" variant="ghost" onClick={onDiscard}>
          <Undo2 className="size-3" /> Discard
        </Button>
      </span>
    </div>
  );
}

function Details({
  item,
  items,
  event,
  rooms,
  onClose,
  onEdit,
}: {
  item: Item;
  items: Item[];
  event: Event;
  rooms: Room[];
  onClose: () => void;
  onEdit?: () => void;
}) {
  const s = item.session;
  const title = (id: string) => items.find((i) => i.session.id === id)?.session.title ?? "(another week)";
  const dependents = items.filter((i) => i.state !== "rejected-ghost" && i.session.depends_on.includes(s.id));
  return (
    <div className="rounded-lg border p-3 text-sm">
      <div className="flex items-start justify-between">
        <div>
          <div className="font-semibold">{s.title}</div>
          <div className="text-muted-foreground">
            {s.starts_at_local.slice(0, 16).replace("T", " ")} – {s.ends_at_local.slice(11, 16)} ({event.timezone}, UTC{s.starts_at_local.slice(19)}) ·{" "}
            {rooms.find((r) => r.id === s.room_id)?.name ?? "no room"} · v{s.version}
            {s.series_id && " · part of a recurring series"}
          </div>
        </div>
        <span className="flex gap-1">
          {onEdit && (
            <Button size="xs" onClick={onEdit}>
              <Pencil className="size-3" /> Edit or delete
            </Button>
          )}
          <Button size="xs" variant="ghost" onClick={onClose}>
            Close
          </Button>
        </span>
      </div>
      {s.description && <p className="mt-1 whitespace-pre-wrap text-muted-foreground">{s.description}</p>}
      <div className="mt-2 grid gap-1 text-xs sm:grid-cols-2">
        <div>
          <b>After:</b> {s.depends_on.length ? s.depends_on.map(title).join(", ") : "—"}
        </div>
        <div>
          <b>Before:</b> {dependents.length ? dependents.map((d) => d.session.title).join(", ") : "—"}
        </div>
      </div>
    </div>
  );
}

function Legend() {
  return (
    <span className="flex flex-wrap items-center gap-2">
      <span className="rounded border-2 border-dashed border-blue-500 bg-blue-50 px-1">saving</span>
      <span className="rounded border-2 border-dashed border-red-500 bg-red-50 px-1">rejected attempt</span>
      <span className="rounded px-1 ring-2 ring-red-500">starts before a prerequisite ends</span>
      <span className="flex items-center gap-1 rounded bg-muted px-1">
        <Repeat className="size-3" /> recurring
      </span>
      <span>drag to move · click for details · double-click to edit</span>
    </span>
  );
}

/** Marks days on which the event's zone changes its UTC offset. */
function DstBadge({ date, tz }: { date: string; tz: string }) {
  const off = (iso: string) =>
    new Intl.DateTimeFormat("en-US", { timeZone: tz, timeZoneName: "longOffset" }).formatToParts(new Date(iso)).find((p) => p.type === "timeZoneName")?.value;
  const minutes = (o?: string) => {
    const m = /GMT([+-])(\d{2}):(\d{2})/.exec(o ?? "");
    return m ? (m[1] === "-" ? -1 : 1) * (Number(m[2]) * 60 + Number(m[3])) : 0;
  };
  // Local midnight of `d` as an instant: UTC midnight shifted back by the zone's offset.
  const localMidnight = (d: string) => new Date(Date.parse(d + "T00:00:00Z") - minutes(off(d + "T00:00:00Z")) * 60_000).toISOString();
  const a = off(localMidnight(date));
  const b = off(localMidnight(addDays(date, 1)));
  if (a === b) return null;
  return (
    <Badge variant="warning" title={`${a} → ${b}`}>
      clocks change
    </Badge>
  );
}
