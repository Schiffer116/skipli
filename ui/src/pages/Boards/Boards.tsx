import { useCallback, useState } from "react";
import { Outlet, useLoaderData } from "react-router";

import { GUEST } from "@/offline/guest";
import { make } from "@/offline/pending";
import { revisionOf } from "@/utils/revision";

import Header from "./Header";
import OfflineBanner from "./OfflineBanner";
import type { FavoritesContext } from "./favorites";
import type { boardsLoader, Favorite } from "./loaders";

// Keyed by the loader's data, so reloading it starts the layout afresh.
export default function BoardsRoute() {
  const loaderData = useLoaderData<typeof boardsLoader>();
  return <Boards key={revisionOf(loaderData)} loaderData={loaderData} />;
}

function Boards({
  loaderData,
}: {
  loaderData: Awaited<ReturnType<typeof boardsLoader>>;
}) {
  const [favorites, setFavorites] = useState(loaderData.favorites);
  const [me, setMe] = useState(loaderData.me);

  const renameFavorite = useCallback(
    (id: string, name: string) =>
      setFavorites((favorites) =>
        favorites.some((f) => f.id === id && f.name !== name)
          ? favorites.map((f) => (f.id === id ? { ...f, name } : f))
          : favorites,
      ),
    [],
  );

  const toggleFavorite = async (board: Favorite) => {
    const old = favorites;
    const favorite = !old.some((f) => f.id === board.id);
    setFavorites(
      favorite ? [...old, board] : old.filter((f) => f.id !== board.id),
    );

    const outcome = await make({
      type: "favoriteBoard",
      boardId: board.id,
      favorite,
    });
    if (outcome === "dropped") setFavorites(old);
  };

  const orderFavorites = async (ordered: Favorite[]) => {
    const old = favorites;
    setFavorites(ordered);

    const outcome = await make({
      type: "orderFavorites",
      boardIds: ordered.map((f) => f.id),
    });
    if (outcome === "dropped") setFavorites(old);
  };

  return (
    <div className="flex flex-col h-dvh bg-background">
      <Header
        me={me}
        setMe={setMe}
        favorites={favorites}
        orderFavorites={orderFavorites}
      />
      {/* A guest has nothing to sync, online or not. */}
      {me.id !== GUEST.id && <OfflineBanner />}
      {/* The page takes whatever height the header and banner leave. */}
      <div className="flex-1 min-h-0 overflow-y-auto">
        <Outlet
          context={
            {
              me,
              favorites,
              toggleFavorite,
              renameFavorite,
            } satisfies FavoritesContext
          }
        />
      </div>
    </div>
  );
}
