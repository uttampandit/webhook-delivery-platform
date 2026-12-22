import { useEffect, useRef, useState } from "react";
import { apiClient } from "../api/apiClient";
import type { DestinationActivitySnapshotDto, IncidentAttemptLinkDto } from "../api/dto";
import type { EventFilter } from "./eventFilter";
import { DestinationActivityCard, localTime } from "./ActivityCard";
import { IncidentExplanation } from "./IncidentExplanation";
import { useVisiblePolling } from "../api/useVisiblePolling";

type ActivityProps = {
  onFilter: (filter: EventFilter) => void;
  onAttempt?: (attempt: IncidentAttemptLinkDto, trigger: HTMLAnchorElement) => void;
};

export function DestinationActivity(props: ActivityProps) {
  const [minutes, setMinutes] = useState(5);
  return <ActivityWindow key={minutes} {...props} minutes={minutes} apply={setMinutes} />;
}

function ActivityWindow({ onFilter, onAttempt, minutes, apply }: ActivityProps & {
  minutes: number;
  apply: (minutes: number) => void;
}) {
  const presets = [5, 15, 30, 60, 360, 1440];
  const picker = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    function dismiss(event: PointerEvent) {
      const element = picker.current;
      if (element?.open && event.target instanceof Node && !element.contains(event.target)) element.open = false;
    }
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, []);
  function choose(value: number) {
    if (picker.current) picker.current.open = false;
    apply(value);
  }
  const [snapshot, setSnapshot] = useState<DestinationActivitySnapshotDto | null>(null);
  const [refreshFailed, setRefreshFailed] = useState(false);
  const status = useVisiblePolling(async (signal) => {
    try {
      const next = await apiClient.getDestinationActivity(signal, minutes);
      if (!signal.aborted) {
        setSnapshot(next);
        setRefreshFailed(false);
      }
    } catch (error) {
      if (!signal.aborted) setRefreshFailed(true);
      throw error;
    }
  }, true);

  // Compare the same interval on a common scale across both receivers.
  const [selection, select] = useState<number | null>(null);
  const [hover, preview] = useState<number | null>(null);
  let peak = 0;
  let latest = 0;
  for (const item of snapshot?.items ?? []) {
    for (const [index, bin] of item.history.entries()) {
      peak = Math.max(peak, bin.acknowledged, bin.failed_attempts);
      if (bin.acknowledged || bin.failed_attempts) latest = Math.max(latest, index);
    }
  }
  const active = selection ?? latest;
  const history = { peak, active, inspecting: hover ?? active, select, preview };
  const refreshMessage = refreshFailed
    ? snapshot ? "Refresh failed. Showing the last available snapshot." : "Delivery activity is unavailable. Retrying automatically."
    : status === "paused" ? "Live updates are paused." : null;

  return (
    <section aria-labelledby="activity-heading" className="destination-section activity-panel">
      <header className="activity-panel-heading">
        <div>
          <h3 id="activity-heading">Delivery activity</h3>
          {snapshot && (
            <p>Acknowledgments and failures from the last {snapshot.window_seconds / 60} {minutes === 1 ? "minute" : "minutes"}</p>
          )}
        </div>
        <div className="activity-tools">
          {snapshot && <p className="activity-sampled">
            Updated <time dateTime={snapshot.sampled_at} title={localTime(snapshot.sampled_at)}>{new Date(snapshot.sampled_at).toLocaleTimeString()}</time>
          </p>}
          <details ref={picker} className="range-picker" onKeyDown={(event) => {
            if (event.key === "Escape") {
              event.currentTarget.open = false;
              event.currentTarget.querySelector("summary")?.focus();
            }
          }}>
            <summary>
              <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
                <circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" />
              </svg>
              Last {minutes % 60 === 0 ? `${minutes / 60} hr` : `${minutes} min`}
              <svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.7" aria-hidden="true"><path d="m3 6 5 5 5-5" /></svg>
            </summary>
            <form className="range-options" onSubmit={(event) => {
              event.preventDefault();
              choose(Number(new FormData(event.currentTarget).get("minutes")));
            }}>
              <strong>Time range</strong>
              <div className="range-presets">
                {presets.map(value => (
                  <button key={value} type="button" aria-pressed={value === minutes} onClick={() => choose(value)}>
                    {value < 60 ? `${value} min` : `${value / 60} hr`}
                  </button>
                ))}
              </div>
              <label htmlFor="range-minutes">Custom range <span>1–1,440 min</span></label>
              <div className="range-entry">
                <input id="range-minutes" type="number" name="minutes" required min="1" max="1440" step="1" defaultValue={minutes} />
                <button type="submit">Apply</button>
              </div>
            </form>
          </details>
        </div>
      </header>
      <p aria-live="polite" className="activity-refresh" role="status">{refreshMessage}</p>
      {snapshot === null && !refreshMessage ? <p>Loading delivery activity…</p> : null}
      {snapshot?.items.length === 0 && <p className="empty-state">No destinations are configured.</p>}
      {snapshot && snapshot.items.length > 0 && (
        <div className="activity-grid">
          {snapshot.items.map((item) => <DestinationActivityCard history={history} item={item} minutes={minutes} sampledAt={snapshot.sampled_at} onFilter={onFilter} key={item.code} />)}
        </div>
      )}
      {onAttempt && <IncidentExplanation minutes={minutes} onAttempt={onAttempt} />}
    </section>
  );
}
