import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, Loader2, Plus, RefreshCw, Save, Trash2, X } from "lucide-react";
import { api, etagOf, unwrap, ApiError, type Event, type Room, type ScheduleConflictDetails, type Session, type VersionMismatchDetails } from "@/api/client";
import { keys } from "@/api/queries";
import { Button } from "@/components/ui/button";
import { Input, Select, Textarea } from "@/components/ui/input";
import { useToast } from "@/components/toast";
import { addDays, dateOf, minutesOf, wallAt, wallDiff, wallOf } from "@/lib/time";

const DURATIONS = [15, 30, 45, 60, 75, 90, 120, 180, 240];

/** Days of the event, in its local calendar. */
function eventDays(e: Event): string[] {
  const out: string[] = [];
  for (let d = dateOf(e.starts_at_local); d <= dateOf(e.ends_at_local) && out.length < 60; d = addDays(d, 1)) out.push(d);
  return out;
}

export function AddSessionButton({ event, rooms, defaultDate, sessions }: { event: Event; rooms: Room[]; defaultDate: string; sessions: Session[] }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button size="sm" onClick={() => setOpen(true)}>
        <Plus className="size-4" /> Add session
      </Button>
      {open && <SessionDialog event={event} rooms={rooms} defaultDate={defaultDate} sessions={sessions} onClose={() => setOpen(false)} />}
    </>
  );
}

/**
 * Add a session, or edit one when `session` is given. Editing sends only the
 * fields that changed, with If-Match, so a concurrent edit is detected rather
 * than overwritten.
 */
