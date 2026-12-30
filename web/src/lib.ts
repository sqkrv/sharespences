import type { LookupEntry, Schemas } from "./api/client";

type CategoryGroup = Schemas["OverviewCategoryDTO"];
type AvailableEntry = Schemas["AvailableEntryDTO"];

// Small display helpers shared by screens. Domain language is Russian.

// Latin lowercase letters that are pixel-identical to Cyrillic ones — real
// Альфа titles mix them into Cyrillic words. Mirrors the backend's
// NormalizeTitle fold (internal/cashback/domain.go).
const HOMOGLYPHS: Record<string, string> = { a: "а", c: "с", e: "е", o: "о", p: "р", x: "х", y: "у" };

// normalizeTitle canonicalizes a category title for client-side search
// filtering: NFC, lower, ё→е, Latin→Cyrillic homoglyph fold, collapsed
// whitespace. Must stay in sync with the backend rule.
export function normalizeTitle(s: string): string {
  return s
    .normalize("NFC")
    .toLowerCase()
    .replaceAll("ё", "е")
    .replace(/[aceopxy]/g, (ch) => HOMOGLYPHS[ch])
    .split(/\s+/)
    .filter(Boolean)
    .join(" ");
}

export function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

// Local-date ISO (never UTC-shifted): 2026-07-01
export function isoDate(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

export function todayISO(): string {
  return isoDate(new Date());
}

export function monthRange(now = new Date()): { start: string; end: string } {
  return {
    start: isoDate(new Date(now.getFullYear(), now.getMonth(), 1)),
    end: isoDate(new Date(now.getFullYear(), now.getMonth() + 1, 0)),
  };
}

export function quarterRange(now = new Date()): { start: string; end: string } {
  const q = Math.floor(now.getMonth() / 3);
  return {
    start: isoDate(new Date(now.getFullYear(), q * 3, 1)),
    end: isoDate(new Date(now.getFullYear(), q * 3 + 3, 0)),
  };
}

export function fmtDate(iso: string): string {
  const [y, m, d] = iso.split("-");
  return `${d}.${m}.${y}`;
}

// «1–31 декабря», «1 октября – 31 декабря», «15 декабря – 14 января 2027».
export function fmtRange(start: string, end: string): string {
  if (start.slice(0, 7) === end.slice(0, 7)) return `${Number(start.slice(8, 10))}–${dayWords(end)}`;
  const from = dayWords(start);
  // One year for both is said once, at the end.
  return `${start.slice(0, 4) === end.slice(0, 4) ? from.replace(/ \d{4}$/, "") : from} – ${dayWords(end)}`;
}

export function coversToday(start: string, end: string): boolean {
  const t = todayISO();
  return start <= t && t <= end;
}

// Keeps a decision button busy a little longer than its request. The next item
// moves under the finger the moment the list reloads, and the reload is faster
// than a double tap. Awaited in a mutation's onSuccess.
export const afterDecision = () => new Promise<void>((done) => setTimeout(done, 600));

// Currency badge text: ₽ or the program's points label (invariant 5: badge
// only, never cross-currency math).
export function currencyBadge(kind?: string, pointsLabel?: string): string {
  if (kind === "points") return pointsLabel || "баллы";
  if (kind === "rub") return "₽";
  return "?";
}

// Monogram for a partner-offer avatar. Bank offers are habitually written
// with the rate in front («25% в Авито»), so taking title[0] renders a digit
// — the tile showed «2» for Авито. Skip leading digits, punctuation and the
// «в»/«в » connector to reach the merchant's own first letter, and fall back
// to the raw first character when there is no letter at all.
export function merchantMonogram(title: string): string {
  const words = title.split(/[\s·—–-]+/).filter(Boolean);
  for (const w of words) {
    const cleaned = w.replace(/^[^\p{L}]+/u, "");
    if (!cleaned) continue;
    const lower = cleaned.toLowerCase();
    if (lower === "в" || lower === "на" || lower === "от" || lower === "до") continue;
    return cleaned[0].toUpperCase();
  }
  return title.trim()[0]?.toUpperCase() ?? "?";
}

// Thousands grouped with a non-breaking narrow space, the Russian
// convention — «30 000 ₽», never «30000 ₽». Takes the decimal string the
// API sends and leaves any fractional part alone.
export function groupDigits(v: string): string {
  const [whole, frac] = v.split(".");
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, "\u202f");
  return frac ? `${grouped},${frac}` : grouped;
}

