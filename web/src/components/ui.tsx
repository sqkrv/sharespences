import { useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { isNetworkError, UserError } from "../api/client";
import { POS_TYPE_RU, STATUS_URL } from "../lib";

// Components mirror the Claude Design «Кэшбеки - Модуль» idiom: srf cards
// with brd borders, the accent gradient for the primary action, mint for
// ruble cashback, blue (pts) for points, gold for спец-предложения.

// Card/Section forward the rest of their props so a caller can tag the block
// with `data-sid` (dev mode — web/src/dev/), which costs one attribute and
// no wrapper element.
export function Card({ children, className = "", ...rest }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div {...rest} className={`rounded-2xl border border-brd bg-srf ${className}`}>
      {children}
    </div>
  );
}

export function Section({
  title,
  children,
  ...rest
}: { title?: string } & React.HTMLAttributes<HTMLElement>) {
  return (
    <section {...rest}>
      {title && <h2 className="mx-0.5 mb-2 text-[11px] font-semibold tracking-wide text-tx3">{title}</h2>}
      {children}
    </section>
  );
}

export function Btn({
  children,
  variant = "primary",
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement> & { variant?: "primary" | "ghost" | "danger" | "soft" }) {
  const styles = {
    primary: "grad-acc text-white shadow-[0_6px_16px_-8px_rgba(139,111,255,.9)] disabled:opacity-40",
    soft: "bg-acc/15 text-accl disabled:opacity-40",
    ghost: "bg-srf2 border border-brd2 text-tx2 disabled:opacity-40",
    danger: "bg-warn/10 text-warn disabled:opacity-40",
  }[variant];
  return (
    <button
      {...props}
      className={`rounded-xl px-3.5 py-2 text-sm font-semibold transition active:scale-[.98] disabled:cursor-not-allowed ${styles} ${props.className ?? ""}`}
    >
      {children}
    </button>
  );
}

// Real «назад»: browser history when there is in-app history to return to
// (CB-03 opened from «Банки» goes back to «Банки», not to a hardcoded
// parent), the screen's natural parent otherwise (deep link, refreshed tab).
// React Router keeps its position in history.state.idx — 0 means this entry
// started the session, so there is nothing of ours behind it.
export function useGoBack(fallback = "/") {
  const navigate = useNavigate();
  return () => {
    if ((window.history.state as { idx?: number } | null)?.idx) navigate(-1);
    else navigate(fallback, { replace: true });
  };
}

// The header back chevron every screen shares. small = the compact 32px
// variant (period screens); default is the 33px header icon. The tap area
// reaches past the drawn box, to 44px.
export function BackButton({ fallback = "/", small = false }: { fallback?: string; small?: boolean }) {
  const goBack = useGoBack(fallback);
  const box = small ? "h-8 w-8 rounded-[10px]" : "h-[33px] w-[33px] rounded-[11px]";
  return (
    <button
      type="button"
      aria-label="Назад"
      onClick={goBack}
      className={`relative flex ${box} flex-none items-center justify-center border border-brd bg-srf after:absolute after:-inset-[7px]`}
    >
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="var(--t-tx2)" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14.5 5 8 12l6.5 7" />
      </svg>
    </button>
  );
}

// «Opens something below»: the mark on a field or row that unfolds.
export function Chevron({ open = false }: { open?: boolean }) {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="var(--t-tx3)"
      strokeWidth="2.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={`flex-none transition-transform ${open ? "rotate-180" : ""}`}
    >
      <path d="m6 9.5 6 6 6-6" />
    </svg>
  );
}

// The one-line help a screen shows on its first use. Closing it lasts for the
// visit: whether it is still a first use follows from the user's data, so
// nothing about it is stored.
export function Hint({ title, children, sid }: { title: string; children: ReactNode; sid?: string }) {
  const [closed, setClosed] = useState(false);
  if (closed) return null;
  return (
    <div data-sid={sid} className="flex items-start gap-2 rounded-2xl border border-acc/40 bg-acc/15 py-3 pl-3.5 pr-2">
      <div className="min-w-0 flex-1">
        <p className="text-[13px] font-bold">{title}</p>
        <p className="mt-0.5 text-[12px] leading-snug font-medium text-tx2">{children}</p>
      </div>
      <button type="button" aria-label="Закрыть подсказку" className="flex h-8 w-8 flex-none items-center justify-center text-[13px] text-tx3" onClick={() => setClosed(true)}>
        ✕
      </button>
    </div>
  );
}