export function SessionDialog({
  event,
  rooms,
  defaultDate,
  sessions,
  session,
  onClose,
}: {
  event: Event;
  rooms: Room[];
  defaultDate: string;
  sessions: Session[];
  session?: Session;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const days = eventDays(event);
  const init = (s?: Session) => ({
    title: s?.title ?? "",
    description: s?.description ?? "",
    day: s ? dateOf(s.starts_at_local) : days.includes(defaultDate) ? defaultDate : (days[0] ?? defaultDate),
    time: s ? s.starts_at_local.slice(11, 16) : "09:00",
    duration: s ? wallDiff(wallOf(s.starts_at_local), wallOf(s.ends_at_local)) : 60,
    roomId: s ? (s.room_id ?? "") : (rooms[0]?.id ?? ""),
    after: s?.depends_on ?? [],
  });
  const [base, setBase] = useState<Session | undefined>(session);
  const [f, setF] = useState(() => init(session));
  const set = (patch: Partial<typeof f>) => setF((x) => ({ ...x, ...patch }));

  const start = `${f.day}T${f.time}`;
  const end = wallAt(f.day, minutesOf(start) + f.duration);
  const durations = DURATIONS.includes(f.duration) ? DURATIONS : [...DURATIONS, f.duration].sort((a, b) => a - b);
  const others = sessions.filter((s) => s.id !== session?.id).sort((a, b) => a.starts_at.localeCompare(b.starts_at));

  const save = useMutation({
    mutationFn: async (roomId: string) => {
      if (!base) {
        return unwrap(
          await api.POST("/events/{eventID}/sessions", {
            params: { path: { eventID: event.id } },
            body: {
              title: f.title.trim(),
              description: f.description.trim() || null,
              local_start: start,
              local_end: end,
              room_id: roomId || null,
              depends_on: f.after,
            },
          }),
        );
      }
      // Only what changed: leaving a field out means "keep it".
      const body: Record<string, unknown> = {};
      if (f.title.trim() !== base.title) body.title = f.title.trim();
      if ((f.description.trim() || null) !== (base.description ?? null)) body.description = f.description.trim() || null;
      if (start !== wallOf(base.starts_at_local) || end !== wallOf(base.ends_at_local)) {
        body.local_start = start;
        body.local_end = end;
      }
      if ((roomId || null) !== (base.room_id ?? null)) body.room_id = roomId || null;
      if ([...f.after].sort().join() !== [...base.depends_on].sort().join()) body.depends_on = f.after;
      if (!Object.keys(body).length) return base;
      return unwrap(
        await api.PATCH("/events/{eventID}/sessions/{sessionID}", {
          params: { path: { eventID: event.id, sessionID: base.id }, header: { "If-Match": etagOf(base.version) } },
          body,
        }),
      );
    },
    onSuccess: (s) => {
      void qc.invalidateQueries({ queryKey: keys.sessions(event.id) });
      toast({ tone: "success", title: base ? "Session updated" : "Session added", body: `${s.title} · ${s.starts_at_local.slice(0, 16).replace("T", " ")}` });
      onClose();
    },
  });

  const remove = useMutation({
    mutationFn: async () =>
      unwrap(
        await api.DELETE("/events/{eventID}/sessions/{sessionID}", {
          params: { path: { eventID: event.id, sessionID: base!.id }, header: { "If-Match": etagOf(base!.version) } },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.sessions(event.id) });
      toast({ tone: "success", title: "Session deleted", body: base!.title });
      onClose();
    },
  });
  const [confirmDelete, setConfirmDelete] = useState(false);

  const err = (save.error ?? remove.error) instanceof ApiError ? ((save.error ?? remove.error) as ApiError) : null;
  const details = (err?.problem.details ?? {}) as Partial<ScheduleConflictDetails> & Partial<VersionMismatchDetails>;
  const free = err?.problem.code === "room_conflict" ? (details.free_rooms ?? []) : [];
  const blocking = details.conflicts ?? [];
  const stale = err?.problem.code === "version_mismatch" ? details.current : undefined;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4 backdrop-blur-sm" onMouseDown={onClose}>
      <form
        className="fade-up flex max-h-[92vh] w-full max-w-lg flex-col gap-4 overflow-auto rounded-2xl border bg-card p-6 shadow-xl"
        onMouseDown={(e) => e.stopPropagation()}
        onSubmit={(e) => {
          e.preventDefault();
          if (f.title.trim()) save.mutate(f.roomId);
        }}
      >
        <div className="flex items-center">
          <h2 className="text-lg font-semibold">{base ? "Edit session" : "Add a session"}</h2>
          <Button type="button" size="icon" variant="ghost" className="ml-auto size-8" onClick={onClose}>
            <X className="size-4" />
          </Button>
        </div>
        {base?.series_id && (
          <div className="rounded-lg bg-secondary px-3 py-2 text-xs text-secondary-foreground">
            This is one occurrence of a recurring series. Changes apply to this occurrence only; deleting it cancels just this one.
          </div>
        )}
        <label className="text-sm font-medium">
          Title
          <Input className="mt-1 h-10" autoFocus value={f.title} onChange={(e) => set({ title: e.target.value })} placeholder="e.g. Opening keynote" />
        </label>
        <label className="text-sm font-medium">
          Description <span className="font-normal text-muted-foreground">(optional)</span>
          <Textarea className="mt-1" rows={2} value={f.description} onChange={(e) => set({ description: e.target.value })} />
        </label>
        <div className="grid grid-cols-3 gap-3">
          <label className="text-sm font-medium">
            Day
            <Select className="mt-1 h-10 w-full" value={f.day} onChange={(e) => set({ day: e.target.value })}>
              {days.map((d) => (
                <option key={d} value={d}>
                  {new Date(d + "T00:00:00Z").toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric", timeZone: "UTC" })}
                </option>
              ))}
            </Select>
          </label>
          <label className="text-sm font-medium">
            Starts
            <Input className="mt-1 h-10" type="time" step={900} value={f.time} onChange={(e) => set({ time: e.target.value })} />
          </label>
          <label className="text-sm font-medium">
            Length
            <Select className="mt-1 h-10 w-full" value={f.duration} onChange={(e) => set({ duration: Number(e.target.value) })}>
              {durations.map((m) => (
                <option key={m} value={m}>
                  {m < 60 ? `${m} min` : m % 60 ? `${Math.floor(m / 60)} h ${m % 60} min` : `${m / 60} h`}
                </option>
              ))}
            </Select>
          </label>
        </div>
        <label className="text-sm font-medium">
          Room
          <Select className="mt-1 h-10 w-full" value={f.roomId} onChange={(e) => set({ roomId: e.target.value })}>
            <option value="">No room</option>
            {rooms.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </Select>
        </label>
        {others.length > 0 && (
          <div className="text-sm font-medium">
            Comes after <span className="font-normal text-muted-foreground">(optional: sessions this one should follow)</span>
            <div className="mt-1 max-h-32 overflow-auto rounded-lg border p-1">
              {others.map((o) => (
                <label key={o.id} className="flex items-center gap-2 rounded px-2 py-1 text-xs font-normal hover:bg-muted">
                  <input
                    type="checkbox"
                    checked={f.after.includes(o.id)}
                    onChange={(e) => set({ after: e.target.checked ? [...f.after, o.id] : f.after.filter((x) => x !== o.id) })}
                  />
                  <span className="text-muted-foreground">{o.starts_at_local.slice(5, 16).replace("T", " ")}</span>
                  <span className="truncate">{o.title}</span>
                </label>
              ))}
            </div>
          </div>
        )}
        <div className="text-xs text-muted-foreground">
          {start.replace("T", " ")} – {end.slice(11)} {dateOf(end) !== f.day && "(next day)"} · {event.timezone}
        </div>

        {err && (
          <div className="flex flex-col gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-800">
            <span>{err.problem.detail ?? err.problem.title}</span>
            {blocking.length > 0 && <span className="text-xs">In the way: {blocking.map((c) => c.title).join(", ")}</span>}
            {free.length > 0 && (
              <div className="flex flex-wrap gap-1">
                {free.slice(0, 4).map((r) => (
                  <Button
                    key={r.id}
                    type="button"
                    size="xs"
                    onClick={() => {
                      set({ roomId: r.id });
                      save.mutate(r.id);
                    }}
                  >
                    Use {r.name} (free) <ArrowRight className="size-3" />
                  </Button>
                ))}
              </div>
            )}
            {stale && (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                Someone else changed it (now “{stale.title}”, {stale.starts_at_local.slice(0, 16).replace("T", " ")}).
                <Button type="button" size="xs" variant="outline" onClick={() => { setBase(stale); save.reset(); remove.reset(); }}>
                  <RefreshCw className="size-3" /> Keep my edits, apply them on their version
                </Button>
                <Button type="button" size="xs" variant="ghost" onClick={() => { setBase(stale); setF(init(stale)); save.reset(); remove.reset(); }}>
                  Load their version
                </Button>
              </div>
            )}
          </div>
        )}

        <div className="flex items-center gap-2 border-t pt-4">
          {base &&
            (confirmDelete ? (
              <span className="flex items-center gap-2 text-sm">
                Delete this session?
                <Button type="button" size="sm" variant="destructive" disabled={remove.isPending} onClick={() => remove.mutate()}>
                  {remove.isPending ? <Loader2 className="size-4 animate-spin" /> : <Trash2 className="size-4" />} Delete
                </Button>
                <Button type="button" size="sm" variant="ghost" onClick={() => setConfirmDelete(false)}>
                  Keep
                </Button>
              </span>
            ) : (
              <Button type="button" size="sm" variant="ghost" className="text-red-700 hover:bg-red-50" onClick={() => setConfirmDelete(true)}>
                <Trash2 className="size-4" /> Delete
              </Button>
            ))}
          <Button type="button" variant="ghost" className="ml-auto" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" disabled={!f.title.trim() || save.isPending}>
            {save.isPending ? <Loader2 className="size-4 animate-spin" /> : base ? <Save className="size-4" /> : <Plus className="size-4" />}{" "}
            {base ? "Save changes" : "Add session"}
          </Button>
        </div>
      </form>
    </div>
  );
}
