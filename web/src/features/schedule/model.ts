import type { ApiError, Room, ScheduleConflictDetails, Session, VersionMismatchDetails } from "@/api/client";
import { dateOf, minutesOf, wallDiff, wallOf, type Wall } from "@/lib/time";

export const NO_ROOM = "none";

// ---------------------------------------------------------------------------
// Drafts: the user's intended move, kept separately from server state.
// Server data is never edited optimistically in place; the view overlays the
// draft on it. So a rejection can put the session back where the server says
// it is while keeping what the user tried, and nothing ever claims a state the
// server did not confirm.
// ---------------------------------------------------------------------------

export type Target = { local_start: Wall; local_end: Wall; room_id: string | null };

export type Rejection =
  | { kind: "room_conflict" | "speaker_conflict"; message: string; conflicts: ScheduleConflictDetails["conflicts"]; freeRooms: Room[] }
  | { kind: "stale"; message: string; current: Session }
  | { kind: "time"; message: string }
  | { kind: "other"; message: string };

export type Draft = {
  sessionId: string;
  title: string;
  target: Target;
  status: "saving" | "rejected";
  rejection?: Rejection;
};

export type Drafts = Record<string, Draft>;

export type DraftAction =
  | { type: "start"; session: Session; target: Target }
  | { type: "saved"; sessionId: string }
  | { type: "failed"; sessionId: string; error: ApiError }
  | { type: "discard"; sessionId: string };

export function draftsReducer(state: Drafts, a: DraftAction): Drafts {
  switch (a.type) {
    case "start":
      return { ...state, [a.session.id]: { sessionId: a.session.id, title: a.session.title, target: a.target, status: "saving" } };
    case "saved": {
      const { [a.sessionId]: _, ...rest } = state;
      return rest;
    }
    case "failed": {
      const d = state[a.sessionId];
      if (!d) return state;
      return { ...state, [a.sessionId]: { ...d, status: "rejected", rejection: explain(a.error) } };
    }
    case "discard": {
      const { [a.sessionId]: _, ...rest } = state;
      return rest;
    }
  }
}

/** explain turns a problem response into something the UI can act on. */
export function explain(e: ApiError): Rejection {
  const p = e.problem;
  const msg = p.detail ?? p.title;
  switch (p.code) {
    case "room_conflict":
    case "speaker_conflict": {
      const d = (p.details ?? {}) as Partial<ScheduleConflictDetails>;
      return { kind: p.code, message: msg, conflicts: d.conflicts ?? [], freeRooms: d.free_rooms ?? [] };
    }
    case "version_mismatch": {
      const d = (p.details ?? {}) as Partial<VersionMismatchDetails>;
      if (d.current) return { kind: "stale", message: msg, current: d.current };
      return { kind: "other", message: msg };
    }
    case "nonexistent_local_time":
    case "ambiguous_local_time":
    case "outside_event":
      return { kind: "time", message: msg };
  }
  return { kind: "other", message: msg };
}

// ---------------------------------------------------------------------------
// What the grid shows: server sessions with drafts overlaid.
// ---------------------------------------------------------------------------

export type Item = {
  session: Session;
  start: Wall;
  end: Wall;
  roomId: string;
  state: "saved" | "saving" | "rejected-ghost";
  draft?: Draft;
};

export function overlay(sessions: Session[], drafts: Drafts): Item[] {
  const out: Item[] = [];
  for (const s of sessions) {
    const d = drafts[s.id];
    const server: Item = { session: s, start: wallOf(s.starts_at_local), end: wallOf(s.ends_at_local), roomId: s.room_id ?? NO_ROOM, state: "saved" };
    if (!d) {
      out.push(server);
    } else if (d.status === "saving") {
      // Optimistic: shown where the user dropped it, marked as unconfirmed.
      out.push({ ...server, start: d.target.local_start, end: d.target.local_end, roomId: d.target.room_id ?? NO_ROOM, state: "saving", draft: d });
    } else {
      // Rejected: the session is back where the server has it, and the
      // user's attempt stays visible as a ghost with the reason and a way on.
      out.push(server);
      out.push({ ...server, start: d.target.local_start, end: d.target.local_end, roomId: d.target.room_id ?? NO_ROOM, state: "rejected-ghost", draft: d });
    }
  }
  return out;
}

// ---------------------------------------------------------------------------
// Conflicts and dependencies, as the client can predict them.
// ---------------------------------------------------------------------------

const overlaps = (a: { start: Wall; end: Wall }, b: { start: Wall; end: Wall }) => a.start < b.end && b.start < a.end;

/** Sessions that would collide with `moving` placed at target, by room or by shared speaker. */
export function predictConflicts(items: Item[], moving: Session, target: { start: Wall; end: Wall; roomId: string }) {
  const out: { session: Session; why: "room" | "speaker" }[] = [];
  for (const it of items) {
    if (it.state === "rejected-ghost" || it.session.id === moving.id || !overlaps(it, target)) continue;
    if (target.roomId !== NO_ROOM && it.roomId === target.roomId) out.push({ session: it.session, why: "room" });
    else if (it.session.speaker_ids.some((sp) => moving.speaker_ids.includes(sp))) out.push({ session: it.session, why: "speaker" });
  }
  return out;
}

export type DepEdge = { from: Item; to: Item; violated: boolean };

/** Dependency edges among visible items; violated when the dependent starts before its prerequisite ends. */
export function dependencyEdges(items: Item[]): DepEdge[] {
  const live = items.filter((i) => i.state !== "rejected-ghost");
  const byId = new Map(live.map((i) => [i.session.id, i]));
  const edges: DepEdge[] = [];
  for (const to of live) {
    for (const depId of to.session.depends_on) {
      const from = byId.get(depId);
      if (!from) continue;
      edges.push({ from, to, violated: violates(from, to) });
    }
  }
  return edges;
}

function violates(from: Item, to: Item): boolean {
  // Confirmed rows compare as instants (exact across DST). A row with an
  // unconfirmed position only has a wall time, so compare wall times.
  if (from.state === "saved" && to.state === "saved") return Date.parse(to.session.starts_at) < Date.parse(from.session.ends_at);
  return to.start < from.end;
}

// ---------------------------------------------------------------------------
// Layout
// ---------------------------------------------------------------------------

export function lanesFor(rooms: Room[], items: Item[]): { id: string; name: string }[] {
  const lanes = [...rooms].sort((a, b) => a.name.localeCompare(b.name)).map((r) => ({ id: r.id, name: r.name }));
  if (items.some((i) => i.roomId === NO_ROOM)) lanes.push({ id: NO_ROOM, name: "No room" });
  return lanes;
}

/** Hour window covering the week's sessions, at least 08:00-18:00. */
export function hourWindow(items: Item[], days: string[]): [number, number] {
  let lo = 8 * 60;
  let hi = 18 * 60;
  for (const i of items) {
    if (!days.includes(dateOf(i.start))) continue;
    lo = Math.min(lo, minutesOf(i.start));
    const endMins = dateOf(i.end) === dateOf(i.start) ? minutesOf(i.end) : 24 * 60;
    hi = Math.max(hi, endMins);
  }
  return [Math.floor(lo / 60) * 60, Math.min(24 * 60, Math.ceil(hi / 60) * 60)];
}

/** Duration in wall minutes, so a dragged session keeps its length on the clock face. */
export const durationOf = (i: { start: Wall; end: Wall }) => wallDiff(i.start, i.end);
