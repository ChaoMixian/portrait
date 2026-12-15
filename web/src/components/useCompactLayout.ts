import { useSyncExternalStore } from "react";
const query = window.matchMedia("(max-width: 700px)");
const subscribe = (callback: () => void) => {
  query.addEventListener("change", callback);
  return () => query.removeEventListener("change", callback);
};
export function useCompactLayout() {
  return useSyncExternalStore(subscribe, () => query.matches, () => false);
}
