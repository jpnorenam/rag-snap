import { Suspense } from "react";
import TeamsScreen from "@/components/TeamsScreen";

// The teams screen reads the `?team=` query param via useSearchParams, which
// must be wrapped in Suspense for the static export build.
export default function Teams() {
  return (
    <Suspense fallback={null}>
      <TeamsScreen />
    </Suspense>
  );
}
