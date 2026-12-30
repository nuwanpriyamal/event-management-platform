import { queryOptions } from "@tanstack/react-query";
import { api, unwrap, type Session } from "./client";

// Query keys are hierarchical so one invalidation can cover a whole event:
// ["event", id] covers the event, its rooms, every week of sessions and invitations.
export const keys = {
  me: ["me"] as const,
  events: ["events"] as const,
  event: (id: string) => ["event", id] as const,
  rooms: (id: string) => ["event", id, "rooms"] as const,
  sessions: (id: string) => ["event", id, "sessions"] as const,
  week: (id: string, from: string, to: string) => ["event", id, "sessions", from, to] as const,
  invitations: (id: string, filters: object) => ["event", id, "invitations", filters] as const,
};

export const meQuery = queryOptions({
  queryKey: keys.me,
  queryFn: async () => unwrap(await api.GET("/me")),
  staleTime: 60_000,
});

export const eventsQuery = queryOptions({
  queryKey: keys.events,
  queryFn: async () => unwrap(await api.GET("/events", { params: { query: { limit: 200 } } })),
});

export const eventQuery = (id: string) =>
  queryOptions({
    queryKey: keys.event(id),
    queryFn: async () => unwrap(await api.GET("/events/{eventID}", { params: { path: { eventID: id } } })),
  });

export const roomsQuery = (id: string) =>
  queryOptions({
    queryKey: keys.rooms(id),
    queryFn: async () => unwrap(await api.GET("/events/{eventID}/rooms", { params: { path: { eventID: id } } })).items,
  });

/** All sessions overlapping [from, to), following cursors (a week fits in a page or two). */
export const weekQuery = (id: string, from: string, to: string) =>
  queryOptions({
    queryKey: keys.week(id, from, to),
    queryFn: async () => {
      const out: Session[] = [];
      let cursor: string | undefined;
      for (let i = 0; i < 20; i++) {
        const page = unwrap(
          await api.GET("/events/{eventID}/sessions", {
            params: { path: { eventID: id }, query: { from, to, limit: 200, cursor, include: "room" } },
          }),
        );
        out.push(...page.items);
        if (!page.next_cursor) break;
        cursor = page.next_cursor;
      }
      return out;
    },
  });