// Static cap reference, e.g. «лимит 1500₽/кат, всего 3000₽» (Озон) or
// «лимит 7000₽» (Альфа-Смарт). Caps are configured values, not remaining.
// A per-offer cap (ВТБ «Кешбэк до N ₽» rows) wins over the tier cap.
export function capNote(e: {
  cap_value?: string;
  cap_per_category?: string;
  cap_scope?: string;
  currency_kind?: string;
  points_label?: string;
  offer_cap_value?: string;
}): string {
  const unit = e.currency_kind === "points" ? ` ${e.points_label || "баллов"}` : "₽";
  // Grouped like the CB-03 card's own limit — a cap is a four- or five-digit
  // number, and «7000₽» beside «30 000 ₽» reads as two different apps.
  const n = (v: string) => groupDigits(v);
  if (e.offer_cap_value) return `лимит ${n(e.offer_cap_value)}${unit}`;
  switch (e.cap_scope) {
    case "per_category":
      return e.cap_per_category ? `лимит ${n(e.cap_per_category)}${unit}/кат` : "";
    case "both":
      return e.cap_per_category && e.cap_value
        ? `лимит ${n(e.cap_per_category)}${unit}/кат, всего ${n(e.cap_value)}${unit}`
        : "";
    default:
      return e.cap_value ? `лимит ${n(e.cap_value)}${unit}` : "";
  }
}

// The limit of one category, the only one a list of cards shows: it changes
// what the percent is worth. The bank's overall limit says nothing about what
// is left of it, so it stays on the bank's own screens (capNote).
export function categoryCap(e: Parameters<typeof capNote>[0]): string {
  const cap = categoryCapValue(e);
  return cap ? `до ${groupDigits(cap)} ${e.currency_kind === "points" ? "баллов" : "₽"}` : "";
}

export function categoryCapValue(e: Parameters<typeof capNote>[0]): string | undefined {
  return e.offer_cap_value || (e.cap_scope === "per_category" || e.cap_scope === "both" ? e.cap_per_category : undefined);
}

// The smallest purchase a row pays for: below it the percent is nothing.
export function leastPurchase(e: { min_amount?: string | null }): string {
  return e.min_amount ? `от ${groupDigits(e.min_amount)} ₽` : "";
}

export function fmtPercent(p?: string): string {
  return p != null ? `${p}%` : "—%";
}

export const MONTHS_NOM = ["январь", "февраль", "март", "апрель", "май", "июнь", "июль", "август", "сентябрь", "октябрь", "ноябрь", "декабрь"];
export const MONTHS_GEN = ["января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"];

// «июль 2026» — the overview header chip.
export function fmtMonthYear(d = new Date()): string {
  return `${MONTHS_NOM[d.getMonth()]} ${d.getFullYear()}`;
}


// «III квартал» — a quarter-aligned period named on the bank card (2e): a
// three-month menu shown under a month chip needs saying why it spans the
// quarter (МКБ). Non-quarter ranges return "".
export function quarterNote(start?: string, end?: string): string {
  if (!start || !end || start.slice(0, 4) !== end.slice(0, 4)) return "";
  const sm = Number(start.slice(5, 7));
  if (sm % 3 !== 1 || Number(end.slice(5, 7)) !== sm + 2) return "";
  return `${["I", "II", "III", "IV"][(sm - 1) / 3]} квартал`;
}

