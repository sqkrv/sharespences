import { useEffect, useState } from "react";
import { midMonthISO } from "./lib";

// The viewed month, shared by the feed (CB-01) and «Банки» (CB-09): both
// screens carry the same month chip, and hopping between them must not snap
// a backfilling user to the current month. Module state, not storage — the
// choice is a view preference for one visit, and privacy.html §3.2
// enumerates every persisted key, so it deliberately does not earn one.
//
// The pick lasts for the calendar month it was made in. An app left open, or
// resumed from the Home Screen, over a change of month would otherwise go on
// showing the old one as if it were current.
let viewed: { month: string; pickedIn: string } | null = null;

function currentMonth(): string {
  const now = new Date();
  return midMonthISO(now.getFullYear(), now.getMonth());
}

// Points the feed at a month just saved, unless it already shows a month the
// saved period covers (a quarter spans three).
export function showSavedMonth(start: string, end: string) {
  const now = currentMonth();
  const shown = viewed?.pickedIn === now ? viewed.month : now;
  if (start <= shown && shown <= end) return;
  viewed = { month: midMonthISO(Number(start.slice(0, 4)), Number(start.slice(5, 7)) - 1), pickedIn: now };
}

export function useViewedMonth(initial?: string): [string, (iso: string) => void] {
  const [shown, setShown] = useState(() => {
    const now = currentMonth();
    return { month: initial ?? (viewed?.pickedIn === now ? viewed.month : now), pickedIn: now };
  });

  useEffect(() => {
    const roll = () => {
      const now = currentMonth();
      setShown((s) => (s.pickedIn === now ? s : { month: now, pickedIn: now }));
    };
    document.addEventListener("visibilitychange", roll);
    const timer = setInterval(roll, 60_000);
    return () => {
      document.removeEventListener("visibilitychange", roll);
      clearInterval(timer);
    };
  }, []);

  const pick = (iso: string) => {
    viewed = { month: iso, pickedIn: currentMonth() };
    setShown(viewed);
  };
  return [shown.month, pick];
}
