import { useMemo, useState } from "react";
import { useInfiniteQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Loader2, Send, UserMinus, Users } from "lucide-react";
import { api, unwrap, ApiError, type Event, type Schemas } from "@/api/client";
import { Avatar } from "@/components/art";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select, Textarea } from "@/components/ui/input";
import { useToast } from "@/components/toast";
import { can } from "@/lib/perms";

const ROLES = ["admin", "contributor", "attendee"] as const;

export const membersKey = (eventId: string) => ["event", eventId, "members"] as const;

export function useMembers(eventId: string, enabled: boolean) {
  return useInfiniteQuery({
    queryKey: membersKey(eventId),
    enabled,
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) =>
      unwrap(await api.GET("/events/{eventID}/members", { params: { path: { eventID: eventId }, query: { limit: 100, cursor: pageParam } } })),
    getNextPageParam: (p) => p.next_cursor ?? undefined,
  });
}

export function PeoplePage({ event }: { event: Event }) {
  const invitable = ROLES.filter((r) => can(event, `invitation.create.${r}`));
  return (
    <div className="grid gap-4 xl:grid-cols-[1fr_420px]">
      {can(event, "member.read") ? <MembersCard event={event} /> : <div />}
      {invitable.length > 0 && <InviteCard event={event} roles={invitable} />}
    </div>
  );
}

