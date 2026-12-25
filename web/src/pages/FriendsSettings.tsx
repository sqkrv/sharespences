import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { api, unwrap, ApiError, type Friend, type FriendRequest } from "../api/client";
import { useMe } from "../auth";
import { useClients, useInvalidateFriends, useIncomingRequests } from "../hooks";
import { BankBadge, Btn, Card, Empty, ErrMsg, Input, SegTabs, Spinner } from "../components/ui";
import { Sheet } from "../components/Sheet";
import { USERNAME_MAX, afterDecision, normalizeUsername } from "../lib";

// CB-07 «Друзья и шэринг» (redesign 4e, 2026-08-12): two cuts instead of
// three — друзья (per-friend grant toggles + unfriend) and «Заявки и
// приглашения», one tab because they answer one question: «как сюда
// попадают люди». The invite link lives there, visible at rest (multi-use
// since 00025 — a claim only files a заявка, so the link re-shows safely).

type Cut = "friends" | "requests";

function useFriends() {
  return useQuery({
    queryKey: ["friends"],
    queryFn: async () => unwrap(await api.GET("/api/v1/friends")) ?? [],
  });
}

function FriendRow({ f }: { f: Friend }) {
  const [open, setOpen] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const clients = useClients();
  const invalidate = useInvalidateFriends();

  const sharing = useQuery({
    queryKey: ["friend-sharing"],
    queryFn: async () => unwrap(await api.GET("/api/v1/friends/sharing")) ?? [],
  });
  const sharedSet = new Set(
    (sharing.data ?? []).filter((s) => s.friend_user_id === f.user_id).map((s) => s.bank_client_id),
  );

  const toggle = useMutation({
    mutationFn: async ({ clientID, shared }: { clientID: number; shared: boolean }) =>
      unwrap(
        await api.PUT("/api/v1/friends/sharing", {
          body: { bank_client_id: clientID, friend_user_id: f.user_id, shared },
        }),
      ),
    onSuccess: invalidate,
  });

  const remove = useMutation({
    mutationFn: async () =>
      unwrap(await api.DELETE("/api/v1/friends/{userId}", { params: { path: { userId: f.user_id } } })),
    onSuccess: invalidate,
  });

  return (
    <Card className="p-3.5">
      <div className="flex items-center gap-2.5">
        <button type="button" className="min-w-0 flex-1 text-left" onClick={() => setOpen((v) => !v)}>
          <p className="text-sm font-bold">
            {f.display_name} <span className="font-medium text-tx4">@{f.username}</span>
          </p>
          <p className="text-[10.5px] font-medium text-tx4">
            {sharedSet.size > 0 ? `видит ${sharedSet.size} из твоих банков` : "ничего не видит"}
          </p>
        </button>
        <span className="text-tx4">{open ? "▴" : "▾"}</span>
      </div>

      {open && (
        <div className="mt-3 space-y-2 border-t border-brd pt-3">
          <p className="text-[10.5px] font-semibold tracking-wide text-tx3">ЧТО ВИДИТ {f.display_name.toUpperCase()}</p>
          {(clients.data ?? []).length === 0 && (
            <p className="text-[11.5px] font-medium text-tx4">У тебя пока нет банков — добавь их на обзоре.</p>
          )}
          {(clients.data ?? []).map((c) => {
            const shared = sharedSet.has(c.id);
            return (
              <button
                key={c.id}
                type="button"
                disabled={toggle.isPending}
                onClick={() => toggle.mutate({ clientID: c.id, shared: !shared })}
                className={`flex w-full items-center gap-2.5 rounded-xl border px-3 py-2 text-left transition ${
                  shared ? "border-acc/40 bg-acc/10" : "border-brd2 bg-srf2"
                }`}
              >
                <BankBadge name={c.bank_name ?? ""} size={24} />
                <span className="min-w-0 flex-1 text-[13px] font-semibold">
                  {c.bank_name}
                  {c.label && <span className="font-medium text-tx4"> · {c.label}</span>}
                </span>
                <span
                  className={`h-5 w-9 flex-none rounded-full p-0.5 transition ${shared ? "bg-acc" : "bg-inset"}`}
                >
                  <span
                    className={`block h-4 w-4 rounded-full bg-white transition ${shared ? "translate-x-4" : ""}`}
                  />
                </span>
              </button>
            );
          })}
          <ErrMsg error={toggle.error} />
          <p className="text-[10px] leading-snug font-medium text-tx4">
            Видит категории, проценты и вид валюты. Лимиты не передаются никогда.
          </p>

          {confirmRemove ? (
            <div className="space-y-2 rounded-xl bg-warn/5 p-3">
              <p className="text-[12px] font-medium text-warn">
                Удалить из друзей? Доступ к кешбэку отзовётся в обе стороны.
              </p>
              <div className="flex gap-2">
                <Btn variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>
                  Удалить
                </Btn>
                <Btn variant="ghost" onClick={() => setConfirmRemove(false)}>
                  Отмена
                </Btn>
              </div>
              <ErrMsg error={remove.error} />
            </div>
          ) : (
            <Btn variant="danger" className="w-full" onClick={() => setConfirmRemove(true)}>
              Удалить из друзей
            </Btn>
          )}
        </div>
      )}
    </Card>
  );
}

