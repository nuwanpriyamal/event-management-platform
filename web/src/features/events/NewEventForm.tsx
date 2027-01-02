import { useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, CalendarPlus, Globe2, Loader2, Plus, X } from "lucide-react";
import { api, unwrap, ApiError, type Event } from "@/api/client";
import { keys } from "@/api/queries";
import { EventCover } from "@/components/art";
import { Button } from "@/components/ui/button";
import { Input, Textarea } from "@/components/ui/input";
import { useToast } from "@/components/toast";

/** The UTC offset a zone has at a wall time (approximate: good enough for a preview). */
function offsetAt(tz: string, wall: string): string | undefined {
  if (!wall) return undefined;
  try {
    return new Intl.DateTimeFormat("en-US", { timeZone: tz, timeZoneName: "longOffset" })
      .formatToParts(new Date(wall + ":00Z"))
      .find((p) => p.type === "timeZoneName")
      ?.value.replace("GMT", "UTC");
  } catch {
    return undefined;
  }
}

const ZONES: string[] = (() => {
  try {
    return Intl.supportedValuesOf("timeZone");
  } catch {
    return ["UTC", "Europe/London", "America/New_York", "Asia/Colombo"];
  }
})();

const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

export function NewEventForm({ onCreated, onCancel }: { onCreated: (e: Event) => void; onCancel: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [timezone, setTimezone] = useState(localZone);
  const [start, setStart] = useState("");
  const [end, setEnd] = useState("");
  const [rooms, setRooms] = useState<string[]>(["Main Hall"]);
  const [roomDraft, setRoomDraft] = useState("");

  const startOff = offsetAt(timezone, start);
  const endOff = offsetAt(timezone, end);
  const validZone = ZONES.includes(timezone) || timezone === "UTC";
  const problems = useMemo(() => {
    const p: string[] = [];
    if (!title.trim()) p.push("Give the event a title.");
    if (!validZone) p.push("Pick a time zone from the list.");
    if (!start || !end) p.push("Set a start and an end.");
    else if (end <= start) p.push("The end must be after the start.");
    return p;
  }, [title, validZone, start, end]);

  const create = useMutation({
    mutationFn: async () => {
      const event = unwrap(
        await api.POST("/events", {
          body: { title: title.trim(), description: description.trim() || null, timezone, local_start: start, local_end: end },
        }),
      );
      // Rooms are created one by one; a failure is reported, the event is kept.
      const failed: string[] = [];
      for (const name of rooms) {
        const r = await api.POST("/events/{eventID}/rooms", { params: { path: { eventID: event.id } }, body: { name } });
        if (!r.response.ok) failed.push(name);
      }
      return { event, failed };
    },
    onSuccess: ({ event, failed }) => {
      void qc.invalidateQueries({ queryKey: keys.events });
      toast({
        tone: failed.length ? "error" : "success",
        title: `Created “${event.title}”`,
        body: failed.length ? `These rooms could not be added: ${failed.join(", ")}` : `${rooms.length} room${rooms.length === 1 ? "" : "s"} added. You're its admin.`,
      });
      onCreated(event);
    },
  });

  const err = create.error instanceof ApiError ? create.error : null;
  const addRoom = () => {
    const n = roomDraft.trim();
    if (n && !rooms.some((r) => r.toLowerCase() === n.toLowerCase())) setRooms([...rooms, n]);
    setRoomDraft("");
  };

  return (
    <div className="fade-up grid gap-6 lg:grid-cols-[1fr_340px]">
      <form
        className="flex flex-col gap-5 rounded-2xl border bg-card p-6 shadow-xs"
        onSubmit={(e) => {
          e.preventDefault();
          if (!problems.length) create.mutate();
        }}
      >
        <div className="flex items-center gap-3">
          <span className="flex size-11 items-center justify-center rounded-2xl bg-gradient-to-br from-indigo-500 to-fuchsia-500 text-white shadow">
            <CalendarPlus className="size-6" />
          </span>
          <div>
            <h1 className="text-xl font-semibold">New event</h1>
            <p className="text-sm text-muted-foreground">You'll be its admin. Add sessions from the schedule afterwards.</p>
          </div>
        </div>

        <label className="text-sm font-medium">
          Title
          <Input className="mt-1 h-10" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="e.g. Colombo Tech Summit 2027" autoFocus />
        </label>

        <label className="text-sm font-medium">
          Description <span className="font-normal text-muted-foreground">(optional)</span>
          <Textarea className="mt-1" rows={3} value={description} onChange={(e) => setDescription(e.target.value)} placeholder="What is it about?" />
        </label>

        <label className="text-sm font-medium">
          Time zone
          <div className="relative mt-1">
            <Globe2 className="absolute top-3 left-3 size-4 text-muted-foreground" />
            <Input className="h-10 pl-9" list="tz-list" value={timezone} onChange={(e) => setTimezone(e.target.value)} />
            <datalist id="tz-list">
              {ZONES.map((z) => (
                <option key={z} value={z} />
              ))}
            </datalist>
          </div>
          <span className="mt-1 block text-xs font-normal text-muted-foreground">
            Where the event happens. Every time below, and everyone's schedule, uses this zone.
          </span>
        </label>

        <div className="grid gap-4 sm:grid-cols-2">
          <label className="text-sm font-medium">
            Starts
            <Input className="mt-1 h-10" type="datetime-local" value={start} onChange={(e) => setStart(e.target.value)} />
            {startOff && <span className="mt-1 block text-xs font-normal text-muted-foreground">{startOff} in {timezone}</span>}
          </label>
          <label className="text-sm font-medium">
            Ends
            <Input className="mt-1 h-10" type="datetime-local" value={end} min={start} onChange={(e) => setEnd(e.target.value)} />
            {endOff && <span className="mt-1 block text-xs font-normal text-muted-foreground">{endOff} in {timezone}</span>}
          </label>
        </div>
        {startOff && endOff && startOff !== endOff && (
          <div className="flex gap-2 rounded-lg border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900">
            <AlertTriangle className="mt-0.5 size-4 shrink-0" />
            The clocks change during this event ({startOff} → {endOff}). That's fine: sessions keep their local times, and
            times that don't exist that night are refused rather than guessed.
          </div>
        )}

        <div className="text-sm font-medium">
          Rooms
          <div className="mt-2 flex flex-wrap gap-2">
            {rooms.map((r) => (
              <span key={r} className="flex items-center gap-1 rounded-full bg-secondary px-3 py-1 text-sm text-secondary-foreground">
                {r}
                <button type="button" title={`Remove ${r}`} onClick={() => setRooms(rooms.filter((x) => x !== r))}>
                  <X className="size-3.5" />
                </button>
              </span>
            ))}
          </div>
          <div className="mt-2 flex gap-2">
            <Input
              className="h-9"
              value={roomDraft}
              onChange={(e) => setRoomDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  addRoom();
                }
              }}
              placeholder="Add a room and press Enter"
            />
            <Button type="button" variant="outline" size="sm" className="h-9" onClick={addRoom}>
              <Plus className="size-4" /> Add
            </Button>
          </div>
        </div>

        {err && (
          <div className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
            {err.problem.detail ?? err.problem.title}
          </div>
        )}

        <div className="flex items-center gap-2 border-t pt-4">
          {problems.length > 0 && <span className="text-xs text-muted-foreground">{problems[0]}</span>}
          <Button type="button" variant="ghost" className="ml-auto" onClick={onCancel}>
            Cancel
          </Button>
          <Button type="submit" disabled={problems.length > 0 || create.isPending}>
            {create.isPending ? <Loader2 className="size-4 animate-spin" /> : <CalendarPlus className="size-4" />} Create event
          </Button>
        </div>
      </form>

      {/* Live preview of the card as it will appear in the list. */}
      <aside className="flex flex-col gap-2">
        <div className="text-xs font-medium tracking-wide text-muted-foreground uppercase">Preview</div>
        <div className="overflow-hidden rounded-2xl border bg-card shadow-xs">
          <EventCover id={title || "new"} title={title || "New event"} className="h-32" iconSize={36} />
          <div className="flex flex-col gap-1 p-4 text-sm">
            <div className="font-semibold">{title || "Untitled event"}</div>
            <div className="text-xs text-muted-foreground">
              {start ? start.replace("T", " ") : "start"} → {end ? end.replace("T", " ") : "end"}
            </div>
            <div className="text-xs text-muted-foreground">{timezone}</div>
            <div className="text-xs text-muted-foreground">
              {rooms.length} room{rooms.length === 1 ? "" : "s"}: {rooms.join(", ") || "none"}
            </div>
          </div>
        </div>
      </aside>
    </div>
  );
}
