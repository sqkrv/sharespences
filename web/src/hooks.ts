import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Program, type Tier } from "./api/client";

// The running binary's version (ADR-0006). Public endpoint, and the value
// only changes on deploy — a long staleTime keeps it off the request path.
export function useVersion() {
  return useQuery({
    queryKey: ["version"],
    queryFn: async () => unwrap(await api.GET("/api/v1/version")),
    staleTime: 60 * 60_000,
  });
}

export function useBanks() {
  return useQuery({
    queryKey: ["banks"],
    queryFn: async () => unwrap(await api.GET("/api/v1/banks")) ?? [],
    staleTime: 5 * 60_000,
  });
}

// Bank clients (person × bank): держатель + tier live here; КБ selections
// are keyed by the client — all its cards share them.
export function useClients() {
  return useQuery({
    queryKey: ["clients"],
    queryFn: async () => unwrap(await api.GET("/api/v1/bank-clients")) ?? [],
  });
}

export function useCards() {
  return useQuery({
    queryKey: ["cards"],
    queryFn: async () => unwrap(await api.GET("/api/v1/cards")) ?? [],
  });
}

// One bank's picker catalog (current menu rows, seeded from the knowledge
// base + user-created custom rows).
export function useBankCategories(bankID: number | undefined) {
  return useQuery({
    queryKey: ["bank-categories", bankID],
    enabled: bankID != null,
    queryFn: async () =>
      unwrap(
        await api.GET("/api/v1/cashback/banks/{bank_id}/categories", {
          params: { path: { bank_id: bankID! } },
        }),
      ) ?? [],
    staleTime: 5 * 60_000,
  });
}

export function useCategories() {
  return useQuery({
    queryKey: ["categories"],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/canonical-categories")) ?? [],
    staleTime: 5 * 60_000,
  });
}

export function usePrograms() {
  return useQuery({
    queryKey: ["programs"],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/programs")) ?? [],
    staleTime: 5 * 60_000,
  });
}

export type TierInfo = { tier: Tier; program: Program };

// tier id → {tier, program}: one cached join of the seeded reference data —
// resolves a bank client's caps/slots/currency for defaults and display.
export function useTierMap() {
  return useQuery({
    queryKey: ["tiermap"],
    queryFn: async () => {
      const programs = unwrap(await api.GET("/api/v1/cashback/programs")) ?? [];
      const map = new Map<number, TierInfo>();
      await Promise.all(
        programs.map(async (p) => {
          const tiers =
            unwrap(
              await api.GET("/api/v1/cashback/programs/{id}/tiers", {
                params: { path: { id: p.id } },
              }),
            ) ?? [];
          for (const t of tiers) map.set(t.id, { tier: t, program: p });
        }),
      );
      return map;
    },
    staleTime: 5 * 60_000,
  });
}

export function usePeriods() {
  return useQuery({
    queryKey: ["periods"],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/offer-periods")) ?? [],
  });
}

// The friend requests waiting for an answer: HM-01 lists them, and the
// navbar's dot and SYS-03.f's chip show that there are any. It shares FriendsSettings'
// query key, so answering a request refreshes every badge without a second
// fetch, and useInvalidateFriends already lists that key.
export function useIncomingRequestList() {
  const requests = useQuery({
    queryKey: ["friend-requests"],
    queryFn: async () => unwrap(await api.GET("/api/v1/friends/requests")),
    staleTime: 30_000,
  });
  return requests.data?.incoming ?? [];
}

export function useIncomingRequests(): number {
  return useIncomingRequestList().length;
}

// One invalidation set for every friend-graph change: the graph, the
// grants and both cashback views (browse + lookup) move together.
export function useInvalidateFriends() {
  const qc = useQueryClient();
  return () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ["friends"] }),
      qc.invalidateQueries({ queryKey: ["friend-requests"] }),
      qc.invalidateQueries({ queryKey: ["friend-sharing"] }),
      qc.invalidateQueries({ queryKey: ["cashback-friends"] }),
      qc.invalidateQueries({ queryKey: ["lookup"] }),
    ]);
}

// useState that survives «назад»: the value is kept on the screen's own
// history entry, so returning to that entry restores it and opening the
// screen anew starts from `initial`. Not in the URL and not in browser
// storage. Browsers limit how often an entry may be rewritten, so typed text
// belongs here only after a debounce.
export function useKeptState<T extends string>(key: string, initial: T): [T, (v: T) => void] {
  const navigate = useNavigate();
  const { state } = useLocation();
  const [value, setValue] = useState<T>(() => (state as Record<string, T> | null)?.[key] ?? initial);
  useEffect(() => {
    // Read from the entry itself: several values may be written in one pass.
    const kept = (window.history.state as { usr?: Record<string, string> } | null)?.usr;
    if ((kept?.[key] ?? initial) === value) return;
    navigate(window.location.pathname + window.location.search, { replace: true, state: { ...kept, [key]: value } });
  }, [key, initial, value, navigate]);
  return [value, setValue];
}