function MembersCard({ event }: { event: Event }) {
  const qc = useQueryClient();
  const toast = useToast();
  const q = useMembers(event.id, true);
  const members = useMemo(() => q.data?.pages.flatMap((p) => p.items) ?? [], [q.data]);
  const manage = can(event, "member.manage");
  const [filter, setFilter] = useState<string>("");
  const shown = filter ? members.filter((m) => m.role === filter) : members;

  const setRole = useMutation({
    mutationFn: async ({ userId, role }: { userId: string; role: string }) =>
      unwrap(await api.PUT("/events/{eventID}/members/{userID}", { params: { path: { eventID: event.id, userID: userId } }, body: { role } })),
    onSuccess: (m) => {
      void qc.invalidateQueries({ queryKey: membersKey(event.id) });
      toast({ tone: "success", title: "Role changed", body: `${m.display_name} is now ${m.role}` });
    },
    onError: (e) => toast({ tone: "error", title: "Role not changed", body: e instanceof ApiError ? (e.problem.detail ?? e.problem.title) : String(e) }),
  });
  const remove = useMutation({
    mutationFn: async (userId: string) =>
      unwrap(await api.DELETE("/events/{eventID}/members/{userID}", { params: { path: { eventID: event.id, userID: userId } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: membersKey(event.id) });
      toast({ tone: "success", title: "Member removed" });
    },
    onError: (e) => toast({ tone: "error", title: "Not removed", body: e instanceof ApiError ? (e.problem.detail ?? e.problem.title) : String(e) }),
  });

  const counts = ROLES.map((r) => [r, members.filter((m) => m.role === r).length] as const);
  return (
    <section className="flex flex-col gap-3 rounded-2xl border bg-card p-5 shadow-xs">
      <div className="flex flex-wrap items-center gap-2">
        <Users className="size-5 text-primary" />
        <h2 className="font-semibold">Members</h2>
        <div className="ml-auto flex rounded-lg border p-0.5 text-xs">
          <button className={`rounded-md px-2.5 py-1 ${!filter ? "bg-primary text-primary-foreground" : "text-muted-foreground"}`} onClick={() => setFilter("")}>
            all {members.length}
            {q.hasNextPage && "+"}
          </button>
          {counts.map(([r, n]) => (
            <button
              key={r}
              className={`rounded-md px-2.5 py-1 capitalize ${filter === r ? "bg-primary text-primary-foreground" : "text-muted-foreground"}`}
              onClick={() => setFilter(r)}
            >
              {r} {n}
            </button>
          ))}
        </div>
      </div>
      {!manage && <p className="text-xs text-muted-foreground">You can see the roster; only admins change roles.</p>}
      <ul className="max-h-[60vh] divide-y overflow-auto rounded-xl border">
        {q.isPending && (
          <li className="p-4">
            <Loader2 className="size-4 animate-spin" />
          </li>
        )}
        {shown.map((m) => (
          <li key={m.id} className="flex items-center gap-3 px-3 py-2 text-sm">
            <Avatar name={m.display_name} />
            <div className="min-w-0 flex-1">
              <div className="truncate font-medium">{m.display_name}</div>
              <div className="truncate text-xs text-muted-foreground">{m.email ?? "email hidden"}</div>
            </div>
            {manage ? (
              <>
                <Select
                  className="h-8 capitalize"
                  value={m.role}
                  disabled={setRole.isPending}
                  onChange={(e) => setRole.mutate({ userId: m.id, role: e.target.value })}
                >
                  {ROLES.map((r) => (
                    <option key={r} value={r}>
                      {r}
                    </option>
                  ))}
                </Select>
                <Button
                  size="icon"
                  variant="ghost"
                  className="size-8 text-red-700 hover:bg-red-50"
                  title="Remove from event"
                  onClick={() => {
                    if (window.confirm(`Remove ${m.display_name} from this event?`)) remove.mutate(m.id);
                  }}
                >
                  <UserMinus className="size-4" />
                </Button>
              </>
            ) : (
              <Badge variant="outline" className="capitalize">
                {m.role}
              </Badge>
            )}
          </li>
        ))}
      </ul>
      {q.hasNextPage && (
        <Button variant="outline" size="sm" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
          {q.isFetchingNextPage ? <Loader2 className="size-4 animate-spin" /> : null} Load more members
        </Button>
      )}
    </section>
  );
}

type InviteResult = Schemas["BulkInviteResult"];

const statusTone: Record<string, "success" | "warning" | "destructive" | "outline"> = {
  created: "success",
  already_invited: "outline",
  already_member: "outline",
  duplicate_in_request: "warning",
  invalid: "destructive",
  forbidden: "destructive",
};

function InviteCard({ event, roles }: { event: Event; roles: readonly string[] }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [text, setText] = useState("");
  const [role, setRole] = useState<string>(roles.includes("attendee") ? "attendee" : roles[0]!);
  // One key per intended batch: a retry of the same batch (e.g. after a
  // network error) reuses it, so the server replays instead of re-sending.
  const [key, setKey] = useState(() => crypto.randomUUID());
  const [result, setResult] = useState<{ data: InviteResult; replayed: boolean } | null>(null);

  const emails = text
    .split(/[\s,;]+/)
    .map((x) => x.trim())
    .filter(Boolean);

  const send = useMutation({
    mutationFn: async () => {
      const r = await api.POST("/events/{eventID}/invitations/bulk", {
        params: { path: { eventID: event.id }, header: { "Idempotency-Key": key } },
        body: { invitations: emails.map((email) => ({ email, role })) },
      });
      return { data: unwrap(r), replayed: r.response.headers.get("Idempotent-Replayed") === "true" };
    },
    onSuccess: (r) => {
      setResult(r);
      void qc.invalidateQueries({ queryKey: ["event", event.id, "invitations"] });
      const created = r.data.summary.created ?? 0;
      toast({ tone: "success", title: r.replayed ? "Already sent (retry recognised)" : `${created} invitation${created === 1 ? "" : "s"} sent` });
      setText("");
      setKey(crypto.randomUUID());
    },
  });
  const err = send.error instanceof ApiError ? send.error : send.error ? new Error(String(send.error)) : null;

  return (
    <section className="flex flex-col gap-3 rounded-2xl border bg-card p-5 shadow-xs">
      <div>
        <h2 className="flex items-center gap-2 font-semibold">
          <Send className="size-5 text-primary" /> Invite people
        </h2>
        <p className="text-sm text-muted-foreground">Paste one or more emails. Each gets its own result; retrying a failed send never emails anyone twice.</p>
      </div>
      <Textarea
        rows={5}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          setKey(crypto.randomUUID()); // a different batch gets a new key
        }}
        placeholder={"ana@example.com\nbruno@example.com, chen@example.com"}
      />
      <div className="flex flex-wrap items-center gap-2">
        <label className="text-sm">
          as{" "}
          <Select className="h-9 capitalize" value={role} onChange={(e) => { setRole(e.target.value); setKey(crypto.randomUUID()); }}>
            {roles.map((r) => (
              <option key={r} value={r}>
                {r}
              </option>
            ))}
          </Select>
        </label>
        <span className="text-xs text-muted-foreground">{emails.length} email{emails.length === 1 ? "" : "s"}</span>
        <Button className="ml-auto" disabled={!emails.length || emails.length > 500 || send.isPending} onClick={() => send.mutate()}>
          {send.isPending ? <Loader2 className="size-4 animate-spin" /> : <Send className="size-4" />} Send invitations
        </Button>
      </div>
      {err && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
          {err instanceof ApiError ? (err.problem.detail ?? err.problem.title) : err.message}
          <Button size="xs" variant="outline" onClick={() => send.mutate()}>
            Retry safely
          </Button>
        </div>
      )}
      {result && (
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap gap-1.5">
            {Object.entries(result.data.summary).map(([k, n]) => (
              <Badge key={k} variant={statusTone[k] ?? "outline"}>
                {k.replaceAll("_", " ")}: {n}
              </Badge>
            ))}
          </div>
          <ul className="max-h-48 divide-y overflow-auto rounded-lg border text-sm">
            {result.data.results.map((r) => (
              <li key={r.index} className="flex items-center gap-2 px-3 py-1.5">
                <span className="truncate">{r.email}</span>
                <Badge className="ml-auto" variant={statusTone[r.status] ?? "outline"}>
                  {r.status.replaceAll("_", " ")}
                </Badge>
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
