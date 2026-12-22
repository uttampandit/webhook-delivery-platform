import type {DestinationActivityDto} from "../api/dto";
import {type EventFilter, failureLabel} from "./eventFilter";
import {ActivityHistory, type HistoryView} from "./ActivityHistory";

function duration(milliseconds: number): string {
  if (milliseconds < 1_000) return `${milliseconds} ms`;
  if (milliseconds < 60_000) return `${(milliseconds / 1_000).toFixed(1)} s`;
  if (milliseconds < 3_600_000) return `${Math.floor(milliseconds / 60_000)} min`;
  return `${(milliseconds / 3_600_000).toFixed(1)} h`;
}

export function localTime(value: string): string {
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

export function DestinationActivityCard({
  item, sampledAt, minutes, history, onFilter, recorded,
}: {
  item: DestinationActivityDto;
  history: HistoryView;
  recorded?: boolean;
  sampledAt: string;
  minutes: number;
  onFilter: (filter: EventFilter) => void;
}) {
  function filterButton(kind: Exclude<EventFilter["kind"], "failure" | "lookup">, count: number, label: string) {
    if (!count && recorded) return 0;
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