function FriendsCut() {
  const friends = useFriends();
  return (
    <div className="space-y-2.5" data-sid="CB-07.a">
      {friends.isPending && <Spinner />}
      <ErrMsg error={friends.error} />
      {friends.data &&
        (friends.data.length > 0 ? (
          <>
            <p className="mx-0.5 text-[11px] font-medium text-tx4">
              По умолчанию друг не видит ничего — отметь, какие банки ему открыть.
            </p>
            {friends.data.map((f) => (
              <FriendRow key={f.user_id} f={f} />
            ))}
          </>
        ) : (
          <Empty>Друзей пока нет — отправь заявку или ссылку-приглашение</Empty>
        ))}
    </div>
  );
}

// CB-07.e: right after «Принять», because a friendship opens nothing by
// itself and the setting behind the friend's row is easy to miss.
function ShareSheet({ friend, onClose }: { friend: Friend; onClose: () => void }) {
  const clients = useClients();
  const invalidate = useInvalidateFriends();
  const [open, setOpen] = useState<Set<number>>(new Set());
  const save = useMutation({
    mutationFn: async () => {
      for (const id of open) {
        unwrap(
          await api.PUT("/api/v1/friends/sharing", { body: { bank_client_id: id, friend_user_id: friend.user_id, shared: true } }),
        );
      }
    },
    onSettled: invalidate,
    onSuccess: onClose,
  });
  return (
    <Sheet onClose={onClose} title="Что открыть другу?" sid="CB-07.e">
      <div className="space-y-3 pb-1">
        <p className="text-[12.5px] leading-snug font-medium text-tx2">
          {friend.display_name} увидит категории и проценты. Лимиты останутся у тебя.
        </p>
        <div className="divide-y divide-brd/70 rounded-2xl border border-brd bg-srf2">
          {(clients.data ?? []).map((c) => {
            const on = open.has(c.id);
            return (
              <button
                key={c.id}
                type="button"
                role="switch"
                aria-checked={on}
                className="flex w-full items-center gap-3 px-3.5 py-3 text-left"
                onClick={() =>
                  setOpen((prev) => {
                    const next = new Set(prev);
                    if (!next.delete(c.id)) next.add(c.id);
                    return next;
                  })
                }
              >
                <BankBadge name={c.bank_name ?? ""} size={26} />
                <span className="min-w-0 flex-1 truncate text-[13.5px] font-semibold">
                  {c.bank_name}
                  {c.label && <span className="font-medium text-tx4"> · {c.label}</span>}
                </span>
                <span className={`h-5 w-9 flex-none rounded-full p-0.5 transition ${on ? "bg-acc" : "bg-inset"}`}>
                  <span className={`block h-4 w-4 rounded-full bg-white transition ${on ? "translate-x-4" : ""}`} />
                </span>
              </button>
            );
          })}
        </div>
        <ErrMsg error={save.error} />
        <Btn className="w-full !py-3" disabled={open.size === 0 || save.isPending} onClick={() => save.mutate()}>
          Готово
        </Btn>
        <Btn variant="ghost" className="w-full" disabled={save.isPending} onClick={onClose}>
          Пока ничего
        </Btn>
      </div>
    </Sheet>
  );
}

