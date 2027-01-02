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
import { useMemo, useState } from "react";
import { z } from "zod";
import { auth, type Event } from "@/api/client";
import { login, logout } from "@/api/login";
import { eventQuery, eventsQuery, meQuery, roomsQuery, weekQuery, keys } from "@/api/queries";
import { Badge } from "@/components/ui/badge";
import { Avatar, EmptyArt, EventCover, Logo, LoginHero, categoryOf } from "@/components/art";
import { Button } from "@/components/ui/button";
import { Input, Select } from "@/components/ui/input";
import { AgentPanel } from "@/features/agent/AgentPanel";
import { InvitationsList, invitationsQuery } from "@/features/invitations/InvitationsList";
import { ScheduleWeek } from "@/features/schedule/ScheduleWeek";
import { AddSessionButton } from "@/features/schedule/AddSession";
import { NewEventForm } from "@/features/events/NewEventForm";
import { PeoplePage } from "@/features/manage/People";
import { HistoryPage } from "@/features/manage/History";
import { SettingsPage } from "@/features/manage/Settings";
import { can } from "@/lib/perms";
import { addDays, dayLabel, mondayOf, weekRange } from "@/lib/time";
import { cn } from "@/lib/utils";
import {
  Bot,
  CalendarDays,
  CalendarPlus,
  CalendarRange,
  ChevronLeft,
  ChevronRight,
  Clock3,
  Globe2,
  History as HistoryIcon,
  LayoutGrid,
  LogOut,
  Mail,
  Search,
  Settings as SettingsIcon,
  ShieldCheck,
  Sparkles,
  Users,
} from "lucide-react";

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
  validateSearch: z.object({ q: z.string().optional(), role: z.enum(["admin", "contributor", "attendee"]).optional() }),
  loader: ({ context }) => context.queryClient.ensureQueryData(eventsQuery),
  component: EventsPage,
});

const newEventRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/events/new",
  component: NewEventPage,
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

const peopleRoute = createRoute({ getParentRoute: () => eventRoute, path: "/people", component: () => <EventTab page={PeoplePage} /> });
const historyRoute = createRoute({ getParentRoute: () => eventRoute, path: "/history", component: () => <EventTab page={HistoryPage} /> });
const settingsRoute = createRoute({ getParentRoute: () => eventRoute, path: "/settings", component: () => <EventTab page={SettingsPage} /> });

function EventTab({ page: Page }: { page: (p: { event: Event }) => React.ReactNode }) {
  const { eventId } = eventRoute.useParams();
  const { data: event } = useSuspenseQuery(eventQuery(eventId));
  return <Page event={event} />;
}

const routeTree = rootRoute.addChildren([
  loginRoute,
  appRoute.addChildren([eventsRoute, newEventRoute, eventRoute.addChildren([eventIndexRoute, scheduleRoute, invitationsRoute, peopleRoute, historyRoute, settingsRoute, agentRoute])]),
]);

export function makeRouter(queryClient: QueryClient) {
  return createRouter({
    routeTree,
    context: { queryClient },
    defaultPreload: "intent",
    // The query cache owns freshness; the router should always ask it.
    defaultPreloadStaleTime: 0,
    defaultErrorComponent: ({ error }) => <ErrorView message={(error as Error).message} />,
    defaultPendingComponent: () => (
      <div className="flex flex-col gap-4 p-2">
        <div className="h-32 animate-pulse rounded-2xl bg-muted" />
        <div className="h-64 animate-pulse rounded-2xl bg-muted" />
      </div>
    ),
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
  { email: "alice@example.com", name: "Alice Admin", role: "admin", note: "Full control on the featured events" },
  { email: "bob@example.com", name: "Bob Contributor", role: "contributor", note: "Manages sessions, invites attendees" },
  { email: "carol@example.com", name: "Carol Attendee", role: "attendee", note: "Read-only; never sees emails" },
];

const roleTone: Record<string, string> = {
  admin: "bg-indigo-100 text-indigo-800 dark:bg-indigo-500/20 dark:text-indigo-200",
  contributor: "bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-200",
  attendee: "bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-200",
};

function RolePill({ role, className }: { role: string; className?: string }) {
  return <span className={cn("inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium capitalize", roleTone[role] ?? "bg-muted", className)}>{role}</span>;
}

const fmtDate = (local: string) =>
  new Date(local.slice(0, 10) + "T00:00:00Z").toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });

