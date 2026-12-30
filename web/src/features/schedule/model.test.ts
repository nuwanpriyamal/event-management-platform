import { describe, expect, it } from "vitest";
import { ApiError, type Session } from "@/api/client";
import { dependencyEdges, draftsReducer, overlay, predictConflicts, type Drafts } from "./model";
import { mondayOf, wallAt, wallDiff } from "@/lib/time";

const s = (id: string, start: string, end: string, extra: Partial<Session> = {}): Session => ({
  id, event_id: "e", title: id, description: null, room_id: "A", series_id: null, occurrence_local: null,
  starts_at: start + ":00Z", ends_at: end + ":00Z", starts_at_local: start + ":00+00:00", ends_at_local: end + ":00+00:00",
  timezone: "UTC", speaker_ids: [], depends_on: [], version: 1, ...extra,
});

const problem = (status: number, code: string, details?: object) =>
  new ApiError(status, { type: "about:blank", title: code, status, code, details: details as Record<string, unknown> });

describe("drafts", () => {
  const talk = s("talk", "2027-03-02T09:00", "2027-03-02T10:00");
  const target = { local_start: "2027-03-02T11:00", local_end: "2027-03-02T12:00", room_id: "B" };

  it("shows a saving move at the target, and nothing at the old slot", () => {
    const d = draftsReducer({}, { type: "start", session: talk, target });
    const items = overlay([talk], d);
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ start: "2027-03-02T11:00", roomId: "B", state: "saving" });
  });

  it("on rejection puts the session back where the server has it and keeps the attempt", () => {
    let d: Drafts = draftsReducer({}, { type: "start", session: talk, target });
    d = draftsReducer(d, { type: "failed", sessionId: "talk", error: problem(409, "room_conflict", { conflicts: [], free_rooms: [{ id: "C", event_id: "e", name: "C", capacity: null }] }) });
    const items = overlay([talk], d);
    expect(items.map((i) => [i.state, i.start, i.roomId])).toEqual([
      ["saved", "2027-03-02T09:00", "A"],
      ["rejected-ghost", "2027-03-02T11:00", "B"],
    ]);
    expect(d.talk?.rejection).toMatchObject({ kind: "room_conflict", freeRooms: [{ id: "C" }] });
  });

  it("a stale edit carries the server's current session", () => {
    let d: Drafts = draftsReducer({}, { type: "start", session: talk, target });
    const current = { ...talk, title: "Renamed by someone", version: 2 };
    d = draftsReducer(d, { type: "failed", sessionId: "talk", error: problem(412, "version_mismatch", { current }) });
    expect(d.talk?.rejection).toMatchObject({ kind: "stale", current: { version: 2 } });
  });

  it("a confirmed save removes the draft", () => {
    const d = draftsReducer(draftsReducer({}, { type: "start", session: talk, target }), { type: "saved", sessionId: "talk" });
    expect(d).toEqual({});
  });
});

describe("conflict prediction", () => {
  it("flags the room and a shared speaker, but not ghosts", () => {
    const a = s("a", "2027-03-02T09:00", "2027-03-02T10:00");
    const b = s("b", "2027-03-02T09:30", "2027-03-02T10:30", { room_id: "B", speaker_ids: ["sp"] });
    const moving = s("m", "2027-03-02T13:00", "2027-03-02T14:00", { room_id: "C", speaker_ids: ["sp"] });
    const hits = predictConflicts(overlay([a, b, moving], {}), moving, { start: "2027-03-02T09:15", end: "2027-03-02T09:45", roomId: "A" });
    expect(hits.map((h) => [h.session.id, h.why])).toEqual([["a", "room"], ["b", "speaker"]]);
  });

  it("back-to-back is not a conflict", () => {
    const a = s("a", "2027-03-02T09:00", "2027-03-02T10:00");
    const m = s("m", "2027-03-02T13:00", "2027-03-02T14:00");
    expect(predictConflicts(overlay([a, m], {}), m, { start: "2027-03-02T10:00", end: "2027-03-02T11:00", roomId: "A" })).toEqual([]);
  });
});

describe("dependencies", () => {
  it("marks an edge violated when the dependent starts before the prerequisite ends", () => {
    const a = s("a", "2027-03-02T09:00", "2027-03-02T10:00");
    const ok = s("ok", "2027-03-02T10:00", "2027-03-02T11:00", { depends_on: ["a"] });
    const bad = s("bad", "2027-03-02T09:30", "2027-03-02T10:30", { depends_on: ["a"], room_id: "B" });
    const edges = dependencyEdges(overlay([a, ok, bad], {}));
    expect(edges.map((e) => [e.to.session.id, e.violated])).toEqual([["ok", false], ["bad", true]]);
  });

  it("uses instants, not wall times, for confirmed rows", () => {
    // Fall-back night: 01:30 happens twice. Wall times say b starts before a ends; instants say it does not.
    const a = s("a", "2027-11-07T01:00", "2027-11-07T01:45", { starts_at: "2027-11-07T05:00:00Z", ends_at: "2027-11-07T05:45:00Z" });
    const b = s("b", "2027-11-07T01:30", "2027-11-07T02:00", { starts_at: "2027-11-07T06:30:00Z", ends_at: "2027-11-07T07:00:00Z", depends_on: ["a"] });
    expect(dependencyEdges(overlay([a, b], {}))[0]?.violated).toBe(false);
  });
});

describe("wall time", () => {
  it("does calendar arithmetic without the browser zone", () => {
    expect(mondayOf("2027-03-28")).toBe("2027-03-22");
    expect(wallAt("2027-03-28", 25 * 60 + 30)).toBe("2027-03-29T01:30");
    expect(wallDiff("2027-03-28T23:30", "2027-03-29T00:30")).toBe(60);
  });
});