function RequestsCut() {
  const clients = useClients();
  const friends = useFriends();
  const [accepted, setAccepted] = useState<string | null>(null);
  const newFriend = friends.data?.find((f) => f.username === accepted);
  const [username, setUsername] = useState("");
  const [submitted, setSubmitted] = useState("");
  const me = useMe();
  const invalidate = useInvalidateFriends();

  const requests = useQuery({
    queryKey: ["friend-requests"],
    queryFn: async () => unwrap(await api.GET("/api/v1/friends/requests")),
  });

  const search = useQuery({
    queryKey: ["friend-search", submitted],
    enabled: submitted !== "",
    retry: false,
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/friends/search", { params: { query: { username: submitted } } })),
  });

  const [notice, setNotice] = useState("");
  const send = useMutation({
    mutationFn: async (name: string) =>
      unwrap(await api.POST("/api/v1/friends/requests", { body: { username: name } })),
    onSuccess: (r) => {
      setUsername("");
      setSubmitted("");
      invalidate();
      if (r.status === "accepted") setNotice("Встречная заявка уже ждала — вы теперь друзья");
      else setNotice("Заявка отправлена");
    },
  });

  const respond = useMutation({
    mutationFn: async ({ id, action }: { id: number; action: "accept" | "decline" | "cancel"; username?: string }) => {
      const path = { params: { path: { id } } };
      if (action === "cancel") return unwrap(await api.DELETE("/api/v1/friends/requests/{id}", path));
      if (action === "accept") return unwrap(await api.POST("/api/v1/friends/requests/{id}/accept", path));
      return unwrap(await api.POST("/api/v1/friends/requests/{id}/decline", path));
    },
    onSuccess: async (_, { action, username }) => {
      if (action === "accept") setAccepted(username ?? null);
      await invalidate();
      return afterDecision();
    },
  });

  const reqRow = (r: FriendRequest, actions: React.ReactNode) => (
    <div key={r.id} className="flex items-center gap-2.5 rounded-xl border border-brd bg-srf px-3 py-2.5">
      <div className="min-w-0 flex-1">
        <p className="text-[13px] font-semibold">
          {r.display_name} <span className="font-medium text-tx4">@{r.username}</span>
        </p>
        {r.via_invite && <p className="text-[10px] font-medium text-accl">пришла по твоей ссылке</p>}
      </div>
      {actions}
    </div>
  );

  return (
    <div className="space-y-4" data-sid="CB-07.b">
      <Card className="space-y-2.5 p-4">
        <p className="text-[11px] font-semibold tracking-wide text-tx3">НАЙТИ ПО ЛОГИНУ</p>
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            setNotice("");
            // Normalized client-side too, so «@Anna » and «anna» share one
            // query key instead of caching the same hit under three of them.
            setSubmitted(normalizeUsername(username));
          }}
        >
          <Input
            placeholder="Точный логин друга"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            maxLength={USERNAME_MAX + 1}
            required
          />
          <Btn type="submit" variant="soft" disabled={search.isFetching}>
            Найти
          </Btn>
        </form>
        <p className="text-[10px] font-medium text-tx4">Поиск только по точному логину — по кусочку не найдёт. Регистр и «@» не важны.</p>
        {/* «Никого не нашлось» is the server's 404, not any failure: a username
            is never cached, so offline this query always fails, and reporting
            that as a missing person is a false negative. */}
        {search.isError &&
          (search.error instanceof ApiError && search.error.status === 404 ? (
            <Empty>Никого не нашлось</Empty>
          ) : (
            <ErrMsg error={search.error} />
          ))}
        {search.data && (
          <div className="flex items-center gap-2.5 rounded-xl border border-acc/30 bg-acc/5 px-3 py-2.5">
            <div className="min-w-0 flex-1">
              <p className="text-[13px] font-semibold">
                {search.data.display_name} <span className="font-medium text-tx4">@{search.data.username}</span>
              </p>
            </div>
            {search.data.user_id === me.data?.id ? (
              // Finding yourself is a dead end only if the button pretends
              // otherwise — the API would refuse the заявка anyway (422).
              <span className="rounded-lg bg-inset px-2 py-1 text-[11px] font-semibold text-tx3">это ты</span>
            ) : (
              <Btn
                variant="soft"
                className="!px-2.5 !py-1.5 text-xs"
                disabled={send.isPending}
                onClick={() => send.mutate(search.data.username)}
              >
                Отправить заявку
              </Btn>
            )}
          </div>
        )}
        <ErrMsg error={send.error} />
        {notice && <p className="rounded-xl bg-mint/10 px-3 py-2 text-sm font-medium text-mint">{notice}</p>}
      </Card>

      {requests.isPending && <Spinner />}
      <ErrMsg error={requests.error} />
      {requests.data && (
        <>
          {(requests.data.incoming ?? []).length > 0 && (
            <div className="space-y-1.5">
              <p className="mx-0.5 text-[11px] font-semibold text-accl">Входящие</p>
              {(requests.data.incoming ?? []).map((r) =>
                reqRow(
                  r,
                  <div className="flex gap-1.5">
                    <Btn
                      variant="soft"
                      className="!px-2.5 !py-1.5 text-xs"
                      disabled={respond.isPending}
                      onClick={() => respond.mutate({ id: r.id, action: "accept", username: r.username })}
                    >
                      Принять
                    </Btn>
                    <Btn
                      variant="ghost"
                      className="!px-2.5 !py-1.5 text-xs"
                      disabled={respond.isPending}
                      onClick={() => respond.mutate({ id: r.id, action: "decline" })}
                    >
                      Отклонить
                    </Btn>
                  </div>,
                ),
              )}
            </div>
          )}
          {(requests.data.outgoing ?? []).length > 0 && (
            <div className="space-y-1.5">
              <p className="mx-0.5 text-[11px] font-semibold text-tx3">Исходящие</p>
              {(requests.data.outgoing ?? []).map((r) =>
                reqRow(
                  r,
                  <Btn
                    variant="ghost"
                    className="!px-2.5 !py-1.5 text-xs"
                    disabled={respond.isPending}
                    onClick={() => respond.mutate({ id: r.id, action: "cancel" })}
                  >
                    Отменить
                  </Btn>,
                ),
              )}
            </div>
          )}
          {(requests.data.incoming ?? []).length + (requests.data.outgoing ?? []).length === 0 && (
            <Empty>Заявок нет</Empty>
          )}
          <ErrMsg error={respond.error} />
        </>
      )}

      <InviteLinkBlock />

      {newFriend && (clients.data ?? []).length > 0 && <ShareSheet friend={newFriend} onClose={() => setAccepted(null)} />}
    </div>
  );
}

