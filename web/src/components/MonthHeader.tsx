import type { ReactNode } from "react";
import { useClients } from "../hooks";
import { MonthPicker } from "./MonthPicker";
import { BackButton } from "./ui";

// The header of a screen that answers «чем платить» for one shop, category or
// code: whose answer it is and the month it is for. What is said about the name
// goes under it, so that the picker has its place whatever the name's length.
export function MonthHeader({
  mark,
  title,
  tag,
  month,
  onMonth,
}: {
  mark?: ReactNode;
  title: string;
  tag?: string;
  month: string;
  onMonth: (iso: string) => void;
}) {
  const clients = useClients();
  return (
    <div className="flex items-center gap-2.5">
      <BackButton fallback="/search" />
      {mark}
      <div className="min-w-0 flex-1">
        <h1 className="line-clamp-2 text-base leading-5 font-extrabold tracking-tight wrap-anywhere">{title}</h1>
        {tag && <span className="inline-block rounded-md bg-inset px-1.5 py-[1px] text-[10px] font-bold text-tx3">{tag}</span>}
      </div>
      {clients.data?.length ? <MonthPicker value={month} onChange={onMonth} compact /> : null}
    </div>
  );
}