// Tiny in-row marker chip (the redesign's second-line vocabulary): gold =
// спец/барабан/партнёрка, friend = «друг · Кирилл», neutral = everything
// stateless. Smaller than Badge on purpose — it lives
// inside a row's second line, not on a card.
export function Chip({ children, tone = "neutral" }: { children: ReactNode; tone?: "gold" | "friend" | "neutral" }) {
  const tones = {
    gold: "bg-gold/15 text-gold",
    friend: "bg-acc/20 text-accl",
    neutral: "bg-inset text-tx3",
  }[tone];
  return <span className={`inline-block flex-none rounded-[5px] px-1.5 py-px text-[9.5px] font-bold whitespace-nowrap ${tones}`}>{children}</span>;
}

// Whose card it is, beside the bank's name; the viewer's own has no label. A
// long name is cut so that the chip keeps to the row.
export function HolderChip({ label }: { label?: string | null }) {
  if (!label) return null;
  return (
    <Chip>
      <span className="block max-w-[8rem] truncate">{label}</span>
    </Chip>
  );
}

// min-w-0: a Field is often a grid/flex item, and the default
// min-width:auto refuses to shrink below its content — an iOS
// input[type=date] is wider than its box, so the column would overflow
// the card (see the input rule in index.css).
//
// group: several buttons instead of one input. A <label> hands a tap on its
// caption to the first control inside, which here would change the choice.
export function Field({ label, group, children }: { label: string; group?: boolean; children: ReactNode }) {
  const body = (
    <>
      <span className="mb-1 block text-[10px] font-medium uppercase tracking-[.06em] text-tx4">{label}</span>
      {children}
    </>
  );
  if (group) return <div role="group" aria-label={label} className="min-w-0">{body}</div>;
  return <label className="block min-w-0">{body}</label>;
}

// The browser's own constraint bubbles («Please fill out this field») follow
// the BROWSER locale, not the interface — an English-locale browser answers a
// Russian UI in English, which is the thing internal/i18n exists to prevent on
// the server side (2026-07-28: anything a user can read is Russian).
// setCustomValidity replaces the bubble text, and an element carries only one
// message, so it has to be recomputed from whichever constraint just failed.
type Constrained = HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement;

// «1 символ» / «22 символа» / «8 символов».
function chars(n: number): string {
  const one = n % 10 === 1 && n % 100 !== 11;
  const few = n % 10 >= 2 && n % 10 <= 4 && (n % 100 < 12 || n % 100 > 14);
  return `${n} ${one ? "символ" : few ? "символа" : "символов"}`;
}

// `.type` reads «select-one»/«select-multiple» on a <select> and «textarea» on
// a <textarea>, so one table covers all three elements.
const MISSING: Record<string, string> = {
  "select-one": "Выбери значение",
  "select-multiple": "Выбери значение",
  checkbox: "Отметьте, чтобы продолжить",
  radio: "Выбери вариант",
  file: "Выбери файл",
  date: "Укажи дату",
  month: "Укажи месяц",
  time: "Укажи время",
};

const MISMATCH: Record<string, string> = {
  email: "Введи адрес почты — например, name@example.com",
  url: "Введи ссылку целиком — например, https://example.com",
};

// Empty when no native constraint failed. That also self-heals the one case
// onChange cannot cover: a stale custom message is itself a reason to be
// invalid, so an element left holding one after its value changed some other
// way (a controlled parent, a reset) clears it on the next validation pass.
function validityMessage(el: Constrained): string {
  const v = el.validity;
  if (v.valueMissing) return MISSING[el.type] ?? "Заполни поле";
  if (v.typeMismatch) return MISMATCH[el.type] ?? "Проверь формат";
  // A pattern means nothing without its explanation — browsers append `title`
  // to their own message for the same reason.
  if (v.patternMismatch) return el.title || "Проверь формат";
  if (v.tooShort && "minLength" in el) return `Не меньше ${chars(el.minLength)}`;
  if (v.tooLong && "maxLength" in el) return `Не больше ${chars(el.maxLength)}`;
  if (v.rangeUnderflow && "min" in el) return `Не меньше ${el.min}`;
  if (v.rangeOverflow && "max" in el) return `Не больше ${el.max}`;
  if (v.stepMismatch || v.badInput) return "Проверь формат";
  return "";
}

