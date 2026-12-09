import { useState } from "react";
import { apiClient } from "../api/apiClient";
import type { DestinationActivityDto, DestinationActivitySnapshotDto } from "../api/dto";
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
  if (item.exhausted > 0) return { tone: "exhausted", label: "Retries exhausted" };
  if (item.backlog > 0) return { tone: "pending", label: "Work pending" };
  if (item.acknowledged > 0) return { tone: "clear", label: "Queue clear" };
  return { tone: "idle", label: "No recent activity" };
}

function DestinationActivityCard({ item }: { item: DestinationActivityDto }) {
  const status = destinationStatus(item);
  return (
    <section aria-label={`${item.code} delivery activity`} className="activity-card" data-tone={status.tone}>
      <header className="activity-card-heading">
        <h4>{item.code}</h4>
        <span className="activity-badge">{status.label}</span>
      </header>
      <dl className="activity-summary">
        <div className="activity-backlog"><dt>Backlog</dt><dd>{item.backlog}</dd></div>
        <div><dt>Oldest in backlog</dt><dd>{item.oldest_backlog_ms === null ? "—" : duration(item.oldest_backlog_ms)}</dd></div>
        <div><dt>Exhausted deliveries</dt><dd>{item.exhausted}</dd></div>
      </dl>
      <dl className="activity-acknowledgments">
        <div><dt>Acknowledged</dt><dd>{item.acknowledged}</dd></div>
        <div><dt>p95 acknowledgment latency</dt><dd>{item.ack_latency_p95_ms === null ? "—" : duration(item.ack_latency_p95_ms)}</dd></div>
        <div><dt>Latest acknowledgment</dt><dd>{item.last_acknowledged_at === null ? "—" : (
          <time dateTime={item.last_acknowledged_at}>{localTime(item.last_acknowledged_at)}</time>
        )}</dd></div>
      </dl>
    </section>
  );
}

export function DestinationActivity() {
  const [snapshot, setSnapshot] = useState<DestinationActivitySnapshotDto | null>(null);
  const [refreshFailed, setRefreshFailed] = useState(false);
  const status = useVisiblePolling(async (signal) => {
    try {
      const next = await apiClient.getDestinationActivity(signal);
      if (!signal.aborted) {
        setSnapshot(next);
        setRefreshFailed(false);
      }
    } catch (error) {
      if (!signal.aborted) setRefreshFailed(true);
      throw error;
    }
  }, true);

  const refreshMessage = refreshFailed
    ? snapshot ? "Refresh failed. Showing the last available snapshot." : "Delivery activity is unavailable. Retrying automatically."
    : status === "paused" ? "Live updates are paused." : null;

  return (
    <section aria-labelledby="activity-heading" className="destination-section activity-panel">
      <header className="activity-panel-heading">
        <div>
          <h3 id="activity-heading">Delivery activity</h3>
          {snapshot && (
            <p>Acknowledgments from the last {snapshot.window_seconds / 60} minutes</p>
          )}
        </div>
        {snapshot && (
          <p className="activity-sampled">
            Snapshot <time dateTime={snapshot.sampled_at}>{localTime(snapshot.sampled_at)}</time>
          </p>
        )}
      </header>
      <p aria-live="polite" className="activity-refresh" role="status">{refreshMessage}</p>
      {snapshot === null && !refreshMessage ? <p>Loading delivery activity…</p> : null}
      {snapshot?.items.length === 0 && <p className="empty-state">No destinations are configured.</p>}
      {snapshot && snapshot.items.length > 0 && (
        <div className="activity-grid">
          {snapshot.items.map((item) => <DestinationActivityCard item={item} key={item.code} />)}
        </div>
      )}
    </section>
  );
}
