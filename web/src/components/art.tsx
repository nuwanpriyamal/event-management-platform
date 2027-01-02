import { BookOpen, CalendarDays, Coffee, Mic2, Mountain, Palette, Rocket, Users, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

// Artwork drawn in code: no downloaded images, so the app works offline and
// carries no licensing questions. Covers are generated from the event's id
// and title, so each event always gets the same picture.

export function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
  return h >>> 0;
}

type Category = { label: string; icon: LucideIcon; hues: [number, number] };

const CATEGORIES: [RegExp, Category][] = [
  [/book/i, { label: "Book fair", icon: BookOpen, hues: [24, 350] }],
  [/product|launch/i, { label: "Product", icon: Rocket, hues: [250, 200] }],
  [/leader|retreat/i, { label: "Retreat", icon: Mountain, hues: [160, 200] }],
  [/design/i, { label: "Design", icon: Palette, hues: [290, 330] }],
  [/meetup|community/i, { label: "Meetup", icon: Coffee, hues: [35, 15] }],
  [/summit|conference|forum/i, { label: "Conference", icon: Mic2, hues: [230, 265] }],
  [/gathering|wedding|party/i, { label: "Gathering", icon: Users, hues: [330, 280] }],
];

export function categoryOf(title: string): Category {
  for (const [re, c] of CATEGORIES) if (re.test(title)) return c;
  return { label: "Event", icon: CalendarDays, hues: [210, 250] };
}

/** A generated cover: gradient, soft shapes and the category icon. */
export function EventCover({ id, title, className, iconSize = 44 }: { id: string; title: string; className?: string; iconSize?: number }) {
  const h = hash(id + title);
  const cat = categoryOf(title);
  const [a, b] = cat.hues;
  const shift = (h % 30) - 15;
  const Icon = cat.icon;
  const circles = Array.from({ length: 6 }, (_, i) => {
    const v = hash(id + i);
    return { cx: v % 400, cy: (v >> 9) % 200, r: 20 + ((v >> 17) % 70), o: 0.08 + ((v >> 3) % 10) / 60 };
  });
  const gid = `g${h}`;
  return (
    <div className={cn("relative overflow-hidden", className)}>
      <svg viewBox="0 0 400 200" preserveAspectRatio="xMidYMid slice" className="absolute inset-0 h-full w-full" aria-hidden>
        <defs>
          <linearGradient id={gid} x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor={`hsl(${a + shift} 75% 58%)`} />
            <stop offset="1" stopColor={`hsl(${b + shift} 70% 42%)`} />
          </linearGradient>
        </defs>
        <rect width="400" height="200" fill={`url(#${gid})`} />
        {circles.map((c, i) => (
          <circle key={i} cx={c.cx} cy={c.cy} r={c.r} fill="white" opacity={c.o} />
        ))}
        <path d={`M0 ${150 + (h % 30)} Q 100 ${120 + (h % 50)} 200 ${160} T 400 ${140 + (h % 40)} V200 H0 Z`} fill="white" opacity="0.12" />
        {Array.from({ length: 5 }, (_, i) => (
          <line key={i} x1={40 + i * 80} y1="0" x2={i * 80} y2="200" stroke="white" strokeOpacity="0.05" strokeWidth="18" />
        ))}
      </svg>
      <div className="absolute inset-0 flex items-center justify-center">
        <div className="rounded-2xl bg-white/15 p-3 ring-1 ring-white/30 backdrop-blur-sm">
          <Icon className="text-white drop-shadow" style={{ width: iconSize, height: iconSize }} strokeWidth={1.6} />
        </div>
      </div>
    </div>
  );
}

export function Logo({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" className={className} aria-hidden>
      <defs>
        <linearGradient id="logo-g" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#6366f1" />
          <stop offset="1" stopColor="#a855f7" />
        </linearGradient>
      </defs>
      <rect width="32" height="32" rx="8" fill="url(#logo-g)" />
      <rect x="7" y="9" width="18" height="16" rx="3" fill="none" stroke="white" strokeWidth="2" />
      <path d="M7 14h18M12 6v5M20 6v5" stroke="white" strokeWidth="2" strokeLinecap="round" />
      <circle cx="16" cy="19.5" r="2" fill="white" />
    </svg>
  );
}