/** True when the event's UTC offset differs at start and end: it spans a DST change. */
const crossesDst = (e: { starts_at_local: string; ends_at_local: string }) => e.starts_at_local.slice(19) !== e.ends_at_local.slice(19);

function LoginPage() {
  const { redirect: to } = loginRoute.useSearch();
  const router = useRouter();
  const [email, setEmail] = useState("alice@example.com");
  const [password, setPassword] = useState("events-demo-pass");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  return (
    <div className="grid min-h-screen lg:grid-cols-2">
      <div className="relative hidden flex-col justify-between overflow-hidden bg-gradient-to-br from-indigo-600 via-violet-600 to-fuchsia-600 p-10 text-white lg:flex">
        <div className="flex items-center gap-2 text-lg font-semibold">
          <Logo className="size-8" /> Event Platform
        </div>
        <div className="flex flex-col items-center gap-8">
          <LoginHero />
          <div className="max-w-md text-center">
            <h2 className="text-2xl font-semibold">Plan every session, in every time zone.</h2>
            <p className="mt-2 text-white/80">
              Drag sessions across the week, see conflicts before they happen, and let an assistant do the busywork — with your approval.
            </p>
          </div>
        </div>
        <div className="flex gap-6 text-sm text-white/80">
          <span className="flex items-center gap-1.5"><Globe2 className="size-4" /> DST-safe scheduling</span>
          <span className="flex items-center gap-1.5"><ShieldCheck className="size-4" /> Per-event roles</span>
          <span className="flex items-center gap-1.5"><Sparkles className="size-4" /> Agent with approvals</span>
        </div>
      </div>

      <div className="flex items-center justify-center p-6">
        <div className="fade-up w-full max-w-sm">
          <div className="mb-8 flex items-center gap-2 lg:hidden">
            <Logo className="size-8" /> <span className="text-lg font-semibold">Event Platform</span>
          </div>
          <h1 className="text-2xl font-semibold">Welcome back</h1>
          <p className="mt-1 text-sm text-muted-foreground">Sign in to manage your events.</p>
          <form
            className="mt-6 flex flex-col gap-3"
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
            <label className="text-sm font-medium">
              Email
              <Input className="mt-1 h-10" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" />
            </label>
            <label className="text-sm font-medium">
              Password
              <Input className="mt-1 h-10" value={password} onChange={(e) => setPassword(e.target.value)} type="password" autoComplete="current-password" />
            </label>
            <Button className="mt-1 h-10" disabled={busy}>
              {busy ? "Signing in…" : "Sign in"}
            </Button>
            {error && <div className="rounded-md bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div>}
          </form>

          <div className="mt-8">
            <div className="mb-2 text-xs font-medium tracking-wide text-muted-foreground uppercase">Demo accounts · password events-demo-pass</div>
            <div className="flex flex-col gap-2">
              {PERSONAS.map((p) => (
                <button
                  key={p.email}
                  type="button"
                  onClick={() => {
                    setEmail(p.email);
                    setPassword("events-demo-pass");
                  }}
                  className={cn(
                    "flex items-center gap-3 rounded-xl border bg-card p-2.5 text-left transition hover:border-primary/50 hover:shadow-sm",
                    email === p.email && "border-primary ring-2 ring-primary/20",
                  )}
                >
                  <Avatar name={p.name} />
                  <span className="min-w-0 flex-1">
                    <span className="block text-sm font-medium">{p.name}</span>
                    <span className="block truncate text-xs text-muted-foreground">{p.note}</span>
                  </span>
                  <RolePill role={p.role} />
                </button>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function AppShell() {
  const { data: me } = useSuspenseQuery(meQuery);
  const { queryClient } = appRoute.useRouteContext();
  const navigate = useNavigate();
  const name = me.display_name || me.email || "You";
  return (
    <div className="flex min-h-screen">
      <aside className="sticky top-0 hidden h-screen w-60 shrink-0 flex-col border-r bg-sidebar p-4 md:flex">
        <Link to="/" search={{}} className="mb-6 flex items-center gap-2 px-2 font-semibold">
          <Logo className="size-7" /> Event Platform
        </Link>
        <nav className="flex flex-col gap-1 text-sm">
          <Link
            to="/"
            search={{}}
            className="flex items-center gap-2 rounded-lg px-3 py-2 text-muted-foreground hover:bg-muted hover:text-foreground"
            activeOptions={{ exact: true }}
            activeProps={{ className: "bg-secondary !text-secondary-foreground font-medium" }}
          >
            <LayoutGrid className="size-4" /> All events
          </Link>
          <Link
            to="/events/new"
            className="flex items-center gap-2 rounded-lg px-3 py-2 text-muted-foreground hover:bg-muted hover:text-foreground"
            activeProps={{ className: "bg-secondary !text-secondary-foreground font-medium" }}
          >
            <CalendarPlus className="size-4" /> New event
          </Link>
        </nav>
        <div className="mt-6 rounded-xl bg-gradient-to-br from-indigo-50 to-fuchsia-50 p-3 text-xs text-indigo-900 dark:from-indigo-500/10 dark:to-fuchsia-500/10 dark:text-indigo-200">
          <div className="mb-1 flex items-center gap-1 font-semibold">
            <Sparkles className="size-3.5" /> Tip
          </div>
          Times are always shown in the event's own time zone, so everyone sees the same schedule.
        </div>
        <div className="mt-auto flex items-center gap-2 rounded-xl border bg-card p-2">
          <Avatar name={name} />
          <div className="min-w-0 flex-1">
            <div className="truncate text-sm font-medium">{me.display_name}</div>
            <div className="truncate text-xs text-muted-foreground">{me.email}</div>
          </div>
          <Button
            size="icon"
            variant="ghost"
            className="size-8"
            title="Sign out"
            onClick={async () => {
              await logout();
              queryClient.clear();
              void navigate({ to: "/login", search: {} });
            }}
          >
            <LogOut className="size-4" />
          </Button>
        </div>
      </aside>
      <div className="min-w-0 flex-1">
        <header className="flex items-center gap-2 border-b bg-sidebar px-4 py-2 md:hidden">
          <Link to="/" search={{}} className="flex items-center gap-2 font-semibold">
            <Logo className="size-6" /> Event Platform
          </Link>
          <Button
            size="sm"
            variant="ghost"
            className="ml-auto"
            onClick={async () => {
              await logout();
              queryClient.clear();
              void navigate({ to: "/login", search: {} });
            }}
          >
            <LogOut className="size-4" />
          </Button>
        </header>
        <main className="mx-auto max-w-[1600px] p-4 md:p-6">
          <Outlet />
        </main>
      </div>
    </div>
  );
}

function EventsPage() {
  const { data } = useSuspenseQuery(eventsQuery);
  const { data: me } = useSuspenseQuery(meQuery);
  const search = eventsRoute.useSearch();
  const navigate = useNavigate({ from: eventsRoute.fullPath });
  const shown = useMemo(
    () =>
      data.items.filter(
        (e) => (!search.q || e.title.toLowerCase().includes(search.q.toLowerCase())) && (!search.role || e.my_role === search.role),
      ),
    [data.items, search.q, search.role],
  );
  const counts = { admin: 0, contributor: 0, attendee: 0 } as Record<string, number>;
  data.items.forEach((e) => (counts[e.my_role] = (counts[e.my_role] ?? 0) + 1));
  return (
    <div className="fade-up flex flex-col gap-6">
      <div className="relative overflow-hidden rounded-2xl bg-gradient-to-r from-indigo-600 via-violet-600 to-fuchsia-600 p-6 text-white">
        <div className="relative z-10">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div>
              <div className="text-sm text-white/80">Hello, {me.display_name?.split(" ")[0] ?? "there"} 👋</div>
              <h1 className="mt-1 text-2xl font-semibold">Your events</h1>
            </div>
            <Button asChild className="bg-white text-indigo-700 shadow hover:bg-white/90">
              <Link to="/events/new">
                <CalendarPlus className="size-4" /> New event
              </Link>
            </Button>
          </div>
          <div className="mt-4 flex flex-wrap gap-3 text-sm">
            <Stat icon={CalendarDays} label="events" value={data.items.length} />
            <Stat icon={ShieldCheck} label="as admin" value={counts.admin ?? 0} />
            <Stat icon={Users} label="as contributor" value={counts.contributor ?? 0} />
            <Stat icon={Globe2} label="time zones" value={new Set(data.items.map((e) => e.timezone)).size} />
          </div>
        </div>
        <CalendarRange className="absolute -right-6 -bottom-8 size-48 text-white/10" strokeWidth={1} />
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative">
          <Search className="absolute top-2.5 left-3 size-4 text-muted-foreground" />
          <Input
            className="h-9 w-72 pl-9"
            placeholder="Search events…"
            defaultValue={search.q}
            onChange={(e) => void navigate({ search: (s) => ({ ...s, q: e.target.value || undefined }), replace: true })}
          />
        </div>
        <div className="flex rounded-lg border bg-card p-0.5 text-sm">
          {([undefined, "admin", "contributor", "attendee"] as const).map((r) => (
            <button
              key={r ?? "all"}
              onClick={() => void navigate({ search: (s) => ({ ...s, role: r }) })}
              className={cn("rounded-md px-3 py-1 capitalize", search.role === r ? "bg-primary text-primary-foreground" : "text-muted-foreground hover:text-foreground")}
            >
              {r ?? "all"}
            </button>
          ))}
        </div>
        <span className="ml-auto text-sm text-muted-foreground">{shown.length} shown</span>
      </div>

      {shown.length === 0 ? (
        <Empty title="No events match" body="Try a different search or role, or create a new event." />
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
          {shown.map((e) => (
            <Link
              key={e.id}
              to="/events/$eventId/schedule"
              params={{ eventId: e.id }}
              search={{}}
              className="group overflow-hidden rounded-2xl border bg-card shadow-xs transition hover:-translate-y-0.5 hover:shadow-md"
            >
              <EventCover id={e.id} title={e.title} className="h-32" iconSize={36} />
              <div className="flex flex-col gap-2 p-4">
                <div className="flex items-start justify-between gap-2">
                  <h3 className="leading-snug font-semibold group-hover:text-primary">{e.title}</h3>
                  <RolePill role={e.my_role} />
                </div>
                <div className="flex flex-col gap-1 text-xs text-muted-foreground">
                  <span className="flex items-center gap-1.5">
                    <CalendarDays className="size-3.5" /> {fmtDate(e.starts_at_local)} – {fmtDate(e.ends_at_local)}
                  </span>
                  <span className="flex items-center gap-1.5">
                    <Globe2 className="size-3.5" /> {e.timezone}
                  </span>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  <Badge variant="outline">{categoryOf(e.title).label}</Badge>
                  {crossesDst(e) && (
                    <Badge variant="warning">
                      <Clock3 className="mr-1 size-3" /> crosses a DST change
                    </Badge>
                  )}
                </div>
              </div>
            </Link>
          ))}
        </div>
      )}
    </div>
  );
}

function ErrorView({ message }: { message: string }) {
  return (
    <div className="mx-auto mt-16 flex max-w-md flex-col items-center gap-3 rounded-2xl border bg-card p-8 text-center shadow-xs">
      <EmptyArt className="w-40 text-foreground" />
      <div className="text-lg font-semibold">Something's not right</div>
      <div className="text-sm text-muted-foreground first-letter:uppercase">{message}. It may have been removed, or you may not have access to it.</div>
      <Button asChild>
        <a href="/">Back to your events</a>
      </Button>
    </div>
  );
}

function NewEventPage() {
  const navigate = useNavigate();
  return (
    <NewEventForm
      onCancel={() => void navigate({ to: "/", search: {} })}
      onCreated={(e) => void navigate({ to: "/events/$eventId/schedule", params: { eventId: e.id }, search: {} })}
    />
  );
}

function Stat({ icon: Icon, label, value }: { icon: typeof CalendarDays; label: string; value: number }) {
  return (
    <span className="flex items-center gap-2 rounded-xl bg-white/15 px-3 py-1.5 ring-1 ring-white/20 backdrop-blur-sm">
      <Icon className="size-4" /> <b>{value}</b> {label}
    </span>
  );
}

export function Empty({ title, body }: { title: string; body?: string }) {
  return (
    <div className="flex flex-col items-center gap-2 rounded-2xl border border-dashed p-10 text-center text-muted-foreground">
      <EmptyArt className="w-40 text-foreground" />
      <div className="font-medium text-foreground">{title}</div>
      {body && <div className="text-sm">{body}</div>}
    </div>
  );
}

function EventLayout() {
  const { eventId } = eventRoute.useParams();
  const { data: event } = useSuspenseQuery(eventQuery(eventId));
  const { data: rooms } = useQuery(roomsQuery(eventId));
  const canInvite = can(event, "invitation.read");
  const tab = "flex items-center gap-2 rounded-lg px-3 py-2 text-sm text-muted-foreground transition hover:bg-muted hover:text-foreground";
  const active = { className: "bg-card !text-foreground font-medium shadow-sm ring-1 ring-border" };
  return (
    <div className="fade-up flex flex-col gap-4">
      <div className="overflow-hidden rounded-2xl border bg-card shadow-xs">
        <div className="relative">
          <EventCover id={event.id} title={event.title} className="h-28 md:h-36" iconSize={40} />
          <Link to="/" search={{}} className="absolute top-3 left-3 flex items-center gap-1 rounded-full bg-black/25 px-3 py-1 text-xs text-white backdrop-blur hover:bg-black/40">
            <ChevronLeft className="size-3.5" /> All events
          </Link>
        </div>
        <div className="flex flex-wrap items-center gap-x-6 gap-y-2 p-4">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="text-xl font-semibold">{event.title}</h1>
              <RolePill role={event.my_role} />
              {crossesDst(event) && <Badge variant="warning">crosses a DST change</Badge>}
            </div>
            {event.description && <p className="mt-1 line-clamp-2 max-w-3xl text-sm text-muted-foreground">{event.description}</p>}
          </div>
          <div className="ml-auto flex flex-wrap gap-4 text-sm text-muted-foreground">
            <span className="flex items-center gap-1.5">
              <CalendarDays className="size-4" /> {event.starts_at_local.slice(0, 16).replace("T", " ")} → {event.ends_at_local.slice(0, 16).replace("T", " ")}
            </span>
            <span className="flex items-center gap-1.5">
              <Globe2 className="size-4" /> {event.timezone}
            </span>
            {rooms && (
              <span className="flex items-center gap-1.5">
                <LayoutGrid className="size-4" /> {rooms.length} rooms
              </span>
            )}
          </div>
        </div>
        <nav className="flex flex-wrap gap-1 border-t bg-muted/40 px-3 py-2">
          <Link to="/events/$eventId/schedule" params={{ eventId }} search={{}} className={tab} activeProps={active}>
            <CalendarRange className="size-4" /> Schedule
          </Link>
          {canInvite && (
            <Link to="/events/$eventId/invitations" params={{ eventId }} search={{}} className={tab} activeProps={active}>
              <Mail className="size-4" /> Invitations
            </Link>
          )}
          {(can(event, "member.read") || event.my_permissions.some((x) => x.startsWith("invitation.create."))) && (
            <Link to="/events/$eventId/people" params={{ eventId }} className={tab} activeProps={active}>
              <Users className="size-4" /> People
            </Link>
          )}
          {can(event, "audit.read") && (
            <Link to="/events/$eventId/history" params={{ eventId }} className={tab} activeProps={active}>
              <HistoryIcon className="size-4" /> History
            </Link>
          )}
          <Link to="/events/$eventId/agent" params={{ eventId }} search={{}} className={tab} activeProps={active}>
            <Bot className="size-4" /> Assistant
          </Link>
          {(can(event, "event.update") || can(event, "room.write") || can(event, "event.delete")) && (
            <Link to="/events/$eventId/settings" params={{ eventId }} className={cn(tab, "ml-auto")} activeProps={active}>
              <SettingsIcon className="size-4" /> Settings
            </Link>
          )}
        </nav>
      </div>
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
  const canEdit = can(event, "session.write");
  return (
    <div className="flex flex-col gap-3 rounded-2xl border bg-card p-4 shadow-xs">
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex items-center rounded-lg border">
          <Button asChild size="icon" variant="ghost" className="size-8 rounded-r-none">
            <Link to="." search={{ week: addDays(monday, -7) }} title="Previous week">
              <ChevronLeft className="size-4" />
            </Link>
          </Button>
          <span className="border-x px-3 text-sm font-medium">
            {dayLabel(monday)} – {dayLabel(addDays(monday, 6))}, {monday.slice(0, 4)}
          </span>
          <Button asChild size="icon" variant="ghost" className="size-8 rounded-l-none">
            <Link to="." search={{ week: addDays(monday, 7) }} title="Next week">
              <ChevronRight className="size-4" />
            </Link>
          </Button>
        </div>
        <Button asChild size="sm" variant="outline">
          <Link to="." search={{}}>
            Jump to event start
          </Link>
        </Button>
        {isFetching && <span className="text-xs text-muted-foreground">refreshing…</span>}
        <span className="ml-auto text-xs text-muted-foreground">
          {(sessions ?? []).length} sessions this week
          {!canEdit && " · read-only for your role"}
        </span>
        {canEdit && <AddSessionButton event={event} rooms={rooms} sessions={sessions ?? []} defaultDate={event.starts_at_local.slice(0, 10)} />}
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
  const chip = (active: boolean) =>
    cn("rounded-md px-3 py-1 text-sm capitalize", active ? "bg-primary text-primary-foreground" : "text-muted-foreground hover:text-foreground");
  return (
    <div className="flex flex-col gap-3 rounded-2xl border bg-card p-4 shadow-xs">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative">
          <Search className="absolute top-2.5 left-3 size-4 text-muted-foreground" />
          <Input
            className="h-9 w-72 pl-9"
            placeholder="Email starts with… (Enter)"
            defaultValue={search.q}
            onKeyDown={(e) => {
              if (e.key === "Enter") setFilter({ q: (e.target as HTMLInputElement).value || undefined });
            }}
          />
        </div>
        <div className="flex rounded-lg border p-0.5">
          {([undefined, "pending", "accepted", "revoked"] as const).map((st) => (
            <button key={st ?? "any"} className={chip(search.status === st)} onClick={() => setFilter({ status: st })}>
              {st ?? "any status"}
            </button>
          ))}
        </div>
        <Select value={search.role ?? ""} onChange={(e) => setFilter({ role: e.target.value || undefined })}>
          <option value="">Any role</option>
          <option value="attendee">Attendee</option>
          <option value="contributor">Contributor</option>
          <option value="admin">Admin</option>
        </Select>
      </div>
      <div className="flex items-center gap-2 rounded-lg bg-secondary px-3 py-2 text-xs text-secondary-foreground">
        <Sparkles className="size-3.5" /> The address bar keeps your filters and scroll position — copy it to share exactly this view.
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
