import { useEffect, useRef } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useLocation, useNavigate, useParams } from "react-router-dom";
import { ApiError, api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { useClients, useInvalidateFriends } from "../hooks";
import { Btn, Card, ErrMsg, Spinner } from "../components/ui";
import DevChip from "../dev/DevChip";
import { BrandMark, LegalFooter, type AuthState } from "./Login";

// CB-08 «Приглашение в друзья»: the landing for an invite link. The link is
// multi-use and a claim files a friend REQUEST: the inviter confirms it in
// their входящие. Someone without an account sees who invites them (CB-08.b),
// and that page says the request goes out with the sign-in, so it is sent
// without a second tap. Anyone already signed in sends it with the button:
// opening a link alone must not tell its owner who opened it.

function useInviter(token: string) {
  return useQuery({
    queryKey: ["invite-preview", token],
    queryFn: async () => unwrap(await api.POST("/api/v1/friends/invites/preview", { body: { token } })),
    retry: false,
  });
}

const deadLink = (e: unknown) => e instanceof ApiError && (e.status === 404 || e.status === 409 || e.status === 410);

// Outside the shell, for a visitor without a session.
export function InviteGuest() {
  const { token = "" } = useParams();
  const location = useLocation();
  const inviter = useInviter(token);
  if (inviter.isPending) return <Spinner />;
  const name = inviter.data?.display_name;
  const dead = deadLink(inviter.error);
  const state: AuthState = dead ? {} : { from: location.pathname, invite: true };
  return (
    <div className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center p-4" data-sid="CB-08.b">
      <BrandMark />
      {name && (
        <span className="mb-4 flex h-14 w-14 items-center justify-center rounded-full bg-acc/20 text-xl font-extrabold text-accl">
          {[...name][0].toUpperCase()}
        </span>
      )}
      <h1 className="text-[26px] leading-tight font-extrabold tracking-tight break-words">
        {name ? `${name} зовёт тебя в друзья` : dead ? "Приглашение больше не действует" : "Приглашение в друзья"}
      </h1>
      <p className="mt-2 text-sm leading-snug font-medium text-tx3">
        В Sharespences видно, какой картой платить. А с другом ещё и карты, которые вы открыли друг другу.
      </p>
      <p className="mt-2 text-[12px] leading-snug font-medium text-tx4">
        {dead ? "Попроси друга прислать новую ссылку." : "Заявка в друзья уйдёт сама, как только войдёшь."}
      </p>
      {!dead && <ErrMsg error={inviter.error} />}
      <div className="mt-6 flex flex-col gap-2">
        <Link to="/register" state={state} className="block">
          <Btn className="w-full !py-3">Создать аккаунт</Btn>
        </Link>
        <Link to="/login" state={state} className="block">
          <Btn variant="ghost" className="w-full !py-3">У меня есть аккаунт</Btn>
        </Link>
      </div>
      <LegalFooter />
      <DevChip />
    </div>
  );
}

// Picks the guest page or the app for an invite link; `children` is the
// signed-in app.
export function InviteGate({ children }: { children: React.ReactNode }) {
  const me = useMe();
  if (me.isPending) return <Spinner />;
  if (me.error instanceof ApiError && me.error.status === 401) return <InviteGuest />;
  return children;
}

export default function FriendJoin() {
  const { token = "" } = useParams();
  const location = useLocation();
  const agreed = (location.state as { claim?: boolean } | null)?.claim === true;
  const navigate = useNavigate();
  const invalidate = useInvalidateFriends();
  const clients = useClients();
  const inviter = useInviter(token);

  const claim = useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/friends/invites/claim", { body: { token } })),
    onSuccess: invalidate,
  });
  const sent = useRef(false);
  const { mutate } = claim;
  useEffect(() => {
    if (!agreed || sent.current) return;
    sent.current = true;
    mutate();
  }, [agreed, mutate]);

  const res = claim.data;
  // A new account goes on to its own banks, and the request is named there.
  // The feed goes into history first, so that «назад» does not return here.
  const newcomer = agreed && res != null && clients.data?.length === 0;
  const requestTo = res?.status === "request_sent" ? res.inviter.display_name : undefined;
  useEffect(() => {
    if (!newcomer) return;
    navigate("/", { replace: true });
    navigate("/banks/new", { state: { requestTo } });
  }, [newcomer, requestTo, navigate]);
  const who = res && (
    <>
      {res.inviter.display_name} <span className="font-medium text-tx4">@{res.inviter.username}</span>
    </>
  );

  if (agreed && (claim.isIdle || claim.isPending || clients.isPending || newcomer)) return <Spinner />;

  return (
    <div className="pt-6">
      <Card className="space-y-3 p-5 text-center" data-sid="CB-08.a">
        {res ? (
          <>
            <p className="text-3xl">{res.status === "accepted" || res.status === "already_friends" ? "🤝" : "💌"}</p>
            {res.status === "accepted" ? (
              <>
                <p className="text-base font-bold">Теперь вы друзья с {who}</p>
                <p className="text-[12px] font-medium text-tx3">
                  Встречная заявка уже ждала. Пока вы ничего не видите друг у друга: отметь, какие банки открыть, и
                  попроси о том же в ответ.
                </p>
              </>
            ) : res.status === "already_friends" ? (
              <>
                <p className="text-base font-bold">Вы уже друзья с {who}</p>
                <p className="text-[12px] font-medium text-tx3">Что открыто другу, настраивается в «Друзья и шэринг».</p>
              </>
            ) : res.status === "already_requested" ? (
              <>
                <p className="text-base font-bold">Заявка уже отправлена {who}</p>
                <p className="text-[12px] font-medium text-tx3">Осталось дождаться подтверждения.</p>
              </>
            ) : (
              <>
                <p className="text-base font-bold">Заявка отправлена {who}</p>
                <p className="text-[12px] font-medium text-tx3">
                  Вы станете друзьями, когда её подтвердят. Какие банки открыть другу, каждый решает сам.
                </p>
              </>
            )}
            <div className="flex flex-col gap-2">
              <Link to="/friends/settings" className="block">
                <Btn className="w-full">Друзья и шэринг</Btn>
              </Link>
              <Link to="/friends" className="block">
                <Btn variant="ghost" className="w-full">
                  Кешбэк друзей
                </Btn>
              </Link>
            </div>
          </>
        ) : (
          <>
            <p className="text-3xl">💌</p>
            <p className="text-base font-bold break-words">
              {inviter.data ? `${inviter.data.display_name} зовёт тебя в друзья` : "Приглашение в друзья"}
            </p>
            <p className="text-[12px] font-medium text-tx3">
              Отправь заявку. Когда её подтвердят, вы сможете открыть друг другу свои категории кешбэка.
            </p>
            <Btn className="w-full" disabled={claim.isPending || token === ""} onClick={() => claim.mutate()}>
              Отправить заявку
            </Btn>
            <ErrMsg error={claim.error} />
          </>
        )}
      </Card>
    </div>
  );
}
