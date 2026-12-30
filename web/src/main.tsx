import { StrictMode, useLayoutEffect } from "react";
import { createRoot } from "react-dom/client";
import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Routes, Route, Outlet, Navigate, useLocation, useNavigationType, useSearchParams } from "react-router-dom";
import { ApiError } from "./api/client";
import { RequireAuth } from "./auth";
import { OfflineChip, recheckNetwork, ReloadPrompt, usePrefetchOffline } from "./pwa";
import DevChip from "./dev/DevChip";
import RecognitionChip from "./components/RecognitionChip";
import NavBar from "./components/NavBar";
import Login from "./pages/Login";
import Register from "./pages/Register";
import Password from "./pages/Password";
import Welcome from "./pages/Welcome";
import Home from "./pages/Home";
import Overview from "./pages/Overview";
import Banks from "./pages/Banks";
import BankNew from "./pages/BankNew";
import PeriodNew from "./pages/PeriodNew";
import Period from "./pages/Period";
import Search from "./pages/Search";
import Pos from "./pages/Pos";
import Chain from "./pages/Chain";
import Mcc from "./pages/Mcc";
import BankCategory from "./pages/BankCategory";
import PosNew from "./pages/PosNew";
import PartnerNew from "./pages/PartnerNew";
import Friends from "./pages/Friends";
import FriendsSettings from "./pages/FriendsSettings";
import FriendJoin, { InviteGate } from "./pages/FriendJoin";
import Perks from "./pages/Perks";
import Perk, { PerkHistory } from "./pages/Perk";
import Services from "./pages/Services";
import Account from "./pages/Account";
import Moderation from "./pages/Moderation";
import Stub from "./pages/Stub";
import "./index.css";

// Client errors (4xx) are answers, not glitches — don't retry them.
// networkMode 'always' everywhere: the service worker IS the network for this
// app, and it answers with a cached response while the radio is off, so
// navigator.onLine must not gate a request. The two weaker modes both break
// on a genuinely offline device:
//   'online'       — the default — never fires at all, so no fetch reaches the SW;
//   'offlineFirst' — fires once, then gates the RETRY on navigator.onLine, so a
//                    query the SW cannot answer parks at fetchStatus 'paused'
//                    forever: isPending stays true, error stays undefined, and
//                    the screen shows «Загрузка…» that never resolves.
// For mutations the same gate is what turned an offline write into a silent
// deferral — the tap did nothing, then replayed by itself on reconnect.
// docs/specs/pwa.md scopes this app to offline READ: a write must fail where
// the user can see it, and nothing may be queued behind their back.
// A request that dies before reaching the server is first-hand evidence the
// probe has not caught up with yet (it re-runs on foreground return, or every
// 15s once already offline). Re-probing on such a failure is what makes the
// chip — and with it the link to the status page — appear at the moment the
// user hits the outage, instead of on their next app switch.
const queryClient: QueryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (err, query) => {
      recheckNetwork(err);
      if (query.queryKey[0] !== "me") recheckSession(err);
    },
  }),
  mutationCache: new MutationCache({
    onError: (err) => {
      recheckNetwork(err);
      recheckSession(err);
    },
  }),
  defaultOptions: {
    queries: {
      networkMode: "always",
      // 'always' also flips this default to false, which would leave
      // cache-served data on screen after the network returns.
      refetchOnReconnect: true,
      // Nor is a timeout worth repeating: each attempt costs its full length.
      retry: (count, err) =>
        !(err instanceof ApiError && err.status < 500) &&
        !(err instanceof DOMException) &&
        count < 2,
    },
    mutations: { networkMode: "always" },
  },
});

// A session ends in the middle of use: its lifetime is fixed, not extended by
// visits. Any request can be the first to learn of it, so a 401 re-reads the
// account, and RequireAuth takes a signed-out user to /login. A 401 that means
// something else (a wrong password on /login) changes nothing here.
function recheckSession(err: unknown) {
  if (err instanceof ApiError && err.status === 401) void queryClient.invalidateQueries({ queryKey: ["me"] });
}

