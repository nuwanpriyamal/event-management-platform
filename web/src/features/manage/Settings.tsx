import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { DoorOpen, Loader2, Plus, RefreshCw, Save, Trash2, TriangleAlert } from "lucide-react";
import { api, etagOf, unwrap, ApiError, type Event } from "@/api/client";
import { keys, roomsQuery } from "@/api/queries";
import { Button } from "@/components/ui/button";
import { Input, Textarea } from "@/components/ui/input";
import { useToast } from "@/components/toast";
import { can } from "@/lib/perms";
import { wallOf } from "@/lib/time";

export function SettingsPage({ event }: { event: Event }) {
  return (
    <div className="grid gap-4 xl:grid-cols-2">
      {can(event, "event.update") && <DetailsCard key={event.version} event={event} />}
      {can(event, "room.read") && <RoomsCard event={event} />}
      {can(event, "event.delete") && <DangerZone event={event} />}
    </div>
  );
}

function Card({ title, subtitle, children, tone }: { title: string; subtitle?: string; children: React.ReactNode; tone?: "danger" }) {
  return (
    <section className={`flex flex-col gap-4 rounded-2xl border bg-card p-5 shadow-xs ${tone === "danger" ? "border-red-200" : ""}`}>
      <div>
        <h2 className={`font-semibold ${tone === "danger" ? "text-red-700" : ""}`}>{title}</h2>
        {subtitle && <p className="text-sm text-muted-foreground">{subtitle}</p>}
      </div>
      {children}
    </section>
  );
}

function DetailsCard({ event }: { event: Event }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [title, setTitle] = useState(event.title);
  const [description, setDescription] = useState(event.description ?? "");
  const [start, setStart] = useState(wallOf(event.starts_at_local));
  const [end, setEnd] = useState(wallOf(event.ends_at_local));

  const save = useMutation({
    mutationFn: async () => {
      const body: Record<string, unknown> = {};
      if (title.trim() !== event.title) body.title = title.trim();
      if ((description.trim() || null) !== (event.description ?? null)) body.description = description.trim() || null;
      if (start !== wallOf(event.starts_at_local) || end !== wallOf(event.ends_at_local)) {
        body.local_start = start;
        body.local_end = end;
      }
      if (!Object.keys(body).length) return event;
      return unwrap(
        await api.PATCH("/events/{eventID}", {
          params: { path: { eventID: event.id }, header: { "If-Match": etagOf(event.version) } },
          body,
        }),
      );
    },
    onSuccess: (e) => {
      qc.setQueryData(keys.event(event.id), e);
      void qc.invalidateQueries({ queryKey: keys.events });
      toast({ tone: "success", title: "Event updated" });
    },
  });
  const err = save.error instanceof ApiError ? save.error : null;
  const changed =
    title.trim() !== event.title ||
    (description.trim() || null) !== (event.description ?? null) ||
    start !== wallOf(event.starts_at_local) ||
    end !== wallOf(event.ends_at_local);

  return (
    <Card title="Event details" subtitle={`Times are in ${event.timezone}. The time zone can't be changed once sessions exist.`}>
      <form
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <label className="text-sm font-medium">
          Title
          <Input className="mt-1" value={title} onChange={(e) => setTitle(e.target.value)} />
        </label>
        <label className="text-sm font-medium">
          Description
          <Textarea className="mt-1" rows={3} value={description} onChange={(e) => setDescription(e.target.value)} />
        </label>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="text-sm font-medium">
            Starts
            <Input className="mt-1" type="datetime-local" value={start} onChange={(e) => setStart(e.target.value)} />
          </label>
          <label className="text-sm font-medium">
            Ends
            <Input className="mt-1" type="datetime-local" value={end} min={start} onChange={(e) => setEnd(e.target.value)} />
          </label>
        </div>
        {err && (
          <div className="flex flex-wrap items-center gap-2 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
            {err.problem.detail ?? err.problem.title}
            {err.status === 412 && (
              <Button type="button" size="xs" variant="outline" onClick={() => void qc.invalidateQueries({ queryKey: keys.event(event.id) })}>
                <RefreshCw className="size-3" /> Load the latest version
              </Button>
            )}
          </div>
        )}
        <div className="flex justify-end">
          <Button disabled={!changed || !title.trim() || end <= start || save.isPending}>
            {save.isPending ? <Loader2 className="size-4 animate-spin" /> : <Save className="size-4" />} Save changes
          </Button>
        </div>
      </form>
    </Card>
  );
}