/** The sign-in illustration: a calendar board, a clock and people. */
export function LoginHero() {
  return (
    <svg viewBox="0 0 480 400" className="h-auto w-full max-w-md" aria-hidden>
      <defs>
        <linearGradient id="hero-card" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="white" stopOpacity="0.95" />
          <stop offset="1" stopColor="white" stopOpacity="0.8" />
        </linearGradient>
      </defs>
      <circle cx="390" cy="70" r="60" fill="white" opacity="0.08" />
      <circle cx="70" cy="330" r="80" fill="white" opacity="0.06" />
      {/* calendar board */}
      <rect x="60" y="70" width="300" height="230" rx="18" fill="url(#hero-card)" />
      <rect x="60" y="70" width="300" height="48" rx="18" fill="#4f46e5" />
      <rect x="60" y="100" width="300" height="18" fill="#4f46e5" />
      <circle cx="100" cy="94" r="6" fill="white" opacity="0.8" />
      <rect x="118" y="88" width="90" height="12" rx="6" fill="white" opacity="0.7" />
      {[0, 1, 2, 3].map((c) => (
        <rect key={c} x={80 + c * 68} y="132" width="56" height="8" rx="4" fill="#c7d2fe" />
      ))}
      {[
        [80, 150, 56, 44, "#818cf8"],
        [148, 150, 56, 70, "#f472b6"],
        [216, 165, 56, 40, "#34d399"],
        [284, 150, 56, 56, "#fbbf24"],
        [80, 205, 56, 60, "#60a5fa"],
        [216, 215, 56, 60, "#a78bfa"],
        [148, 232, 56, 44, "#fb7185"],
        [284, 218, 56, 40, "#2dd4bf"],
      ].map(([x, y, w, h, f], i) => (
        <g key={i}>
          <rect x={x as number} y={y as number} width={w as number} height={h as number} rx="8" fill={f as string} opacity="0.9" />
          <rect x={(x as number) + 8} y={(y as number) + 9} width={(w as number) - 20} height="6" rx="3" fill="white" opacity="0.8" />
        </g>
      ))}
      {/* dependency arrow */}
      <path d="M108 194 C 108 200, 108 200, 108 205" stroke="#312e81" strokeWidth="2" fill="none" />
      {/* clock */}
      <circle cx="380" cy="250" r="48" fill="white" />
      <circle cx="380" cy="250" r="40" fill="none" stroke="#4f46e5" strokeWidth="4" />
      <path d="M380 250 V222 M380 250 L398 262" stroke="#312e81" strokeWidth="4" strokeLinecap="round" />
      <circle cx="380" cy="250" r="4" fill="#312e81" />
      {/* people */}
      {[
        [110, 330, "#fde68a"],
        [160, 340, "#fbcfe8"],
        [210, 328, "#bfdbfe"],
      ].map(([x, y, c], i) => (
        <g key={i}>
          <circle cx={x as number} cy={(y as number) - 22} r="14" fill={c as string} />
          <path d={`M${(x as number) - 22} ${(y as number) + 20} Q ${x} ${(y as number) - 12} ${(x as number) + 22} ${(y as number) + 20} Z`} fill="white" opacity="0.9" />
        </g>
      ))}
      {/* checkmark bubble */}
      <g>
        <rect x="300" y="28" width="120" height="40" rx="20" fill="white" />
        <circle cx="322" cy="48" r="11" fill="#22c55e" />
        <path d="M316 48 l4 4 l8 -8" stroke="white" strokeWidth="3" fill="none" strokeLinecap="round" />
        <rect x="340" y="43" width="62" height="10" rx="5" fill="#c7d2fe" />
      </g>
    </svg>
  );
}

/** Small illustration for empty states. */
export function EmptyArt({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 160 120" className={className} aria-hidden>
      <ellipse cx="80" cy="108" rx="56" ry="6" fill="currentColor" opacity="0.08" />
      <rect x="30" y="20" width="100" height="78" rx="12" fill="currentColor" opacity="0.08" />
      <rect x="30" y="20" width="100" height="20" rx="12" fill="currentColor" opacity="0.15" />
      <rect x="44" y="52" width="30" height="8" rx="4" fill="currentColor" opacity="0.15" />
      <rect x="44" y="66" width="60" height="8" rx="4" fill="currentColor" opacity="0.1" />
      <rect x="44" y="80" width="44" height="8" rx="4" fill="currentColor" opacity="0.1" />
      <circle cx="122" cy="30" r="14" fill="#6366f1" opacity="0.85" />
      <path d="M116 30h12M122 24v12" stroke="white" strokeWidth="3" strokeLinecap="round" />
    </svg>
  );
}

/** Stable pastel color for a person or a room. */
export function hueOf(s: string) {
  return hash(s) % 360;
}

export function Avatar({ name, className }: { name: string; className?: string }) {
  const initials = name
    .replace(/@.*/, "")
    .split(/[\s._-]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((p) => p[0]!.toUpperCase())
    .join("");
  const hue = hueOf(name);
  return (
    <span
      className={cn("inline-flex size-8 shrink-0 items-center justify-center rounded-full text-xs font-semibold", className)}
      style={{ background: `hsl(${hue} 80% 90%)`, color: `hsl(${hue} 60% 30%)` }}
    >
      {initials || "?"}
    </span>
  );
}