export const MONTHS_SHORT = ["янв", "фев", "мар", "апр", "май", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"];

// Логин rules, mirrored from internal/auth/domain.go for instant feedback in
// the fields. The server normalizes and validates independently and stays
// authoritative — this side exists so a typo is caught before a round trip.
export const USERNAME_PATTERN = "^[a-z][a-z0-9]*([._][a-z0-9]+)*$";
export const USERNAME_MIN = 3;
export const USERNAME_MAX = 32;

// What is wrong with a логин, or "" when nothing is. While it is still being
// typed (`done` false) only what more typing can't fix counts: «an» may yet
// become «anna», «аня» may not.
export function usernameError(s: string, done: boolean): string {
  if (!s) return "";
  if (/[^a-z0-9._]/.test(s)) return "Только латинские буквы, цифры, точка и «_»";
  if (!/^[a-z]/.test(s)) return "Логин должен начинаться с буквы";
  if (/[._]{2}/.test(s)) return "Точка и «_» не могут идти подряд";
  if (!done) return "";
  if (s.length < USERNAME_MIN) return `Нужно хотя бы ${USERNAME_MIN} символа`;
  if (/[._]$/.test(s)) return "В конце нужна буква или цифра";
  return "";
}

export const PASSWORD_MIN = 8;

// The same for a new password; `done` once its field is left.
export function passwordError(s: string, done: boolean): string {
  return done && s && s.length < PASSWORD_MIN ? `Нужно хотя бы ${PASSWORD_MIN} символов` : "";
}

// normalizeUsername matches the backend normalizer: trim, drop one leading «@»
// (every screen renders the login as «@anna», so that prefix travels with it
// when someone copies or dictates it), lowercase.
export function normalizeUsername(s: string): string {
  return s.trim().replace(/^@/, "").toLowerCase();
}

const TRANSLIT: Record<string, string> = {
  а: "a", б: "b", в: "v", г: "g", д: "d", е: "e", ё: "e", ж: "zh", з: "z", и: "i", й: "y", к: "k", л: "l", м: "m",
  н: "n", о: "o", п: "p", р: "r", с: "s", т: "t", у: "u", ф: "f", х: "kh", ц: "ts", ч: "ch", ш: "sh", щ: "sch",
  ъ: "", ы: "y", ь: "", э: "e", ю: "yu", я: "ya",
};

// A логин offered for a name: «Аня Петрова» → anya_petrova. Empty when the
// name has nothing to build one from.
export function usernameFromName(name: string): string {
  return [...name.toLowerCase()]
    .map((ch) => TRANSLIT[ch] ?? ch)
    .join("")
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^[^a-z]+/, "")
    .slice(0, USERNAME_MAX)
    .replace(/_+$/, "");
}

// This moment with the device's own offset, for a timestamp the server judges
// by its calendar date: on the 1st a UTC one still belongs to last month.
export function nowISO(): string {
  const d = new Date();
  const off = -d.getTimezoneOffset();
  const hhmm = (min: number) => `${pad2(Math.floor(min / 60))}:${pad2(min % 60)}`;
  return `${todayISO()}T${hhmm(d.getHours() * 60 + d.getMinutes())}:${pad2(d.getSeconds())}${off < 0 ? "-" : "+"}${hhmm(Math.abs(off))}`;
}

// Mid-month ISO — the ?date= value the overview API samples a month by.
export function midMonthISO(year: number, month0: number): string {
  return `${year}-${pad2(month0 + 1)}-15`;
}

// "2026-07" month key of an ISO date.
export function monthKey(iso: string): string {
  return iso.slice(0, 7);
}

// The `date` a viewed month is asked with. The current month goes without one:
// the server then takes today, and the offline copies are stored that way.
export function askedDate(month: string): string | undefined {
  return monthKey(month) === monthKey(todayISO()) ? undefined : month;
}

// The month word of an ISO date («июль» for 2026-07-15).
export function monthNameOf(iso: string): string {
  return MONTHS_NOM[Number(iso.slice(5, 7)) - 1];
}

// Genitive month of an ISO date («августа») — «Категории августа» headlines.
export function monthGenOf(iso: string): string {
  return MONTHS_GEN[Number(iso.slice(5, 7)) - 1];
}

// A date in words: «31 декабря», with the year only when it is not the current
// one («31 января 2027»).
export function dayWords(iso: string): string {
  const year = iso.slice(0, 4) === todayISO().slice(0, 4) ? undefined : "numeric";
  // With a year the locale appends « г.».
  return new Date(`${iso}T00:00`).toLocaleDateString("ru-RU", { day: "numeric", month: "long", year }).replace(" г.", "");
}