function RoomsCard({ event }: { event: Event }) {
  const qc = useQueryClient();
  const toast = useToast();
  const { data: rooms = [] } = useQuery(roomsQuery(event.id));
  const editable = can(event, "room.write");
  const [name, setName] = useState("");
  const [capacity, setCapacity] = useState("");
  const [confirm, setConfirm] = useState<string | null>(null);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.rooms(event.id) });
    void qc.invalidateQueries({ queryKey: keys.sessions(event.id) });
  };
  const add = useMutation({
    mutationFn: async () =>
      unwrap(
        await api.POST("/events/{eventID}/rooms", {
          params: { path: { eventID: event.id } },
          body: { name: name.trim(), capacity: capacity ? Number(capacity) : null },
        }),
      ),
    onSuccess: (r) => {
      setName("");
      setCapacity("");
      refresh();
      toast({ tone: "success", title: "Room added", body: r.name });
    },
  });
  const del = useMutation({
    mutationFn: async (id: string) => unwrap(await api.DELETE("/events/{eventID}/rooms/{roomID}", { params: { path: { eventID: event.id, roomID: id } } })),
    onSuccess: () => {
      setConfirm(null);
      refresh();
      toast({ tone: "success", title: "Room deleted", body: "Its sessions kept their times and now have no room." });
    },
  });
  const err = (add.error ?? del.error) as ApiError | null;

  return (
    <Card title="Rooms" subtitle="Each room can host one session at a time; the database refuses double bookings.">
      <ul className="divide-y rounded-xl border">
        {rooms.length === 0 && <li className="p-3 text-sm text-muted-foreground">No rooms yet.</li>}
        {rooms.map((r) => (
          <li key={r.id} className="flex items-center gap-3 p-3 text-sm">
            <DoorOpen className="size-4 text-muted-foreground" />
            <span className="font-medium">{r.name}</span>
            {r.capacity && <span className="text-xs text-muted-foreground">{r.capacity} seats</span>}
            {editable &&
              (confirm === r.id ? (
                <span className="ml-auto flex items-center gap-2 text-xs">
                  Sessions in it will have no room.
                  <Button size="xs" variant="destructive" disabled={del.isPending} onClick={() => del.mutate(r.id)}>
                    Delete
                  </Button>
                  <Button size="xs" variant="ghost" onClick={() => setConfirm(null)}>
                    Keep
                  </Button>
                </span>
              ) : (
                <Button size="xs" variant="ghost" className="ml-auto text-red-700 hover:bg-red-50" onClick={() => setConfirm(r.id)}>
                  <Trash2 className="size-3.5" />
                </Button>
              ))}
          </li>
        ))}
      </ul>
      {editable && (
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (name.trim()) add.mutate();
          }}
        >
          <Input className="min-w-40 flex-1" placeholder="Room name" value={name} onChange={(e) => setName(e.target.value)} />
          <Input className="w-28" type="number" min={1} placeholder="Seats" value={capacity} onChange={(e) => setCapacity(e.target.value)} />
          <Button disabled={!name.trim() || add.isPending}>
            <Plus className="size-4" /> Add room
          </Button>
        </form>
      )}
      {err && <div className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">{err.problem?.detail ?? err.message}</div>}
    </Card>
  );
}

function DangerZone({ event }: { event: Event }) {
  const qc = useQueryClient();
  const toast = useToast();
  const navigate = useNavigate();
  const [typed, setTyped] = useState("");
  const del = useMutation({
    mutationFn: async () =>
      unwrap(await api.DELETE("/events/{eventID}", { params: { path: { eventID: event.id }, header: { "If-Match": etagOf(event.version) } } })),
    onSuccess: () => {
      qc.removeQueries({ queryKey: keys.event(event.id) });
      void qc.invalidateQueries({ queryKey: keys.events });
      toast({ tone: "success", title: "Event deleted", body: event.title });
      void navigate({ to: "/", search: {} });
    },
  });
  const err = del.error instanceof ApiError ? del.error : null;
  return (
    <Card tone="danger" title="Delete event" subtitle="Removes the event with all its sessions, rooms, members and invitations. This cannot be undone. The audit log keeps the record.">
      <div className="flex gap-2 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-800">
        <TriangleAlert className="mt-0.5 size-4 shrink-0" />
        <span>
          Type <b>{event.title}</b> to confirm.
        </span>
      </div>
      <div className="flex flex-wrap gap-2">
        <Input className="min-w-56 flex-1" value={typed} onChange={(e) => setTyped(e.target.value)} placeholder={event.title} />
        <Button variant="destructive" disabled={typed !== event.title || del.isPending} onClick={() => del.mutate()}>
          {del.isPending ? <Loader2 className="size-4 animate-spin" /> : <Trash2 className="size-4" />} Delete event
        </Button>
      </div>
      {err && <div className="text-sm text-red-700">{err.problem.detail ?? err.problem.title}</div>}
    </Card>
  );
}