// Fold into any element carrying a native constraint. onInvalid rewrites the
// message from the constraint that failed; onChange drops it on every edit —
// a custom message keeps the element invalid by itself, so a stale one would
// freeze a field the user has already fixed. Both chain to the caller's own
// handler, which is what a form's state is wired through.
export function validityProps<E extends Constrained>(
  props: { onInvalid?: React.FormEventHandler<E>; onChange?: React.ChangeEventHandler<E> } = {},
) {
  return {
    onInvalid: (e: React.FormEvent<E>) => {
      e.currentTarget.setCustomValidity(validityMessage(e.currentTarget));
      props.onInvalid?.(e);
    },
    onChange: (e: React.ChangeEvent<E>) => {
      e.currentTarget.setCustomValidity("");
      props.onChange?.(e);
    },
  };
}

const inputCls =
  "w-full rounded-xl border border-brd2 bg-srf2 px-3 py-2.5 text-sm font-medium text-tx placeholder:text-tx4 focus:border-acc focus:outline-none";

export function Input(props: React.ComponentProps<"input">) {
  return <input {...props} {...validityProps<HTMLInputElement>(props)} className={`${inputCls} ${props.className ?? ""}`} />;
}

export function Select(props: React.SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <span className="relative block w-full min-w-0">
      <select {...props} {...validityProps<HTMLSelectElement>(props)} className={`${inputCls} appearance-none !pr-9 ${props.className ?? ""}`} />
      <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center">
        <Chevron />
      </span>
    </span>
  );
}

export function Badge({ children, tone = "slate" }: { children: ReactNode; tone?: "slate" | "amber" | "green" }) {
  const tones = {
    slate: "bg-inset text-tx3",
    amber: "bg-gold/10 text-gold border border-gold/25",
    green: "bg-mint/15 text-mint",
  }[tone];
  return <span className={`inline-block rounded-lg px-2 py-0.5 text-[10.5px] font-semibold ${tones}`}>{children}</span>;
}

// Segmented control — the design's Категории/Карты and Рядом/Поиск/Категория.
export function SegTabs<T extends string>({
  value,
  onChange,
  options,
  sid,
  disabled,
}: {
  value: T;
  onChange: (v: T) => void;
  options: { value: T; label: string; icon?: ReactNode }[]; // the icon stands above the label
  sid?: string; // dev-mode region ID; the generic props rule out a props spread
  disabled?: boolean;
}) {
  return (
    <div data-sid={sid} className="flex gap-1 rounded-2xl border border-brd2 bg-srf2 p-1">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          disabled={disabled}
          aria-pressed={value === o.value}
          onClick={() => onChange(o.value)}
          className={`flex-1 rounded-[10px] py-2 text-center transition ${
            o.icon ? "flex flex-col items-center gap-1 text-[11.5px]" : "text-[12.5px]"
          } ${
            value === o.value
              ? "grad-acc font-bold text-white shadow-[0_6px_16px_-8px_rgba(139,111,255,.9)]"
              : "font-semibold text-tx3"
          }`}
        >
          {o.icon}
          {o.label}
        </button>
      ))}
    </div>
  );
}

// Bank logos are dropped into src/assets/banks/<slug>.{svg,png} (see the
// README there) and picked up at build time — no per-file import to edit, and
// a missing file simply falls back to the two-letter avatar below. Vite
// hashes and emits them, so the PWA precache covers them offline.
const LOGO_FILES = import.meta.glob("../assets/banks/*.{svg,png}", {
  eager: true,
  query: "?url",
  import: "default",
}) as Record<string, string>;

