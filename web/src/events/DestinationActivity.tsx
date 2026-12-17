import { useEffect, useRef, useState } from "react";
import { apiClient } from "../api/apiClient";
import type { DestinationActivityDto, DestinationActivitySnapshotDto, IncidentAttemptLinkDto } from "../api/dto";
import { type EventFilter, failureLabel } from "./eventFilter";
import { ActivityHistory, type HistoryView } from "./ActivityHistory";
import { IncidentExplanation } from "./IncidentExplanation";
import { useVisiblePolling } from "../api/useVisiblePolling";

function duration(milliseconds: number): string {
  if (milliseconds < 1_000) return `${milliseconds} ms`;
  if (milliseconds < 60_000) return `${(milliseconds / 1_000).toFixed(1)} s`;
  if (milliseconds < 3_600_000) return `${Math.floor(milliseconds / 60_000)} min`;
  return `${(milliseconds / 3_600_000).toFixed(1)} h`;
}

function localTime(value: string): string {
  return new Date(value).toLocaleString();
}

function destinationStatus(item: DestinationActivityDto) {
  if (item.stopped > item.exhausted) return { tone: "exhausted", label: "Needs attention" };
  if (item.exhausted > 0) return { tone: "exhausted", label: "Retries exhausted" };
  if (item.backlog > 0) return { tone: "pending", label: "Work pending" };
  if (item.acknowledged > 0) return { tone: "clear", label: "Queue clear" };
  if (item.failures.length > 0) return { tone: "pending", label: "Recent failures" };
  return { tone: "idle", label: "No recent activity" };
}

function DestinationActivityCard({
  item, sampledAt, minutes, history, onFilter,
}: {
  item: DestinationActivityDto;
  history: HistoryView;
  sampledAt: string;
  minutes: number;
  onFilter: (filter: EventFilter) => void;
}) {
  function filterButton(kind: Exclude<EventFilter["kind"], "failure" | "lookup">, count: number, label: string) {
    return (
      <button
        aria-label={`View ${item.code} ${label} (${count})`}
        className="activity-link"
        onClick={() => onFilter({ destination: item.code, kind })}
        type="button"
      >{count}</button>
    );
  }
  const status = destinationStatus(item);
  return (
    <section aria-label={`${item.code} delivery activity`} className="activity-card" data-tone={status.tone}>
      <header className="activity-card-heading">
        <h4>{item.code}</h4>
        <span className="activity-badge">{status.label}</span>
      </header>
      <dl className="activity-summary">
        <div className="activity-backlog"><dt>Backlog</dt><dd>{filterButton("backlog", item.backlog, "backlog")}</dd></div>
        <div><dt>Oldest in backlog</dt><dd>{item.oldest_backlog_ms === null ? "—" : duration(item.oldest_backlog_ms)}</dd></div>
        <div><dt>Stopped deliveries</dt><dd>{filterButton("stopped", item.stopped, "stopped deliveries")}</dd></div>
      </dl>
      {item.stopped > 0 && (
        <div className="stopped-inbox">
          <h5>Currently stopped</h5>
          <p>Automatic attempts have stopped. Open a count to review the affected events before replaying.</p>
          <dl>
            <div><dt>Exhausted retries</dt><dd>{filterButton("exhausted", item.exhausted, "exhausted deliveries")}</dd></div>
            <div><dt>Permanent HTTP errors</dt><dd>{filterButton("permanent_http", item.permanent_http, "permanent HTTP errors")}</dd></div>
            <div><dt>Configuration failures</dt><dd>{filterButton("local_configuration", item.local_configuration, "configuration failures")}</dd></div>
          </dl>
        </div>
      )}
      <dl className="activity-acknowledgments">
        <div><dt>Acknowledged</dt><dd>{item.acknowledged}</dd></div>
        <div><dt>p95 acknowledgment latency</dt><dd>{item.ack_latency_p95_ms === null ? "—" : duration(item.ack_latency_p95_ms)}</dd></div>
        <div><dt>Latest acknowledgment</dt><dd>{item.last_acknowledged_at === null ? "—" : (
          <time dateTime={item.last_acknowledged_at}>{localTime(item.last_acknowledged_at)}</time>
        )}</dd></div>
      </dl>
      <ActivityHistory item={item} sampledAt={sampledAt} minutes={minutes} view={history} />
      <div className="activity-failures">
        <h5>Top recent failure causes</h5>
        {item.failures.length === 0 ? <p>No failed attempts in this window.</p> : (
          <ul>
            {item.failures.map((failure) => {
              const label = failureLabel(failure.cause);
              return (
                <li key={failure.cause}>
                  <div>
                    <button
                      aria-label={`View ${item.code} ${label} failures (${failure.count})`}
                      className="activity-link"
                      onClick={() => onFilter({
                        destination: item.code, kind: "failure", cause: failure.cause, sampledAt, ...(minutes === 5 ? {} : { minutes }),
                      })}
                      type="button"
                    >{label}</button>
                    <time dateTime={failure.last_at}>{localTime(failure.last_at)}</time>
                  </div>
                  <span>{failure.count} {failure.count === 1 ? "attempt" : "attempts"}</span>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </section>
  );
}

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
