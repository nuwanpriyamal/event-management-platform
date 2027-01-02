import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, Loader2, Plus, X } from "lucide-react";
import { api, unwrap, ApiError, type Event, type Room, type ScheduleConflictDetails } from "@/api/client";
import { keys } from "@/api/queries";
import { Button } from "@/components/ui/button";
import { Input, Select, Textarea } from "@/components/ui/input";
import { useToast } from "@/components/toast";
import { addDays, dateOf, wallAt, minutesOf } from "@/lib/time";

const DURATIONS = [15, 30, 45, 60, 90, 120, 180];

/** Days of the event, in its local calendar. */
function eventDays(e: Event): string[] {
  const out: string[] = [];
  for (let d = dateOf(e.starts_at_local); d <= dateOf(e.ends_at_local) && out.length < 60; d = addDays(d, 1)) out.push(d);
  return out;
}

export function AddSessionButton({ event, rooms, defaultDate }: { event: Event; rooms: Room[]; defaultDate: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button size="sm" onClick={() => setOpen(true)}>
        <Plus className="size-4" /> Add session
      </Button>
      {open && <AddSessionDialog event={event} rooms={rooms} defaultDate={defaultDate} onClose={() => setOpen(false)} />}
    </>
  );
}

function AddSessionDialog({ event, rooms, defaultDate, onClose }: { event: Event; rooms: Room[]; defaultDate: string; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const days = eventDays(event);
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [day, setDay] = useState(days.includes(defaultDate) ? defaultDate : (days[0] ?? defaultDate));
  const [time, setTime] = useState("09:00");
  const [duration, setDuration] = useState(60);
  const [roomId, setRoomId] = useState(rooms[0]?.id ?? "");

  const start = `${day}T${time}`;
  const end = wallAt(day, minutesOf(start) + duration);

  const save = useMutation({
    mutationFn: async (room: string) =>
      unwrap(
        await api.POST("/events/{eventID}/sessions", {
          params: { path: { eventID: event.id } },
          body: { title: title.trim(), description: description.trim() || null, local_start: start, local_end: end, room_id: room || null },
        }),
      ),
    onSuccess: (s) => {
      void qc.invalidateQueries({ queryKey: keys.sessions(event.id) });
      toast({ tone: "success", title: "Session added", body: `${s.title} · ${s.starts_at_local.slice(0, 16).replace("T", " ")}` });
      onClose();
    },
  });
  const err = save.error instanceof ApiError ? save.error : null;
  const free = err && err.problem.code === "room_conflict" ? ((err.problem.details ?? {}) as Partial<ScheduleConflictDetails>).free_rooms ?? [] : [];
  const blocking = err && (err.problem.code === "room_conflict" || err.problem.code === "speaker_conflict") ? ((err.problem.details ?? {}) as Partial<ScheduleConflictDetails>).conflicts ?? [] : [];

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4 backdrop-blur-sm" onMouseDown={onClose}>
      <form
        className="fade-up flex w-full max-w-lg flex-col gap-4 rounded-2xl border bg-card p-6 shadow-xl"
        onMouseDown={(e) => e.stopPropagation()}
        onSubmit={(e) => {
          e.preventDefault();
          if (title.trim()) save.mutate(roomId);
        }}
      >
        <div className="flex items-center">
          <h2 className="text-lg font-semibold">Add a session</h2>
          <Button type="button" size="icon" variant="ghost" className="ml-auto size-8" onClick={onClose}>
            <X className="size-4" />
          </Button>
        </div>
        <label className="text-sm font-medium">
          Title
          <Input className="mt-1 h-10" autoFocus value={title} onChange={(e) => setTitle(e.target.value)} placeholder="e.g. Opening keynote" />
        </label>
        <label className="text-sm font-medium">
          Description <span className="font-normal text-muted-foreground">(optional)</span>
          <Textarea className="mt-1" rows={2} value={description} onChange={(e) => setDescription(e.target.value)} />
        </label>
        <div className="grid grid-cols-3 gap-3">
          <label className="text-sm font-medium">
            Day
            <Select className="mt-1 h-10 w-full" value={day} onChange={(e) => setDay(e.target.value)}>
              {days.map((d) => (
                <option key={d} value={d}>
                  {new Date(d + "T00:00:00Z").toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric", timeZone: "UTC" })}
                </option>
              ))}
            </Select>
          </label>
          <label className="text-sm font-medium">
            Starts
            <Input className="mt-1 h-10" type="time" step={900} value={time} onChange={(e) => setTime(e.target.value)} />
          </label>
          <label className="text-sm font-medium">
            Length
            <Select className="mt-1 h-10 w-full" value={duration} onChange={(e) => setDuration(Number(e.target.value))}>
              {DURATIONS.map((m) => (
                <option key={m} value={m}>
                  {m < 60 ? `${m} min` : `${m / 60} h`}
                </option>
              ))}
            </Select>
          </label>
        </div>
        <label className="text-sm font-medium">
          Room
          <Select className="mt-1 h-10 w-full" value={roomId} onChange={(e) => setRoomId(e.target.value)}>
            <option value="">No room yet</option>
            {rooms.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </Select>
        </label>
        <div className="text-xs text-muted-foreground">
          {start.replace("T", " ")} – {end.slice(11)} {dateOf(end) !== day && "(next day)"} · {event.timezone}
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
                      setRoomId(r.id);
                      save.mutate(r.id);
                    }}
                  >
                    Use {r.name} (free) <ArrowRight className="size-3" />
                  </Button>
                ))}
              </div>
            )}
          </div>
        )}

        <div className="flex justify-end gap-2 border-t pt-4">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" disabled={!title.trim() || save.isPending}>
            {save.isPending ? <Loader2 className="size-4 animate-spin" /> : <Plus className="size-4" />} Add session
          </Button>
        </div>
      </form>
    </div>
  );
}
