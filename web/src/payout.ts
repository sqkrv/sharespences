import type { LookupEntry } from "./api/client";
import { currencyRank, pctNum } from "./lib";

// What a card gives back on one purchase of a known amount. Always an upper
// bound: how much of a limit is already used is not known here.
export type Payout = {
  // In the entry's own currency; points are never converted. null = the
  // percent is not known.
  value: number | null;
  // The limit that cut the value down.
  cappedBy?: number;
  // The партнёрка pays only from this amount on, and the purchase is smaller.
  below?: number;
  // The bank's ceiling on one purchase took part of the value, or all of it.
  overCeiling?: boolean;
  // The bank counts only full steps of this many rubles, and the purchase is
  // smaller than one.
  underStep?: number;
  // No limit is on record. It may still exist: a friend's one is never shown.
  capUnknown: boolean;
};

type Terms = Pick<
  LookupEntry,
  "percent" | "offer_cap_value" | "cap_scope" | "cap_per_category" | "cap_value" | "stacked_regular" | "stacked_super" | "min_amount" | "currency_kind" | "purchase_ceiling" | "purchase_ceiling_over" | "purchase_step" | "reward_rounding"
>;

const num = (v?: string | null) => (v ? Number(v) : undefined);

// The limits follow capNote: a category's own one replaces the bank's limit
// per category, while the bank's total one keeps counting beside either.
export function payoutOf(e: Terms, amount: number): Payout {
  const own = num(e.offer_cap_value);
  const perCategory = e.cap_scope === "per_category" || e.cap_scope === "both" ? num(e.cap_per_category) : undefined;
  const total = e.cap_scope === "per_category" ? undefined : num(e.cap_value);
  const capUnknown = own == null && perCategory == null && total == null;
  if (e.percent == null) return { value: null, capUnknown };

  const min = num(e.min_amount);
  if (min != null && amount < min) return { value: 0, below: min, capUnknown };

  // The ceiling is named only where it decides: when a limit stops the value
  // at the same place anyway, the limit is the reason.
  const ceiling = num(e.purchase_ceiling);
  const whole = e.purchase_ceiling_over === "whole";
  if (ceiling != null && (whole ? amount >= ceiling : amount > ceiling)) {
    const unbounded = payoutOf({ ...e, purchase_ceiling: undefined }, amount);
    // Where the bank does not say what a larger purchase earns, the ceiling's
    // own cashback is still the most it can be.
    const bounded = whole ? { value: 0, capUnknown } : payoutOf({ ...e, purchase_ceiling: undefined, min_amount: undefined }, ceiling);
    return (bounded.value ?? 0) < (unbounded.value ?? 0) ? { ...bounded, overCeiling: true } : unbounded;
  }

  // 190 ₽ count as 100 ₽ where the bank pays for every full 100 ₽.
  const step = e.purchase_step;
  const counted = step ? Math.floor(amount / step) * step : amount;
  if (step && counted === 0 && Number(e.percent) > 0) return { value: 0, underStep: step, capUnknown };

  // A category's own limit is the pick's: the барабан on top of it is paid
  // beside that limit and stops only at the bank's.
  const drum = own != null ? (num(e.stacked_super) ?? 0) : 0;
  const percent = Number(e.percent) - drum;
  const caps: number[] = [];
  let value = (counted * percent) / 100;
  const cut = (cap?: number) => {
    if (cap == null || value <= cap) return;
    value = cap;
    caps.push(cap);
  };
  cut(own ?? perCategory);
  value += (counted * drum) / 100;
  cut(total);
  value = Math.round(value * 100) / 100;
  if (e.reward_rounding) value = e.reward_rounding === "down" ? Math.floor(value) : Math.round(value);
  return { value, cappedBy: caps.at(-1), capUnknown };
}

// Rubles before points whatever the numbers, since points are never converted;
// within a currency the most returned first, then the higher percent. Unknown
// percents follow, and a purchase that returns nothing comes last. `share` is
// how often the row's codes come in the shop, 1 when it is left out.
type Returned = { e: Terms; pay: Payout; share?: number };
export function byPayout(a: Returned, b: Returned): number {
  const tier = (p: Payout) => (p.value == null ? 1 : p.value > 0 ? 0 : 2);
  const returns = (x: Returned) => (x.pay.value ?? 0) * (x.share ?? 1);
  return (
    tier(a.pay) - tier(b.pay) ||
    currencyRank(a.e.currency_kind) - currencyRank(b.e.currency_kind) ||
    returns(b) - returns(a) ||
    pctNum(b.e.percent) - pctNum(a.e.percent)
  );
}

// A limit can leave a category with less than «Кешбэк на всё» returns. Such a
// base row joins the list when it beats a paying row of its own currency, or,
// with none there, when it would open the list. A row in points is no measure
// for one in rubles.
export function baseJoins(base: Terms, listed: Terms[], amount: number): boolean {
  const returns = (e: Terms) => payoutOf(e, amount).value ?? 0;
  if (returns(base) <= 0) return false;
  const paying = listed.filter((e) => returns(e) > 0);
  const same = paying.filter((e) => e.currency_kind === base.currency_kind);
  if (same.length > 0) return same.some((e) => returns(base) > returns(e));
  return paying.every((e) => currencyRank(base.currency_kind) < currencyRank(e.currency_kind));
}