// Months (0-based) the recognizer's verbatim period_texts hint at: «на
// август», «май», «до 31.07», «01.08–31.08». Used only to WARN when the
// screenshots disagree with the month being filled (3b) — never to change
// it silently; the strings stay unparsed on the server by design.
export function parseMonthHints(texts: string[]): number[] {
  const out = new Set<number>();
  for (const raw of texts) {
    const t = raw.toLowerCase();
    MONTHS_NOM.forEach((nom, i) => {
      // One stem covers «август/августа/августе»; ь-months stem the same
      // way («сентябр…»); «май» declines off a 2-letter stem, so its three
      // forms are spelled out rather than matching «март» by accident.
      const stems = nom === "май" ? ["май", "мая", "мае"] : [nom.endsWith("ь") ? nom.slice(0, -1) : nom];
      if (stems.some((s) => t.includes(s))) out.add(i);
    });
    for (const m of t.matchAll(/\b\d{1,2}\.(\d{2})(?:\.\d{2,4})?\b/g)) {
      const mm = Number(m[1]);
      if (mm >= 1 && mm <= 12) out.add(mm - 1);
    }
  }
  return [...out];
}

// «1 скриншот / 2 скриншота / 5 скриншотов» — the Russian numeral triad.
export function plural(n: number, one: string, few: string, many: string): string {
  const oneCase = n % 10 === 1 && n % 100 !== 11;
  const fewCase = n % 10 >= 2 && n % 10 <= 4 && (n % 100 < 12 || n % 100 > 14);
  return oneCase ? one : fewCase ? few : many;
}

// Human labels of point_of_sale.type — shared by the search rows and the
// «О точке» card.
// Provenance mark of a точка (origin, 00027). mcc-codes.ru rows carry the
// blanket license credit and get NO mark; everything people wrote here is
// marked, which is what keeps that credit exactly true on a mixed base.
export const POS_ORIGIN_MARK: Record<string, string> = {
  user_manual: "от пользователей",
  user_transaction: "от пользователей",
  admin: "Sharespences",
};

// What a chain's code depends on, in the words of the search row.
const CHAIN_PLACE_RU: Record<string, string> = {
  offline: "в магазине",
  online: "онлайн",
  app: "в приложении",
  pickup: "при получении",
};
export const PAYMENT_SYSTEM_RU: Record<string, string> = {
  mir: "Мир",
  visa: "Visa",
  mastercard: "Mastercard",
  unionpay: "UnionPay",
  american_express: "American Express",
  sbp: "СБП",
};

export const chainPlaceRu = (place: string) => CHAIN_PLACE_RU[place] ?? place;

export function chainCodeCondition(c: { place?: string; payment_system?: string; note?: string }): string {
  return [c.payment_system && (PAYMENT_SYSTEM_RU[c.payment_system] ?? c.payment_system), c.place && chainPlaceRu(c.place), c.note]
    .filter(Boolean)
    .join(", ");
}

// «июль 2026».
export function monthYear(iso: string): string {
  return `${monthNameOf(iso)} ${iso.slice(0, 4)}`;
}

// «июле», after «в».
export function monthIn(iso: string): string {
  return `${monthGenOf(iso).slice(0, -1)}е`;
}

// «июле 2026», after «в» — how fresh a record is; the day says nothing more.
export function monthYearIn(iso: string): string {
  return `${monthIn(iso)} ${iso.slice(0, 4)}`;
}

// How far a chain's codes can be trusted; nothing is said when they are settled.
export const CHAIN_CONFIDENCE: Record<string, { label: string; why: string }> = {
  few: { label: "Мало данных", why: "свежих записей меньше пяти или нет совсем — код мог смениться" },
  changing: { label: "Код меняется", why: "записей достаточно, но коды в них разные" },
};

export const POS_TYPE_RU: Record<string, string> = {
  offline: "офлайн-точка",
  online: "онлайн",
  app: "приложение",
  other: "другое",
};

// Category icon fallback — a canonical category may carry no emoji yet
// (custom rows, un-curated additions); the icon column still aligns.
export const FALLBACK_EMOJI = "🏷️";