const BANK_LOGOS: Record<string, string> = Object.fromEntries(
  Object.entries(LOGO_FILES).map(([path, url]) => [path.split("/").pop()!.replace(/\.(svg|png)$/, ""), url]),
);

// Seeded bank.name → asset slug. Keep in sync with the seed's bank list
// (internal/seed/seed.go) and the assets README.
const BANK_SLUG: Record<string, string> = {
  "Альфа-Банк": "alfabank",
  ВТБ: "vtb",
  "Ozon Банк": "ozon",
  "Яндекс Пэй": "yandex-pay",
  Газпромбанк: "gazprombank",
  МКБ: "mkb",
  СберБанк: "sber",
  "Т-Банк": "tbank",
  // Tier A. A bank missing here never picks up its logo, even with the file in
  // place: the keys are the seeded bank.name.
  Совкомбанк: "sovkom",
  "ОТП Банк": "otp",
  "МТС Деньги": "mtsmoney",
  УБРиР: "ubrr",
  Примсоцбанк: "pskb",
  "Банк Синара": "sinara",
  "Яндекс Про": "yandexpro",
  "WB Банк": "wb",
};

export function bankLogo(name: string): string | undefined {
  const slug = BANK_SLUG[name];
  return slug ? BANK_LOGOS[slug] : undefined;
}

// A chain's own mark on a white tile: the marks are drawn for a light page, and
// a dark one would vanish on the dark theme. Without a picture, or when it
// does not load, the name's first letter stands in.
export function ChainLogo({ name, url, size = 40 }: { name: string; url?: string; size?: number }) {
  const [failed, setFailed] = useState<string>();
  const box = { width: size, height: size, borderRadius: Math.round(size * 0.28) };
  if (url && url !== failed) {
    return (
      <img
        src={url}
        alt=""
        loading="lazy"
        onError={() => setFailed(url)}
        className="flex-none border border-brd bg-white object-contain"
        style={box}
      />
    );
  }
  return (
    <span
      aria-hidden
      className="flex flex-none items-center justify-center bg-acc/15 font-extrabold text-accl"
      style={{ ...box, fontSize: Math.round(size * 0.42) }}
    >
      {name[0]}
    </span>
  );
}

// The bank's own mark, rendered as-is with no plaque behind it (2026-07-27)
// — logos are supplied in their self-contained app-icon form, so
// they carry their own background. Banks without a file keep the two-letter
// avatar («АБ», «ОЗ»…), lilac on soft accent or tinted with the brand color.
export function BankBadge({ name, size = 33, color }: { name: string; size?: number; color?: string | null }) {
  // Squircle at every size (redesign: radius ≈38% of the tile) — the old
  // fixed 10px turned a 16px badge into a near-circle.
  const radius = Math.round(size * 0.38);
  const logo = bankLogo(name);
  if (logo) {
    return (
      <img
        src={logo}
        alt={name}
        width={size}
        height={size}
        loading="lazy"
        className="flex-none object-contain"
        style={{ width: size, height: size, borderRadius: radius }}
      />
    );
  }
  const style: React.CSSProperties = { width: size, height: size, fontSize: Math.max(8, Math.round(size / 3)), borderRadius: radius };
  if (color) {
    style.background = `${color}26`; // ~15% alpha tint
    style.color = color;
  }
  return (
    <span className="flex flex-none items-center justify-center bg-acc/15 font-bold text-accl" style={style}>
      {bankAbbrev(name)}
    </span>
  );
}

const BANK_ABBREV: Record<string, string> = {
  "Альфа-Банк": "АБ",
  ВТБ: "ВТ",
  "Ozon Банк": "ОЗ",
  "Яндекс Пэй": "ЯП",
  Газпромбанк: "ГП",
  МКБ: "МК",
  СберБанк: "СБ",
  "Т-Банк": "ТБ",
  // Tier A, 2026-08-26. bankAbbrev() derives two letters on its own, but its
  // rule takes the first letter of the first two words — which gives «БС» for
  // «Банк Синара» and «МД» for «МТС Деньги». Spelled out where the derived
  // pair would read wrong.
  Совкомбанк: "СК",
  "ОТП Банк": "ОТ",
  "МТС Деньги": "МТ",
  УБРиР: "УБ",
  Примсоцбанк: "ПС",
  "Банк Синара": "СН",
  // «ЯП» is already Яндекс Пэй's; the distinguishing word is what the chip
  // has to carry, or the two banks are indistinguishable in the list.
  "Яндекс Про": "ПР",
  "WB Банк": "WB",
};

