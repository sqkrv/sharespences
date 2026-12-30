// Session-only «Недавнее» for the search screen (redesign 2i). Deliberately
// NOT localStorage: search history stays off the device's storage, and the
// list dies with the page, which is enough for a convenience section.
// A row leads with the chain's logo, the bank's one or the category's emoji.
export type RecentEntry = {
  label: string;
  sub?: string;
  to: string;
  chain?: { name: string; logo_url?: string };
  bank?: string;
  emoji?: string;
};

let RECENT: RecentEntry[] = [];

export function pushRecent(e: RecentEntry) {
  RECENT = [e, ...RECENT.filter((r) => r.to !== e.to)].slice(0, 6);
}

export function recentEntries(): RecentEntry[] {
  return RECENT;
}