// The retired /lookup URL, kept as a redirect for cached shells/bookmarks.
function LegacyLookup() {
  const [params] = useSearchParams();
  const cat = params.get("cat");
  return <Navigate replace to={cat ? `/pos?cat=${cat}` : "/search"} />;
}

// Phone-shaped shell per the design: content column + fixed bottom navbar.
// Top padding clears the status bar in standalone PWA (viewport-fit=cover)
// and then keeps 1rem of air below it. ⚠️ It used to be max(inset, 1rem),
// which parks the first row exactly on the status bar's edge — and since
// iOS 26 the system blurs content under the status bar with a soft scroll
// edge whose feathering reaches past that edge, so on iOS 27 the header
// rendered smeared at rest. The inset is additive now, not a floor.
function Shell() {
  usePrefetchOffline();
  // A newly opened screen starts at its top; without this one drawn from cache
  // keeps the scroll of the screen before it. «Назад» is left to the browser,
  // which returns to where the list was.
  const { pathname } = useLocation();
  const opened = useNavigationType() === "PUSH";
  useLayoutEffect(() => {
    if (opened) window.scrollTo(0, 0);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pathname]);
  return (
    <div className="mx-auto min-h-dvh max-w-md">
      <main className="space-y-4 px-4 pt-[calc(env(safe-area-inset-top)+1rem)] pb-28">
        <Outlet />
      </main>
      <NavBar />
      <OfflineChip />
      <RecognitionChip />
      <ReloadPrompt />
      <DevChip />
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      {/* useTransitions={false}: by default every navigation commits inside
          React.startTransition, a task after the tap. iOS 27 opens the
          keyboard only for a focus made inside the user gesture, so
          CB-01 → CB-04's search hand-off came up without a keyboard. No route
          suspends, so the transition never kept anything on screen. */}
      <BrowserRouter useTransitions={false}>
        <Routes>
          <Route path="/login" element={<Login />} />
          <Route path="/register" element={<Register />} />
          <Route path="/password" element={<Password />} />
          <Route path="/welcome" element={<Welcome />} />
          {/* /join is the short form printed on the invite (4e); the old
              /friends/join links keep working. Without a session both show the
              guest page instead of the sign-in form. */}
          <Route
            element={
              <InviteGate>
                <RequireAuth>
                  <Shell />
                </RequireAuth>
              </InviteGate>
            }
          >
            <Route path="/join/:token" element={<FriendJoin />} />
            <Route path="/friends/join/:token" element={<FriendJoin />} />
          </Route>
          <Route
            element={
              <RequireAuth>
                <Shell />
              </RequireAuth>
            }
          >
            <Route path="/" element={<Overview />} />
            <Route path="/banks" element={<Banks />} />
            <Route path="/banks/new" element={<BankNew />} />
            <Route path="/periods/new" element={<PeriodNew />} />
            <Route path="/periods/:id" element={<Period />} />
            <Route path="/search" element={<Search />} />
            <Route path="/pos/new" element={<PosNew />} />
            <Route path="/pos" element={<Pos />} />
            <Route path="/chain/:id" element={<Chain />} />
            <Route path="/mcc/:code" element={<Mcc />} />
            <Route path="/category/:id" element={<BankCategory />} />
            {/* The old CB-04 address — cached PWA shells and bookmarks still
                open it: a category deep link becomes the POS view, the rest
                lands on the search screen. */}
            <Route path="/lookup" element={<LegacyLookup />} />
            {/* Партнёрки live on the bank cards since v2; the old list
                address forwards there. */}
            <Route path="/partners" element={<Navigate replace to="/banks" />} />
            <Route path="/partners/new" element={<PartnerNew />} />
            <Route path="/friends" element={<Friends />} />
            <Route path="/friends/settings" element={<FriendsSettings />} />
            <Route path="/perks" element={<Perks />} />
            <Route path="/perks/:perkId" element={<Perk />} />
            <Route path="/perks/:perkId/history" element={<PerkHistory />} />
            <Route path="/services" element={<Services />} />
            <Route path="/account" element={<Account />} />
            <Route path="/moderation" element={<Moderation />} />
            <Route path="/home" element={<Home />} />
            <Route path="/groups" element={<Stub title="Группы" />} />
            <Route path="/history" element={<Stub title="История" />} />
          </Route>
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
