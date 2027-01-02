import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { infiniteQueryOptions, useInfiniteQuery } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import { Loader2 } from "lucide-react";
import { api, unwrap, type InvitationPage } from "@/api/client";
import { keys } from "@/api/queries";
import { Badge } from "@/components/ui/badge";
import { Avatar } from "@/components/art";

export const ROW_H = 48;
const PAGE = 100;

export type InvitationFilters = { status?: "pending" | "accepted" | "revoked"; role?: string; q?: string };
/** Where a list starts: after a cursor, before a cursor, or at the top. */
export type Anchor = { cursor?: string; before?: string };

/**
 * The anchor is part of the query key, so a shared link (filters + anchor)
 * fetches exactly the page the sender had at the top of their screen. While
 * scrolling, the URL is updated but the key is not: the list keeps the anchor
 * it was opened with and grows in both directions from there.
 */
export const invitationsQuery = (eventId: string, filters: InvitationFilters, anchor: Anchor) =>
  infiniteQueryOptions({
    queryKey: [...keys.invitations(eventId, filters), anchor],
    initialPageParam: anchor,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await api.GET("/events/{eventID}/invitations", {
          params: { path: { eventID: eventId }, query: { ...filters, ...pageParam, limit: PAGE } },
        }),
      ),
    getNextPageParam: (last: InvitationPage): Anchor | undefined => (last.next_cursor ? { cursor: last.next_cursor } : undefined),
    getPreviousPageParam: (first: InvitationPage): Anchor | undefined => (first.prev_cursor ? { before: first.prev_cursor } : undefined),
  });

type Props = {
  eventId: string;
  filters: InvitationFilters;
  initial: Anchor & { row?: number };
  onPosition: (p: Anchor & { row?: number }) => void;
};

export function InvitationsList({ eventId, filters, initial, onPosition }: Props) {
  // Captured once: later URL updates from scrolling must not refetch the list.
  const [anchor] = useState<Anchor>(() => ({ cursor: initial.cursor, before: initial.before }));
  const q = useInfiniteQuery(invitationsQuery(eventId, filters, anchor));
  const pages = q.data?.pages ?? [];
  const params = (q.data?.pageParams ?? []) as Anchor[];
  const rows = useMemo(() => pages.flatMap((p) => p.items), [pages]);
  const total = pages[0]?.total ?? 0;

  const scrollRef = useRef<HTMLDivElement>(null);
  const v = useVirtualizer({ count: rows.length, getScrollElement: () => scrollRef.current, estimateSize: () => ROW_H, overscan: 12 });

  // Keep the viewport still when a page is prepended above it.
  const firstPageParam = params[0];
  const prevFirst = useRef<{ param?: Anchor; len: number }>({ len: 0 });
  useLayoutEffect(() => {
    const was = prevFirst.current;
    if (was.param && firstPageParam !== was.param && scrollRef.current) {
      const added = rows.length - was.len;
      if (added > 0) scrollRef.current.scrollTop += added * ROW_H;
    }
    prevFirst.current = { param: firstPageParam, len: rows.length };
  }, [firstPageParam, rows.length]);

  // Restore the exact row from a shared link, once.
  const restored = useRef(false);
  useEffect(() => {
    if (!restored.current && rows.length > 0) {
      restored.current = true;
      if (initial.row) v.scrollToIndex(Math.min(initial.row, rows.length - 1), { align: "start" });
    }
  }, [rows.length, initial.row, v]);

  const items = v.getVirtualItems();
  // The visible range, not the rendered one: rendered rows include overscan
  // above the viewport, which would put a shared link 12 rows too early.
  const first = v.range?.startIndex ?? 0;
  const last = v.range?.endIndex ?? 0;

  // Load more in whichever direction the user is heading.
  useEffect(() => {
    if (!rows.length) return;
    if (last > rows.length - 30 && q.hasNextPage && !q.isFetchingNextPage) void q.fetchNextPage();
    if (first < 15 && q.hasPreviousPage && !q.isFetchingPreviousPage && restored.current) void q.fetchPreviousPage();
  }, [first, last, rows.length, q]);

  // Write the position into the URL: the page under the top row and the offset within it.
  useEffect(() => {
    if (!restored.current || !rows.length) return;
    const t = setTimeout(() => {
      let idx = first;
      for (let p = 0; p < pages.length; p++) {
        const n = pages[p]!.items.length;
        if (idx < n || p === pages.length - 1) {
          const a = params[p] ?? {};
          onPosition({ cursor: a.cursor, before: a.before, row: idx || undefined });
          return;
        }
        idx -= n;
      }
    }, 250);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [first]);

  if (q.isPending) return <Loader2 className="m-6 animate-spin" />;
  if (q.isError) return <div className="text-sm text-red-700">{q.error.message}</div>;

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span className="rounded-full bg-primary/10 px-2.5 py-1 text-sm font-semibold text-primary">{total.toLocaleString()} invitations</span>
        {rows.length.toLocaleString()} loaded · only {items.length} rows drawn
        {q.isFetchingPreviousPage && " · loading earlier…"}
        {q.isFetchingNextPage && " · loading more…"}
      </div>
      <div className="grid grid-cols-[1fr_120px_110px_180px] rounded-t-lg border-b bg-muted/50 px-4 py-2 text-xs font-semibold tracking-wide text-muted-foreground uppercase">
        <span>Email</span>
        <span>Role</span>
        <span>Status</span>
        <span>Invited</span>
      </div>
      <div ref={scrollRef} className="-mt-2 overflow-auto rounded-b-lg border border-t-0" style={{ height: "60vh" }} data-testid="invitations-scroll">
        <div style={{ height: v.getTotalSize(), position: "relative" }}>
          {items.map((it) => {
            const r = rows[it.index]!;
            return (
              <div
                key={r.id}
                className="absolute inset-x-0 grid grid-cols-[1fr_120px_110px_180px] items-center border-b px-4 text-sm hover:bg-muted/40"
                style={{ top: it.start, height: ROW_H }}
              >
                <span className="flex min-w-0 items-center gap-3">
                  <Avatar name={r.email ?? "?"} className="size-7 text-[10px]" />
                  <span className="truncate">{r.email ?? <i className="text-muted-foreground">hidden</i>}</span>
                </span>
                <span className="capitalize">{r.role}</span>
                <span>
                  <Badge variant={r.status === "accepted" ? "success" : r.status === "revoked" ? "destructive" : "outline"}>{r.status}</Badge>
                </span>
                <span className="text-xs text-muted-foreground">{new Date(r.created_at).toLocaleString()}</span>
              </div>
            );
          })}
        </div>
      </div>
      {!q.hasPreviousPage && first === 0 && <div className="text-xs text-muted-foreground">Start of list.</div>}
    </div>
  );
}
