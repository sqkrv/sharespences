import { Link } from "react-router-dom";
import { useIncomingRequestList } from "../hooks";
import Stub from "./Stub";

// HM-01 «Главная»: the module is not built, but what waits for an answer is
// announced here and nowhere else (the navbar's dot leads to it).
export default function Home() {
  const incoming = useIncomingRequestList();
  if (incoming.length === 0) return <Stub title="Главная" />;
  return (
    <>
      <h1 className="text-[23px] font-extrabold tracking-tight">Главная</h1>
      <section className="space-y-1.5" data-sid="HM-01.a">
        <h2 className="mx-0.5 text-[13px] font-bold">Требует внимания</h2>
        {incoming.map((r) => (
          <Link
            key={r.id}
            to="/friends/settings?tab=requests"
            className="flex items-center gap-3 rounded-2xl border border-brd bg-srf px-3.5 py-3"
          >
            <span className="flex h-9 w-9 flex-none items-center justify-center rounded-full bg-acc/20 text-sm font-extrabold text-accl">
              {[...r.display_name][0]?.toUpperCase()}
            </span>
            <span className="min-w-0 flex-1">
              <span className="block truncate text-sm font-bold">{r.display_name} хочет дружить</span>
              <span className="block truncate text-[11px] font-medium text-tx4">
                {r.via_invite ? "По твоей ссылке" : `@${r.username}`}
              </span>
            </span>
            <span className="text-tx4">›</span>
          </Link>
        ))}
      </section>
      <p className="px-0.5 text-[11px] font-medium text-tx4">Остальная Главная ещё в разработке.</p>
    </>
  );
}