// The invite-link block inside «Заявки и приглашения» (4e): the link is one,
// alive and visible — its claimants land in the входящие right above it.
function InviteLinkBlock() {
  const invalidate = useInvalidateFriends();
  const qc = useQueryClient();
  const [copied, setCopied] = useState(false);

  const invites = useQuery({
    queryKey: ["friend-invites"],
    queryFn: async () => unwrap(await api.GET("/api/v1/friends/invites")) ?? [],
  });
  const inv = (invites.data ?? [])[0];
  const url = inv?.url ? window.location.origin + inv.url : null;
  const daysLeft = inv ? Math.max(0, Math.ceil((new Date(inv.expires_at).getTime() - Date.now()) / 86_400_000)) : 0;

  const create = useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/friends/invites")),
    onSuccess: () => {
      setCopied(false);
      qc.invalidateQueries({ queryKey: ["friend-invites"] });
      invalidate();
    },
  });

  return (
    <Card className="space-y-2.5 p-4" data-sid="CB-07.c">
      <p className="text-[11px] font-semibold tracking-wide text-tx3">ПРИГЛАШЕНИЕ ПО ССЫЛКЕ</p>
      {invites.isPending && <Spinner />}
      <ErrMsg error={invites.error} />
      {url ? (
        <>
          <p className="break-all rounded-lg bg-inset px-2.5 py-2 font-mono text-[11px] text-tx2">{url}</p>
          <div className="flex gap-2">
            {"share" in navigator && (
              <Btn
                variant="soft"
                className="flex-1"
                onClick={() => navigator.share({ url }).catch(() => {})}
              >
                Поделиться
              </Btn>
            )}
            <Btn
              variant="soft"
              className="flex-1"
              onClick={async () => {
                await navigator.clipboard.writeText(url);
                setCopied(true);
              }}
            >
              {copied ? "Скопировано ✓" : "Копировать"}
            </Btn>
          </div>
          <p className="text-[10.5px] font-medium text-tx4">
            Живёт ещё {daysLeft} дн. · перешедшие падают во входящие выше. Переход сам по себе другом не делает.
          </p>
        </>
      ) : (
        !invites.isPending && (
          <p className="text-[12px] font-medium text-tx3">
            {inv
              ? "Ссылка есть, но показать её нельзя — она из времён одноразовых ссылок. Создай новую."
              : "Для тех, кого ещё нет в приложении: одна живая ссылка, действует 7 дней."}
          </p>
        )
      )}
      <Btn variant={url ? "ghost" : "primary"} className="w-full" disabled={create.isPending} onClick={() => create.mutate()}>
        Создать новую
      </Btn>
      {url && <p className="text-[10px] font-medium text-tx4">Старая перестанет работать сразу.</p>}
      <ErrMsg error={create.error} />
    </Card>
  );
}

export default function FriendsSettings() {
  // The tab is addressable: HM-01's rows point at a waiting request, and they
  // have to land on the tab that holds it, not on the default one.
  const [params, setParams] = useSearchParams();
  const cut: Cut = params.get("tab") === "requests" ? "requests" : "friends";
  const setCut = (v: Cut) => setParams(v === "requests" ? { tab: "requests" } : {}, { replace: true });
  const incoming = useIncomingRequests();
  return (
    <>
      <div className="flex items-center justify-between">
        <h1 className="text-[22px] font-extrabold tracking-tight">Друзья и шэринг</h1>
        <Link to="/friends" className="text-[12px] font-semibold text-accl">
          Кешбэк друзей ›
        </Link>
      </div>
      <SegTabs
        sid="CB-07.d"
        value={cut}
        onChange={setCut}
        options={[
          { value: "friends", label: "Друзья" },
          { value: "requests", label: incoming > 0 ? `Заявки · ${incoming}` : "Заявки и приглашения" },
        ]}
      />
      {cut === "friends" && <FriendsCut />}
      {cut === "requests" && <RequestsCut />}
    </>
  );
}