// The icon of a custom catalog row is one emoji. The server enforces it
// (cashback.NormalizeEmoji) — this is the field mask, so «123» cannot be
// typed in the first place rather than being refused on submit.
const EMOJI_FLAG = /^\p{Regional_Indicator}\p{Regional_Indicator}$/u;
const EMOJI_KEYCAP = /^[0-9#*]\uFE0F?\u20E3$/u;
const EMOJI_PICTO = /\p{Extended_Pictographic}/u;
const EMOJI_TEXT = /[\p{L}\p{N}]/u;

export function isEmoji(cluster: string): boolean {
  if (EMOJI_FLAG.test(cluster) || EMOJI_KEYCAP.test(cluster)) return true;
  // Letters and digits are excluded explicitly: a keycap is the only place
  // one of them is part of an emoji, and it matched above.
  return EMOJI_PICTO.test(cluster) && !EMOJI_TEXT.test(cluster);
}

// maskEmoji returns what the field should show for `next`, keeping `prev`
// when the input is not an emoji. Typing a second emoji replaces the first,
// which is what a one-character field should do. Grapheme segmentation is
// what makes 👩🏽‍🚀 and 🇷🇺 one input rather than five.
export function maskEmoji(next: string, prev: string): string {
  const t = next.trim();
  if (t === "") return "";
  const clusters =
    typeof Intl.Segmenter === "function"
      ? [...new Intl.Segmenter(undefined, { granularity: "grapheme" }).segment(t)].map((s) => s.segment)
      : [t];
  const last = clusters[clusters.length - 1] ?? "";
  return isEmoji(last) ? last : prev;
}

// S3b verdict copy — fact-based states, never guesses (spec S3b). Shared by
// the feed's dashed rows, the lookup's «Можно выбрать» section and the
// lookup boards' «Есть у банка, но не выбрано» block. The commonest verdict —
// free, right now — says nothing at all: the dashed style already means
// «можно выбрать», so only the exceptions get words (2026-08-25).
// The two blocked verdicts do carry words: their rows are dim and reasonless
// otherwise (2026-08-28; the feed still never receives them).
export function verdictNote(e: { verdict: string; kind?: string; activation?: string }): string {
  const parts: string[] = [];
  switch (e.verdict) {
    case "free":
      if (e.kind === "super") parts.push("барабан — сверх выбранных");
      break;
    case "paid":
      parts.push("платно");
      break;
    case "slots_full":
      parts.push("выбрано максимум");
      break;
    case "locked":
      parts.push("выбор закрыт");
      break;
    default:
      parts.push("правила неизвестны");
  }
  // «активация завтра» is advice for a pick still ahead of you — a blocked
  // row has none, so the note would only muddle its reason.
  if (e.activation === "next_day" && e.verdict !== "slots_full" && e.verdict !== "locked") parts.push("активация завтра");
  return parts.join(" · ");
}

// The same verdicts on a card of «Чем платить»: one phrase instead of notes.
export function pickPhrase(e: { verdict?: string; kind?: string; activation?: string }): string {
  let phrase = "можно выбрать";
  if (e.verdict === "paid") phrase += " платно";
  else if (e.verdict === "unknown") phrase = "не знаем, можно ли выбрать";
  else if (e.kind === "super") phrase += " сверх остальных";
  return e.activation === "next_day" ? `${phrase}, заработает завтра` : phrase;
}

// «Карты друзей» in rankings (friends-sharing FR-S4), persisted under the
// lookup-friends key. Default on: the shared card is the feature's whole
// point. The feed reads the same key — with friends off a row falls back to
// the own winner, it never vanishes.
export const FRIENDS_KEY = "lookup-friends";
export function initWithFriends(): boolean {
  return localStorage.getItem(FRIENDS_KEY) !== "off";
}

// Public status page (Uptime Kuma, deliberately on separate infrastructure —
// it has to answer when sharespences.com does not). Linked from the offline
// chip and from network-failure messages; never fetched, embedded or
// preconnected: a request the page makes on its own would hand the visitor's
// IP address to another service, a recipient the privacy policy does not name.
// An outbound link the user chooses to follow does not.
export const STATUS_URL = "https://status.sharespences.com";

export function currencyRank(kind?: string): number {
  return kind === "rub" ? 0 : kind === "points" ? 1 : 2;
}

export function pctNum(p?: string | null): number {
  return p != null ? parseFloat(p) : -1;
}

// What a category needs to be saved; the server reads a comma the same way.
export function hasPercent(p: string): boolean {
  return Number(p.trim().replace(",", ".")) > 0;
}

// The row's displayed winner: the best rate the row can honestly show —
// 9a's own rule, «передний логотип — банк с максимальным процентом, ему и
// принадлежит цифра». A friend's 9% must not front a row that has a
// still-pickable 10% below it (2026-08-28). Ties resolve by the
// least action needed: an own selected card already pays, a friend's needs
// asking, a «свободный слот» needs picking first.
export function winnerOf(g: CategoryGroup, friendsOn: boolean): { entry: LookupEntry; state: "friend" | "own" | "available" | "friend-available" } | null {
  const candidates: { entry: LookupEntry; state: "friend" | "own" | "available"; prio: number }[] = [];
  if (g.best) candidates.push({ entry: g.best, state: "own", prio: 0 });
  if (friendsOn && g.friend_best) candidates.push({ entry: g.friend_best, state: "friend", prio: 1 });
  if (g.available) candidates.push({ entry: g.available, state: "available", prio: 2 });
  if (candidates.length === 0) {
    // Nothing of the viewer's own, and no friend has picked here — but a
    // friend still holds the category unpicked. It fronts the row rather than
    // dropping it, and only here: a rate nobody has taken must never outrank
    // a card that already pays.
    if (friendsOn && g.friend_available) return { entry: g.friend_available, state: "friend-available" };
    return null;
  }
  // Currency first, exactly as the server ranks and as the row expansion
  // now sorts: a friend's 9% в баллах must not headline a row whose list
  // opens on a 4% в рублях. Percent still decides inside a currency, and the
  // prio tiebreak still favours the card that needs the least action.
  candidates.sort(
    (a, b) =>
      currencyRank(a.entry.currency_kind) - currencyRank(b.entry.currency_kind) ||
      pctNum(b.entry.percent) - pctNum(a.entry.percent) ||
      a.prio - b.prio,
  );
  return candidates[0];
}

// A партнёрка for one shop ranks in its category as a lead, not as the answer:
// the screen does not know the shop, so it cannot headline.
export const isOneShop = (e: LookupEntry) => e.kind === "partner" && e.partner_scope !== "category";

// A card that pays in the category now, or one whose category can still be
// chosen this month (`pick`).
export type CategoryRow = { key: string; e: LookupEntry; pick?: AvailableEntry };

// The cards of one category in the order to pay with them, for the category
// screen and for the search row that opens it. What pays only from tomorrow
// goes last, then rubles before points, then the percent, so a category still
// to choose stands above a chosen one that pays less. On a tie the chosen one
// goes first, then the card closest at hand.
export function categoryRows(paying: LookupEntry[], pickable: AvailableEntry[]): CategoryRow[] {
  const owner = ({ e }: CategoryRow) => (e.friend_name ? 2 : e.holder_label ? 1 : 0);
  const tomorrow = (r: CategoryRow) => Number(r.pick?.activation === "next_day");
  return [
    ...paying.map((e, i): CategoryRow => ({ key: `r${i}`, e })),
    ...pickable.map((e): CategoryRow => ({ key: `a${e.offer_id}`, e, pick: e })),
  ].sort(
    (x, y) =>
      tomorrow(x) - tomorrow(y) ||
      currencyRank(x.e.currency_kind) - currencyRank(y.e.currency_kind) ||
      pctNum(y.e.percent) - pctNum(x.e.percent) ||
      Number(x.pick != null) - Number(y.pick != null) ||
      owner(x) - owner(y),
  );
}

// The main answer: a партнёрка that pays in one shop is not one.
export const leadOf = (rows: CategoryRow[]) => rows.find((r) => !isOneShop(r.e));