export function bankAbbrev(name: string): string {
  if (BANK_ABBREV[name]) return BANK_ABBREV[name];
  const words = name.split(/[\s-]+/).filter(Boolean);
  if (words.length >= 2) return (words[0][0] + words[1][0]).toUpperCase();
  return name.slice(0, 2).toUpperCase();
}


// One list row in the redesign's shape (ТУР 2, строки как в 1a): lead icon
// column, bold title, muted second line, value column on the right. The
// variant is the state legend — solid (active), friend (accent border),
// dashed («можно выбрать»), dim (unavailable, with a reason in `sub`),
// gold (партнёрка). `children` render as an expansion panel under the row.
export function ListRow({
  emoji,
  lead,
  title,
  sub,
  right,
  variant = "solid",
  onClick,
  className = "",
  children,
  ...rest
}: {
  emoji?: string;
  lead?: ReactNode; // replaces the emoji column (mono MCC code, BankBadge…)
  title: ReactNode;
  sub?: ReactNode;
  right?: ReactNode;
  variant?: "solid" | "friend" | "dashed" | "dim" | "gold";
  onClick?: () => void;
  className?: string;
  children?: ReactNode;
} & Omit<React.HTMLAttributes<HTMLDivElement>, "title" | "onClick">) {
  const variants = {
    solid: "border border-brd bg-srf",
    friend: "border border-acc/40 bg-srf",
    dashed: "border border-dashed border-dash bg-srf/50",
    dim: "border border-brd bg-srf/45 opacity-65",
    gold: "border border-gold/30 bg-srf",
  }[variant];
  const row = (
    <div className="flex items-center gap-2.5">
      {emoji != null && <span className="w-[21px] flex-none text-center text-base leading-none">{emoji}</span>}
      {lead}
      <div className="min-w-0 flex-1">
        <div className="text-sm leading-tight font-bold tracking-[-.01em]">{title}</div>
        {sub != null && (
          <div className="mt-0.5 flex min-w-0 flex-wrap items-center gap-1.5 text-[11.5px] font-semibold text-tx4">{sub}</div>
        )}
      </div>
      {right}
    </div>
  );
  const cls = `rounded-2xl px-3 py-2.5 ${variants} ${className}`;
  if (onClick) {
    return (
      <div {...rest} className={cls}>
        <button type="button" onClick={onClick} className="block w-full text-left">
          {row}
        </button>
        {children}
      </div>
    );
  }
  return (
    <div {...rest} className={cls}>
      {row}
      {children}
    </div>
  );
}

// Percent colored by currency: mint = rubles, blue = points (the design's
// core legend). Unknown currency stays muted, and so does a category that is
// not picked: a colored percent is one that pays now.
export function Pct({
  percent,
  currency,
  unpicked = false,
  className = "",
}: {
  percent?: string | null;
  currency?: string;
  unpicked?: boolean;
  className?: string;
}) {
  const color = unpicked ? "text-tx3" : currency === "rub" ? "text-mint" : currency === "points" ? "text-pts" : "text-tx4";
  return (
    <span className={`font-extrabold ${color} ${className}`}>{percent != null ? `${percent}%` : "—%"}</span>
  );
}

// The mint check-in-circle used for selected menu rows. Both variants need
// an explicit display: a bare <span> is inline, ignores width, and its
// border collapses into a strange clickable vertical bar.
export function CheckDot({ checked }: { checked: boolean }) {
  if (!checked) {
    return <span className="block h-[21px] w-[21px] flex-none rounded-full border-[1.5px] border-dash" />;
  }
  return (
    <span className="flex h-[21px] w-[21px] flex-none items-center justify-center rounded-full bg-mint/15">
      <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="var(--t-mint)" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
        <path d="M5 12.5 10 17.5 19 6.5" />
      </svg>
    </span>
  );
}

