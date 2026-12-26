import { useEffect, useState } from "react";
import { Link, Navigate, useLocation } from "react-router-dom";
import { useMe } from "../auth";
import { BankBadge, Btn, Card, Pct } from "../components/ui";
import DevChip from "../dev/DevChip";
import { LegalFooter, Logo } from "./Login";

// Shops and plain categories in turn: the search answers both.
const EXAMPLES: { emoji: string; title: string; category?: string; bank: string; percent: string; currency: "rub" | "points" }[] = [
  { emoji: "🛒", title: "Пятёрочка", category: "Супермаркеты", bank: "Т-Банк", percent: "5", currency: "rub" },
  { emoji: "🍽️", title: "Кафе и рестораны", bank: "Альфа-Банк", percent: "7", currency: "rub" },
  { emoji: "⛽", title: "Лукойл", category: "АЗС", bank: "ВТБ", percent: "10", currency: "rub" },
  { emoji: "💊", title: "Аптеки", bank: "Ozon Банк", percent: "5", currency: "rub" },
  { emoji: "👟", title: "Спортмастер", category: "Спортивные товары", bank: "СберБанк", percent: "7", currency: "points" },
  { emoji: "🚕", title: "Такси", bank: "Яндекс Пэй", percent: "5", currency: "points" },
];
const EXAMPLE_MS = 3000;

// The answer the app gives, for one purchase after another: a different
// purchase, a different card. With reduced motion the first example stays.
// Labelled as an example: real banks and shops with invented percents would
// otherwise read as current offers.
function Example() {
  const [i, setI] = useState(0);
  useEffect(() => {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const timer = setInterval(() => setI((n) => (n + 1) % EXAMPLES.length), EXAMPLE_MS);
    return () => clearInterval(timer);
  }, []);
  const e = EXAMPLES[i];
  return (
    <div className="mt-5">
      <p className="text-xs font-semibold text-tx3">Пример</p>
      <Card className="mt-1.5 px-3.5 py-3">
        <div key={i} className="example-in flex min-h-10 items-center gap-3">
          <span className="w-6 flex-none text-center text-lg">{e.emoji}</span>
          <span className="min-w-0 flex-1">
            <span className="block text-sm font-bold">{e.title}</span>
            {e.category && <span className="block text-[11px] font-medium text-tx4">{e.category}</span>}
          </span>
          <BankBadge name={e.bank} size={22} />
          <Pct percent={e.percent} currency={e.currency} className="text-base" />
        </div>
      </Card>
    </div>
  );
}

// SYS-06: what someone without a session sees first: what the app answers,
// examples of the answer, and the two ways in.
export default function Welcome() {
  const { state } = useLocation();
  const me = useMe();
  if (me.isSuccess) return <Navigate to="/" replace />;
  return (
    <div className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center p-4">
      <div className="mb-5">
        <Logo size={56} />
      </div>
      <h1 className="text-[26px] leading-tight font-extrabold tracking-tight">Какой картой платить, чтобы вернулось больше</h1>
      <p className="mt-2 text-sm leading-snug font-medium text-tx3">
        Отметь кешбэк в своих банках. На кассе набери магазин или категорию и увидишь лучшую карту.
      </p>
      <Example />
      <div className="mt-6 flex flex-col gap-2">
        <Link to="/register" state={state} className="block">
          <Btn className="w-full !py-3">Создать аккаунт</Btn>
        </Link>
        <Link to="/login" state={state} className="block">
          <Btn variant="ghost" className="w-full !py-3">Войти</Btn>
        </Link>
      </div>
      <LegalFooter />
      <DevChip />
    </div>
  );
}
