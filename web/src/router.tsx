import { QueryClient, useQuery, useSuspenseQuery } from "@tanstack/react-query";
import {
  Link,
  Outlet,
  createRootRouteWithContext,
  createRoute,
  createRouter,
  redirect,
  useNavigate,
  useRouter,
} from "@tanstack/react-router";
import { useState } from "react";
import { z } from "zod";
import { auth } from "@/api/client";
import { login, logout } from "@/api/login";
import { eventQuery, eventsQuery, meQuery, roomsQuery, weekQuery, keys } from "@/api/queries";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input, Select } from "@/components/ui/input";
import { AgentPanel } from "@/features/agent/AgentPanel";
import { InvitationsList, invitationsQuery } from "@/features/invitations/InvitationsList";
import { ScheduleWeek } from "@/features/schedule/ScheduleWeek";
import { addDays, dayLabel, mondayOf, weekRange } from "@/lib/time";

// Data loading, decided per route:
// - Route loaders prefetch with ensureQueryData, so navigation starts every
//   request at once (no component waterfalls) and a shared link renders
//   complete on first paint.
// - Components read the same cache with useSuspenseQuery and the same keys.
// - Mutations invalidate by key prefix (["event", id] ...); the cache then
//   refetches whatever is on screen. Nothing is patched by hand except the
//   one row a successful save returns.
// - Search params (week, room, filters, cursor, run) are validated by zod and
//   are the only state needed to reproduce a view.

type Ctx = { queryClient: QueryClient };

const rootRoute = createRootRouteWithContext<Ctx>()({
  component: () => <Outlet />,
});

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/login",
  validateSearch: z.object({ redirect: z.string().optional() }),
  component: LoginPage,
});

// Everything else requires a session.
const appRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: "app",
  beforeLoad: ({ location }) => {
    if (!auth.token) throw redirect({ to: "/login", search: { redirect: location.href } });
  },
  loader: ({ context }) => context.queryClient.ensureQueryData(meQuery),
  component: AppShell,
});

const eventsRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/",
  loader: ({ context }) => context.queryClient.ensureQueryData(eventsQuery),
  component: EventsPage,
});

const eventRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/events/$eventId",
  loader: ({ context, params }) => context.queryClient.ensureQueryData(eventQuery(params.eventId)),
  component: EventLayout,
});

const eventIndexRoute = createRoute({
  getParentRoute: () => eventRoute,
  path: "/",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/events/$eventId/schedule", params, search: {} });
  },
});

const date = z.string().regex(/^\d{4}-\d{2}-\d{2}$/);

const scheduleRoute = createRoute({
  getParentRoute: () => eventRoute,
  path: "/schedule",
  validateSearch: z.object({ week: date.optional() }),
  loaderDeps: ({ search }) => ({ week: search.week }),
  loader: async ({ context, params, deps }) => {
    const event = await context.queryClient.ensureQueryData(eventQuery(params.eventId));
    const monday = mondayOf(deps.week ?? event.starts_at_local.slice(0, 10));
    const { from, to } = weekRange(monday);
    await Promise.all([
      context.queryClient.ensureQueryData(roomsQuery(params.eventId)),
      context.queryClient.ensureQueryData(weekQuery(params.eventId, from, to)),
    ]);
    return { monday };
  },
  component: SchedulePage,
});

const invitationsSearch = z.object({
  status: z.enum(["pending", "accepted", "revoked"]).optional(),
  role: z.string().optional(),
  q: z.string().optional(),
  cursor: z.string().optional(),
  before: z.string().optional(),
  row: z.number().int().nonnegative().optional(),
});

const invitationsRoute = createRoute({
  getParentRoute: () => eventRoute,
  path: "/invitations",
  validateSearch: invitationsSearch,
  loaderDeps: ({ search: { status, role, q, cursor, before } }) => ({ status, role, q, cursor, before }),
  loader: ({ context, params, deps: { cursor, before, ...filters } }) =>
    context.queryClient.ensureInfiniteQueryData(invitationsQuery(params.eventId, filters, { cursor, before })),
  component: InvitationsPage,
});

const agentRoute = createRoute({
  getParentRoute: () => eventRoute,
  path: "/agent",
  validateSearch: z.object({ run: z.string().uuid().optional() }),
  component: AgentPage,
});