// Filled accent-gradient hero card (tier header, «платите этой картой»).
export function GradientCard({ children, className = "", ...rest }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div {...rest} className={`grad-acc relative overflow-hidden rounded-[20px] text-white ${className}`}>
      <div className="pointer-events-none absolute -top-6 -right-4 h-28 w-28 rounded-full bg-white/10" />
      <div className="relative">{children}</div>
    </div>
  );
}

// The API answers in Russian (internal/i18n), so an ApiError is a UserError and is shown as-is.
// What reaches here in English is the transport layer — a dropped connection
// surfaces as the browser's own «Failed to fetch»/«Load failed» TypeError —
// and genuine JS bugs, which get a neutral line while the original goes to
// the console for debugging (2026-07-28: errors follow the UI language).
// A request that got no answer (isNetworkError) is the one case where the
// answer is not in the app: ErrMsg turns it into a link to the status page.
export function errorText(error: unknown): string {
  if (error instanceof UserError) return error.message;
  if (isNetworkError(error)) return "Сервер не отвечает — проверь интернет.";
  if (error instanceof Error) {
    console.error(error);
    return "Что-то пошло не так — попробуй ещё раз";
  }
  console.error(error);
  return "Что-то пошло не так — попробуй ещё раз";
}

export function ErrMsg({ error }: { error: unknown }) {
  if (!error) return null;
  return (
    <p className="mt-2 rounded-xl bg-warn/10 px-3 py-2 text-sm font-medium text-warn">
      {errorText(error)}
      {isNetworkError(error) && (
        <>
          {" "}
          <a href={STATUS_URL} target="_blank" rel="noopener noreferrer" className="font-bold underline underline-offset-2">
            Статус сервиса ↗
          </a>
        </>
      )}
    </p>
  );
}

export function Spinner() {
  return <p className="p-6 text-center text-sm font-medium text-tx4">Загрузка…</p>;
}

export function Empty({ children }: { children: ReactNode }) {
  return (
    <p className="rounded-xl border border-brd bg-srf px-3 py-4 text-center text-sm font-medium text-tx3">{children}</p>
  );
}

// Point-of-sale channel icon (redesign 2b/2c rows; shared with MD-01). The
// paths mirror the design canvas's offline/online/app/other glyph set.
const POS_TYPE_PATH: Record<string, ReactNode> = {
  offline: (
    <>
      <path d="M12 21s-6.8-5.4-6.8-11a6.8 6.8 0 0 1 13.6 0c0 5.6-6.8 11-6.8 11Z" />
      <circle cx="12" cy="10.5" r="2.4" />
    </>
  ),
  online: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M3.5 12h17" />
      <path d="M12 3.5c2.4 2.6 3.6 5.4 3.6 8.5S14.4 18.4 12 20.5c-2.4-2.6-3.6-5.4-3.6-8.5S9.6 5.6 12 3.5z" />
    </>
  ),
  app: (
    <>
      <rect x="7" y="2.5" width="10" height="19" rx="2.6" />
      <path d="M10.8 18.4h2.4" />
    </>
  ),
  other: <path d="M4.5 19.5h4L18 10a2.7 2.7 0 0 0-3.8-3.8L4.5 15.5v4z" />,
};

export function PosTypeGlyph({ type, size }: { type?: string | null; size: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      {(type && POS_TYPE_PATH[type]) || <path d="M8 12h8" />}
    </svg>
  );
}

export function PosTypeIcon({ type }: { type?: string | null }) {
  const label = (type && POS_TYPE_RU[type]) || "тип неизвестен";
  return (
    <span title={label} aria-label={label} className="flex h-[26px] w-[26px] flex-none items-center justify-center rounded-[9px] bg-inset text-tx3">
      <PosTypeGlyph type={type} size={14} />
    </span>
  );
}

/** The credit mcc-codes.ru asks for: copying is allowed with a link to the site. */
export function MccCodesLink({ className = "" }: { className?: string }) {
  return (
    <a href="https://mcc-codes.ru" target="_blank" rel="noopener" className={`underline underline-offset-2 ${className}`}>
      mcc-codes.ru
    </a>
  );
}
