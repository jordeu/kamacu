import { SegmentedChoice } from "@/components/ui/SegmentedChoice";
import type { ActivityWindow } from "@/lib/useActivityView";

/**
 * Toggling writes `kamacu.activity.window` (via the onWindowChange callback
 * wired to useActivityView) and updates the useActivity query key — one
 * refetch, one loading state (Phase 10 D-01).
 */
export function WindowToggle({
  window,
  onWindowChange,
}: {
  window: ActivityWindow;
  onWindowChange: (w: ActivityWindow) => void;
}) {
  return (
    <SegmentedChoice
      label="Activity period"
      value={window}
      onChange={onWindowChange}
      options={[{ value: "week", label: "Week" }, { value: "month", label: "Month" }]}
    />
  );
}