const routeTree = rootRoute.addChildren([
  loginRoute,
  appRoute.addChildren([eventsRoute, eventRoute.addChildren([eventIndexRoute, scheduleRoute, invitationsRoute, agentRoute])]),
]);

export function makeRouter(queryClient: QueryClient) {
  return createRouter({
    routeTree,
    context: { queryClient },
    defaultPreload: "intent",
    // The query cache owns freshness; the router should always ask it.
    defaultPreloadStaleTime: 0,
    defaultErrorComponent: ({ error }) => <div className="p-6 text-sm text-red-700">{(error as Error).message}</div>,
    defaultPendingComponent: () => <div className="p-6 text-sm text-muted-foreground">Loading…</div>,
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof makeRouter>;
  }
}

// ---------------------------------------------------------------------------
// Pages
// ---------------------------------------------------------------------------

const PERSONAS = [
  ["alice@example.com", "admin on most featured events"],
  ["bob@example.com", "contributor"],
  ["carol@example.com", "attendee"],
];

function LoginPage() {
  const { redirect: to } = loginRoute.useSearch();
  const router = useRouter();
  const [email, setEmail] = useState("alice@example.com");
  const [password, setPassword] = useState("events-demo-pass");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  return (
    <div className="mx-auto mt-24 flex max-w-sm flex-col gap-3">
      <h1 className="text-xl font-semibold">Sign in</h1>
      <form
        className="flex flex-col gap-2"
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          setError(undefined);
          try {
            await login(email, password);
            router.history.push(to ?? "/");
          } catch (err) {
            setError((err as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <Input value={email} onChange={(e) => setEmail(e.target.value)} placeholder="email" autoComplete="username" />
        <Input value={password} onChange={(e) => setPassword(e.target.value)} type="password" placeholder="password" autoComplete="current-password" />
        <Button disabled={busy}>Sign in</Button>
        {error && <div className="text-sm text-red-700">{error}</div>}
      </form>
      <div className="text-xs text-muted-foreground">
        Seeded demo users (password <code>events-demo-pass</code>):
        <ul className="mt-1">
          {PERSONAS.map(([e, r]) => (
            <li key={e}>
              <button className="underline" onClick={() => setEmail(e!)}>
                {e}
              </button>{" "}
              — {r}
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}

function AppShell() {
  const { data: me } = useSuspenseQuery(meQuery);
  const { queryClient } = appRoute.useRouteContext();
  const navigate = useNavigate();
  return (
    <div className="min-h-screen">
      <header className="flex items-center gap-4 border-b px-4 py-2">
        <Link to="/" className="font-semibold">
          Event Platform
        </Link>
        <span className="ml-auto text-sm text-muted-foreground">{me.email ?? me.display_name}</span>
        <Button
          size="sm"
          variant="outline"
          onClick={async () => {
            await logout();
            queryClient.clear();
            void navigate({ to: "/login", search: {} });
          }}
        >
          Sign out
        </Button>
      </header>
      <main className="p-4">
        <Outlet />
      </main>
    </div>
  );
}

function EventsPage() {
  const { data } = useSuspenseQuery(eventsQuery);
  return (
    <div className="flex max-w-4xl flex-col gap-2">
      <h1 className="text-lg font-semibold">Your events</h1>
      <div className="divide-y rounded-lg border">
        {data.items.map((e) => (
          <Link key={e.id} to="/events/$eventId/schedule" params={{ eventId: e.id }} search={{}} className="flex items-center gap-3 px-3 py-2 hover:bg-muted">
            <span className="font-medium">{e.title}</span>
            <span className="text-xs text-muted-foreground">
              {e.starts_at_local.slice(0, 10)} → {e.ends_at_local.slice(0, 10)} · {e.timezone}
            </span>
            <Badge variant="outline" className="ml-auto">
              {e.my_role}
            </Badge>
          </Link>
        ))}
      </div>
    </div>
  );
}

function EventLayout() {
  const { eventId } = eventRoute.useParams();
  const { data: event } = useSuspenseQuery(eventQuery(eventId));
  const tab = "rounded-md px-3 py-1.5 text-sm hover:bg-muted";
  const active = { className: "bg-muted font-medium" };
  const canInvite = event.my_role !== "attendee";
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-lg font-semibold">{event.title}</h1>
        <Badge variant="outline">{event.my_role}</Badge>
        <span className="text-xs text-muted-foreground">
          {event.starts_at_local.slice(0, 16).replace("T", " ")} → {event.ends_at_local.slice(0, 16).replace("T", " ")} · {event.timezone}
        </span>
      </div>
      <nav className="flex gap-1 border-b pb-2">
        <Link to="/events/$eventId/schedule" params={{ eventId }} search={{}} className={tab} activeProps={active}>
          Schedule
        </Link>
        {canInvite && (
          <Link to="/events/$eventId/invitations" params={{ eventId }} search={{}} className={tab} activeProps={active}>
            Invitations
          </Link>
        )}
        <Link to="/events/$eventId/agent" params={{ eventId }} search={{}} className={tab} activeProps={active}>
          Agent
        </Link>
      </nav>
      <Outlet />
    </div>
  );
}

function SchedulePage() {
  const { eventId } = scheduleRoute.useParams();
  const { monday } = scheduleRoute.useLoaderData();
  const { data: event } = useSuspenseQuery(eventQuery(eventId));
  const { data: rooms } = useSuspenseQuery(roomsQuery(eventId));
  const { from, to } = weekRange(monday);
  const week = weekQuery(eventId, from, to);
  // Suspense on first load (the loader already filled it); background refetches keep the old data on screen.
  const { data: sessions, isFetching } = useQuery({ ...week, placeholderData: (prev) => prev });
  const canEdit = event.my_role === "admin" || event.my_role === "contributor";
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-2">
        <Button asChild size="sm" variant="outline">
          <Link to="." search={{ week: addDays(monday, -7) }}>
            ← Previous
          </Link>
        </Button>
        <span className="text-sm font-medium">
          Week of {dayLabel(monday)} {monday.slice(0, 4)}
        </span>
        <Button asChild size="sm" variant="outline">
          <Link to="." search={{ week: addDays(monday, 7) }}>
            Next →
          </Link>
        </Button>
        <Button asChild size="sm" variant="ghost">
          <Link to="." search={{}}>
            Event start
          </Link>
        </Button>
        {isFetching && <span className="text-xs text-muted-foreground">refreshing…</span>}
        {!canEdit && <span className="text-xs text-muted-foreground">Read-only: your role cannot move sessions.</span>}
      </div>
      <ScheduleWeek
        key={monday}
        event={event}
        rooms={rooms}
        sessions={sessions ?? []}
        monday={monday}
        weekKey={week.queryKey}
        canEdit={canEdit}
      />
    </div>
  );
}

function InvitationsPage() {
  const { eventId } = invitationsRoute.useParams();
  const search = invitationsRoute.useSearch();
  const navigate = useNavigate({ from: invitationsRoute.fullPath });
  const filters = { status: search.status, role: search.role, q: search.q };
  const setFilter = (patch: Partial<typeof filters>) =>
    void navigate({ search: (s) => ({ ...s, ...patch, cursor: undefined, before: undefined, row: undefined }) });
  return (
    <div className="flex max-w-5xl flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <Input
          className="w-64"
          placeholder="email starts with…"
          defaultValue={search.q}
          onKeyDown={(e) => {
            if (e.key === "Enter") setFilter({ q: (e.target as HTMLInputElement).value || undefined });
          }}
        />
        <Select value={search.status ?? ""} onChange={(e) => setFilter({ status: (e.target.value || undefined) as typeof search.status })}>
          <option value="">any status</option>
          <option value="pending">pending</option>
          <option value="accepted">accepted</option>
          <option value="revoked">revoked</option>
        </Select>
        <Select value={search.role ?? ""} onChange={(e) => setFilter({ role: e.target.value || undefined })}>
          <option value="">any role</option>
          <option value="attendee">attendee</option>
          <option value="contributor">contributor</option>
          <option value="admin">admin</option>
        </Select>
        <span className="text-xs text-muted-foreground">The URL keeps the filters and your scroll position — copy it to share exactly this view.</span>
      </div>
      <InvitationsList
        key={JSON.stringify(filters)}
        eventId={eventId}
        filters={filters}
        initial={search}
        onPosition={(p) => void navigate({ search: (s) => ({ ...s, ...p }), replace: true })}
      />
    </div>
  );
}

function AgentPage() {
  const { eventId } = agentRoute.useParams();
  const { run } = agentRoute.useSearch();
  const navigate = useNavigate({ from: agentRoute.fullPath });
  return <AgentPanel eventId={eventId} runId={run} onRun={(id) => void navigate({ search: { run: id } })} />;
}

export { keys };
