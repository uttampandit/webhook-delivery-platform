import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ApiError, apiClient } from "../api/apiClient";
import type {
  AttemptDto,
  DestinationDto,
  EventDeliveryDetailDto,
  EventDetailDto,
  EventListDto,
  EventListItemDto,
  ReplayDto,
} from "../api/dto";
import { useVisiblePolling } from "../api/useVisiblePolling";
import { type EventFilter, filterLabel } from "./eventFilter";
import { ReceiverEvidence } from "./ReceiverEvidence";
import { CreateEvent } from "./CreateEvent";
import { type PendingReplays, ReplayAction } from "./ReplayAction";

const PAGE_SIZE = 20;

export type AttemptSelection = { eventId: string; attemptId: string; trigger?: HTMLAnchorElement };

export function EventBrowser({
  destinations = [], filter = null, focusOnMount = false, onClearFilter, onLookup, replayCache, initialAttempt,
}: {
  destinations?: DestinationDto[];
  filter?: EventFilter | null;
  focusOnMount?: boolean;
  onClearFilter?: () => void;
  onLookup?: (id: string) => void;
  replayCache?: PendingReplays;
  initialAttempt?: AttemptSelection;
}) {
  const [invalidID, setInvalidID] = useState(false);
  const [selectedEventId, setSelectedEventId] = useState<string | null>(initialAttempt?.eventId ?? null);
  const [selectedAttemptId, setSelectedAttemptId] = useState(initialAttempt?.attemptId);

  const [filteredCursor, setFilteredCursor] = useState<string | undefined>();
  const listHeading = useRef<HTMLHeadingElement>(null);
  const [pendingReplays] = useState<PendingReplays>(() => replayCache ?? new Map());
  const returnFocus = useRef<HTMLButtonElement | HTMLAnchorElement | null>(initialAttempt?.trigger ?? null);

  useLayoutEffect(() => {
    if (selectedEventId !== null || returnFocus.current === null) return;
    const trigger = returnFocus.current;
    returnFocus.current = null;
    if (trigger.isConnected && !trigger.matches(":disabled")) trigger.focus();
    else listHeading.current?.focus();
  }, [selectedEventId]);

  useLayoutEffect(() => {
    if (focusOnMount) listHeading.current?.focus();
  }, [focusOnMount]);

  function selectFilteredPage(cursor?: string): void {
    setFilteredCursor(cursor);
    listHeading.current?.focus();
  }

  function selectEvent(eventId: string, trigger: HTMLButtonElement): void {
    returnFocus.current = trigger;
    setSelectedAttemptId(undefined);
    setSelectedEventId(eventId);
  }

  return (
    <section aria-labelledby="events-heading" className="events-panel">
      <div className="events-heading-row">
        <div>
          <p className="eyebrow">Delivery history</p>
          <h2 id="events-heading" ref={listHeading} tabIndex={-1}>Events</h2>
        </div>
      </div>
      {onLookup && selectedEventId === null && (
        <form className="event-search" aria-label="Search event history" onSubmit={(event) => {
          event.preventDefault();
          const id = String(new FormData(event.currentTarget).get("lookup")).trim().toLowerCase();
          if (!/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id)) {
            setInvalidID(true);
            return;
          }
          onLookup(id);
        }}>
          <label htmlFor="event-lookup">Find by event or operation ID</label>
          <div className="lookup-fields">
            <input id="event-lookup" name="lookup" type="search" placeholder="Paste a full UUID"
              autoComplete="off" spellCheck={false} maxLength={128} aria-invalid={invalidID}
              defaultValue={filter?.kind === "lookup" ? filter.id : ""}
              onChange={() => setInvalidID(false)} />
            <button className="secondary-button" type="submit">Search</button>
          </div>
          {invalidID && <p className="event-error" role="alert">Enter a full event or operation UUID, including the hyphens.</p>}
        </form>
      )}
      {filter && (
        <div className="event-filter">
          <div className="filter-description">
            <strong>{filterLabel(filter)}</strong>
            {filter.kind === "failure" && (
              <p className="supporting-copy">{filter.minutes === 1 ? "1 minute" : `${filter.minutes ?? 5} minutes`} ending <time dateTime={filter.sampledAt}>{formatTime(filter.sampledAt)}</time></p>
            )}
          </div>
          <button className="secondary-button" onClick={onClearFilter} type="button">Clear filter</button>
        </div>
      )}
      <div hidden={selectedEventId !== null}>
        <EventListView
          key={filteredCursor ?? "first"}
          filter={filter}
          filteredCursor={filteredCursor}
          onFilteredPage={selectFilteredPage}
          destinations={destinations}
          onSelect={selectEvent}
          active={selectedEventId === null}
        />
      </div>
      {selectedEventId !== null ? (
        <EventDetailView
          eventId={selectedEventId}
          attemptId={selectedAttemptId}
          pendingReplays={pendingReplays}
          onBack={() => setSelectedEventId(null)}
        />
      ) : null}
    </section>
  );
}

function EventListView({
  onSelect,
  active,
  destinations,
  filter,
  filteredCursor,
  onFilteredPage,
}: {
  filter: EventFilter | null;
  filteredCursor?: string;
  onFilteredPage: (cursor?: string) => void;
  onSelect: (eventId: string, trigger: HTMLButtonElement) => void;
  active: boolean;
  destinations: DestinationDto[];
}) {
  const [events, setEvents] = useState<EventListItemDto[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [newEventsAvailable, setNewEventsAvailable] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [olderRefreshFailed, setOlderRefreshFailed] = useState(false);
  const eventsRef = useRef(events);
  const hasFirstPage = useRef(false);
  const latestPage = useRef<EventListDto | null>(null);
  const requestLocked = useRef(false);
  const manualRequest = useRef<AbortController | null>(null);

  useEffect(
    () => () => {
      const controller = manualRequest.current;
      manualRequest.current = null;
      controller?.abort();
    },
    [],
  );

  function updateEvents(value: EventListItemDto[]): void {
    eventsRef.current = value;
    setEvents(value);
  }

  function mergeUpdatedEvents(items: EventListItemDto[]): void {
    const updated = new Map(items.map((event) => [event.id, event]));
    updateEvents(eventsRef.current.map((event) => updated.get(event.id) ?? event));
  }

  function acceptLatestPage(page: EventListDto): void {
    latestPage.current = page;
    setLoading(false);
    setErrorMessage("");
    if (!hasFirstPage.current) {
      hasFirstPage.current = true;
      setNextCursor(page.next_cursor);
      updateEvents(page.items);
      return;
    }

    const visibleIds = new Set(eventsRef.current.map((event) => event.id));
    if (page.items.some((event) => !visibleIds.has(event.id))) {
      setNewEventsAvailable(true);
    }
    mergeUpdatedEvents(page.items);
  }

  const pollingStatus = useVisiblePolling(
    async (signal) => {
      if (requestLocked.current) return;
      requestLocked.current = true;
      try {
        const page = filter
          ? await apiClient.getEvents(PAGE_SIZE, filteredCursor, signal, filter)
          : await apiClient.getEvents(PAGE_SIZE, undefined, signal);
        if (signal.aborted) return;
        if (filter) {
          updateEvents(page.items);
          setNextCursor(page.next_cursor);
          setLoading(false);
          setErrorMessage("");
          return;
        }
        acceptLatestPage(page);
        const older = await refreshDisplayedEvents(page.items, eventsRef.current, signal);
        if (signal.aborted) return;
        if (older.items.length > 0) mergeUpdatedEvents(older.items);
        setOlderRefreshFailed(eventsRef.current.some((event) => older.failedIds.has(event.id)));
      } catch (error) {
        if (signal.aborted) return;
        setLoading(false);
        setErrorMessage(friendlyError(error));
        throw error;
      } finally {
        requestLocked.current = false;
      }
    },
    active,
  );

  async function loadOlder(): Promise<void> {
    if (nextCursor === null || loadingOlder || requestLocked.current) return;
    if (filter) {
      onFilteredPage(nextCursor);
      return;
    }
    requestLocked.current = true;
    setLoadingOlder(true);
    setErrorMessage("");
    const controller = new AbortController();
    manualRequest.current = controller;
    try {
      const page = await apiClient.getEvents(PAGE_SIZE, nextCursor, controller.signal);
      if (controller.signal.aborted || manualRequest.current !== controller) return;
      const currentIds = new Set(eventsRef.current.map((event) => event.id));
      const appended = page.items.filter((event) => !currentIds.has(event.id));
      updateEvents([...eventsRef.current, ...appended]);
      setNextCursor(page.next_cursor);
    } catch (error) {
      if (!controller.signal.aborted) setErrorMessage(friendlyError(error));
    } finally {
      if (manualRequest.current === controller) {
        requestLocked.current = false;
        manualRequest.current = null;
        setLoadingOlder(false);
      }
    }
  }

  function cancelOlderRequest(): void {
    const controller = manualRequest.current;
    if (controller === null) return;
    manualRequest.current = null;
    controller.abort();
    requestLocked.current = false;
    setLoadingOlder(false);
  }

  function openEvent(eventId: string, trigger: HTMLButtonElement): void {
    cancelOlderRequest();
    onSelect(eventId, trigger);
  }

  function showLatestPage(): void {
    const page = latestPage.current;
    if (page === null) return;
    cancelOlderRequest();
    hasFirstPage.current = true;
    updateEvents(page.items);
    setNextCursor(page.next_cursor);
    setNewEventsAvailable(false);
    setOlderRefreshFailed(false);
    setErrorMessage("");
  }

  const liveStatus = pollingStatus === "disconnected"
    ? "Live updates are interrupted. The dashboard will retry while this page is visible."
    : olderRefreshFailed
      ? "Some older delivery statuses could not be refreshed. Showing their last known status."
      : "";

  return (
    <div className="event-list-view">
      {!filter && <CreateEvent destinations={destinations} onOpenEvent={openEvent} />}
      <p aria-live="polite" className="event-live-status" role="status">
        {loading ? "Loading events…" : liveStatus}
      </p>
      {errorMessage ? (
        <p className="event-error" role="alert">
          {events.length > 0
            ? `Could not refresh events. Showing the last successful results. ${errorMessage}`
            : errorMessage}
        </p>
      ) : null}
      {newEventsAvailable ? (
        <div className="new-events-notice">
          <p>New events are available. The current page order is unchanged.</p>
          <button className="secondary-button" onClick={showLatestPage} type="button">
            Show new events
          </button>
        </div>
      ) : null}
      {!loading && events.length === 0 && !errorMessage ? (
        <p className="empty-state">{filter?.kind === "lookup" ? "No event or operation matches this ID." : filter ? "No events match this filter." : "No events have been accepted yet."}</p>
      ) : null}
      {events.length > 0 ? (
        <ol aria-label="Events, newest first" className="event-list">
          {events.map((event) => (
            <li className="event-card" key={event.id}>
              <button
                className="event-select"
                onClick={(click) => openEvent(event.id, click.currentTarget)}
                type="button"
              >
                <span className="event-type">{event.type}</span>
                {filter?.kind === "lookup" && (
                  <strong>{event.id === filter.id ? "Event ID match" :
                    `${event.deliveries.find((delivery) => delivery.id === filter.id)?.destination_code} operation`}</strong>
                )}
                <time dateTime={event.created_at}>{formatTime(event.created_at)}</time>
                <code>…{shortId(event.id)}</code>
              </button>
              <ul aria-label="Independent destination statuses" className="delivery-pills">
                {event.deliveries.map((delivery) => (
                  <li className="delivery-pill" key={delivery.id}>
                    <span>{delivery.destination_code}: {deliveryStatusLabel(delivery.status)}</span>
                    {delivery.has_unconfirmed_attempts ? (
                      <span className="uncertainty-badge">Earlier effect uncertain</span>
                    ) : null}
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ol>
      ) : null}
      {filteredCursor && (
        <button className="secondary-button load-older-button" onClick={() => onFilteredPage()} type="button">
          Back to latest results
        </button>
      )}
      {nextCursor !== null ? (
        <button
          className="secondary-button load-older-button"
          disabled={loadingOlder || pollingStatus === "polling"}
          onClick={() => void loadOlder()}
          type="button"
        >
          {loadingOlder ? "Loading older events…" : "Load older events"}
        </button>
      ) : null}
    </div>
  );
}

// Read compact summaries in bounded batches. Preserve the last known status
// and mark it stale if the request fails or an expected ID is absent.
async function refreshDisplayedEvents(
  newest: EventListItemDto[],
  displayed: EventListItemDto[],
  signal: AbortSignal,
): Promise<{ items: EventListItemDto[]; failedIds: Set<string> }> {
  const items: EventListItemDto[] = [];
  const failedIds = new Set<string>();
  const newestIds = new Set(newest.map((event) => event.id));
  const missing = displayed.filter((event) => !newestIds.has(event.id)).map((event) => event.id);
  const batchSize = 100;
  for (let start = 0; start < missing.length && !signal.aborted; start += batchSize) {
    const ids = missing.slice(start, start + batchSize);
    const outstanding = new Set(ids);
    try {
      const page = await apiClient.getEventSummaries(ids, signal);
      for (const item of page.items) {
        if (outstanding.delete(item.id)) items.push(item);
      }
    } catch {
      // Keep successful batches usable when a later request fails.
    }
    for (const id of outstanding) failedIds.add(id);
  }
  return { items, failedIds };
}

function EventDetailView({
  eventId,
  attemptId,
  onBack,
  pendingReplays,
}: {
  eventId: string;
  attemptId?: string;
  onBack: () => void;
  pendingReplays: PendingReplays;
}) {
  const [event, setEvent] = useState<EventDetailDto | null>(null);
  const [loading, setLoading] = useState(true);
  const [errorMessage, setErrorMessage] = useState("");
  const [refreshAfterConflict, setRefreshAfterConflict] = useState(false);
  const conflictRefresh = useRef<AbortController | null>(null);
  const detailRegion = useRef<HTMLElement>(null);
  const focusedAttempt = useRef(false);

  useLayoutEffect(() => {
    if (!event || !attemptId || focusedAttempt.current) return;
    const row = document.getElementById(`attempt-${attemptId}`);
    if (row && detailRegion.current?.contains(row)) {
      focusedAttempt.current = true;
      row.focus();
    }
  }, [event, attemptId]);

  useLayoutEffect(() => {
    detailRegion.current?.focus();
  }, []);

  useEffect(
    () => () => {
      const controller = conflictRefresh.current;
      conflictRefresh.current = null;
      controller?.abort();
    },
    [],
  );

  useEffect(() => {
    if (!refreshAfterConflict) return;
    const controller = new AbortController();
    conflictRefresh.current = controller;
    setErrorMessage("");
    void apiClient
      .getEvent(eventId, controller.signal)
      .then((result) => {
        if (controller.signal.aborted) return;
        setEvent(result);
        setLoading(false);
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setErrorMessage(friendlyError(error));
      })
      .finally(() => {
        if (conflictRefresh.current !== controller) return;
        conflictRefresh.current = null;
        setRefreshAfterConflict(false);
      });
    return () => controller.abort();
  }, [eventId, refreshAfterConflict]);

  function refreshCurrentStatus(): void {
    if (!refreshAfterConflict) setRefreshAfterConflict(true);
  }

  const pollingStatus = useVisiblePolling(
    async (signal) => {
      try {
        const result = await apiClient.getEvent(eventId, signal);
        setEvent(result);
        setLoading(false);
        setErrorMessage("");
      } catch (error) {
        if (signal.aborted) return;
        setLoading(false);
        setErrorMessage(friendlyError(error));
        throw error;
      }
    },
    !refreshAfterConflict,
  );

  return (
    <section aria-label="Event details" className="event-detail-view" ref={detailRegion} tabIndex={-1}>
      <button className="back-button" onClick={onBack} type="button">
        ← Back to events
      </button>
      <p aria-live="polite" className="event-live-status" role="status">
        {loading ? "Loading event details…" : null}
        {refreshAfterConflict ? "Delivery state changed; refreshing current status…" : null}
        {!loading && pollingStatus === "disconnected"
          ? "Connection interrupted. Showing the last successful detail while retrying."
          : null}
      </p>
      {errorMessage ? (
        <p className="event-error" role="alert">
          {event
            ? `Could not refresh event details. Showing the last successful response. ${errorMessage}`
            : errorMessage}
        </p>
      ) : null}
      {!loading && event === null && !errorMessage ? (
        <p className="empty-state">This event is unavailable.</p>
      ) : null}
      {event ? <EventDetail event={event} onReplayConflict={refreshCurrentStatus} pendingReplays={pendingReplays} /> : null}
    </section>
  );
}

function EventDetail({
  event,
  onReplayConflict,
  pendingReplays,
}: {
  event: EventDetailDto;
  onReplayConflict: () => void;
  pendingReplays: PendingReplays;
}) {
  const formattedPayload = event.payloadText ?? JSON.stringify(event.payload, null, 2) ?? "null";
  return (
    <article className="event-detail">
      <header className="detail-header">
        <div>
          <p className="eyebrow">Event detail</p>
          <h3>{event.type}</h3>
        </div>
        <time dateTime={event.created_at}>{formatTime(event.created_at)}</time>
      </header>
      <p className="event-id-line">Event ID <code>{event.id}</code></p>
      <aside className="uncertainty-note" aria-label="Delivery uncertainty notice">
        A receiver may apply an operation before a response is lost. Repeated requests
        can happen. This sender does not guarantee exactly-once effects. An HTTP
        failure also cannot prove that the receiver had no effect.
      </aside>
      <section aria-labelledby="payload-heading" className="payload-section">
        <h4 id="payload-heading">Payload</h4>
        <pre className="payload-code"><code>{formattedPayload}</code></pre>
      </section>
      <section aria-labelledby="deliveries-heading" className="deliveries-section">
        <h4 id="deliveries-heading">Destination delivery history</h4>
        {event.deliveries.length === 0 ? (
          <p className="empty-state">This event has no destination deliveries.</p>
        ) : (
          <div className="delivery-details">
            {event.deliveries.map((delivery) => (
              <DeliveryHistory
                delivery={delivery}
                key={delivery.id}
                onReplayConflict={onReplayConflict}
                pendingReplays={pendingReplays}
              />
            ))}
          </div>
        )}
      </section>
    </article>
  );
}

function DeliveryHistory({
  delivery,
  onReplayConflict,
  pendingReplays,
}: {
  delivery: EventDeliveryDetailDto;
  onReplayConflict: () => void;
  pendingReplays: PendingReplays;
}) {
  const timeline = buildTimeline(delivery.attempts, delivery.replays);
  return (
    <section aria-labelledby={`delivery-${delivery.id}`} className="delivery-detail-card">
      <header className="delivery-detail-heading">
        <div>
          <h5 id={`delivery-${delivery.id}`}>{delivery.destination_code}</h5>
          <p className="delivery-status-line">
            <span className={`status-badge status-${classSlug(delivery.status)}`}>
              {deliveryStatusLabel(delivery.status)}
            </span>
            {delivery.has_unconfirmed_attempts ? (
              <span className="uncertainty-badge">
                Has unconfirmed attempts — effect may have occurred
              </span>
            ) : null}
          </p>
        </div>
        {delivery.terminal_reason ? (
          <p className="terminal-reason">Terminal reason: <code>{delivery.terminal_reason}</code></p>
        ) : null}
      </header>
      <ReceiverEvidence evidence={delivery.receiver_evidence} destination={delivery.destination_code} />
      <ReplayAction delivery={delivery} onConflict={onReplayConflict} pendingReplays={pendingReplays} />
      <dl className="delivery-facts">
        <div><dt>Operation ID</dt><dd><code>{delivery.operation_id}</code></dd></div>
        <div><dt>Cycle</dt><dd>{delivery.cycle_no} · {delivery.cycle_attempt_count} attempts this cycle</dd></div>
        <div><dt>Lifetime attempts</dt><dd>{delivery.lifetime_attempt_count} · max {delivery.max_attempts} per cycle</dd></div>
        {delivery.next_attempt_at ? (
          <div><dt>Next attempt due</dt><dd><time dateTime={delivery.next_attempt_at}>{formatTime(delivery.next_attempt_at)}</time></dd></div>
        ) : null}
        {delivery.lease_until ? (
          <div><dt>Active lease until</dt><dd><time dateTime={delivery.lease_until}>{formatTime(delivery.lease_until)}</time></dd></div>
        ) : null}
        {delivery.confirmed_at ? (
          <div><dt>Confirmed at</dt><dd><time dateTime={delivery.confirmed_at}>{formatTime(delivery.confirmed_at)}</time></dd></div>
        ) : null}
      </dl>
      <h6 className="timeline-heading">Attempt and replay timeline</h6>
      {timeline.length === 0 ? (
        <p className="empty-state">No attempts or replay records yet.</p>
      ) : (
        <ol aria-label={`${delivery.destination_code} attempt and replay timeline`} className="timeline">
          {timeline.map((entry) => (
            <li
              className={`timeline-entry timeline-${entry.kind}`}
              id={entry.kind === "attempt" ? entry.key : undefined}
              key={entry.key}
              tabIndex={entry.kind === "attempt" ? -1 : undefined}
            >
              <time dateTime={entry.at}>{formatTime(entry.at)}</time>
              {entry.kind === "attempt" ? (
                <AttemptSummary attempt={entry.value} />
              ) : (
                <ReplaySummary replay={entry.value} />
              )}
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

function AttemptSummary({ attempt }: { attempt: AttemptDto }) {
  return (
    <div className="timeline-copy">
      <strong>Attempt {attempt.attempt_no} · cycle {attempt.cycle_no}, try {attempt.cycle_attempt_no}</strong>
      <span>{attemptOutcomeLabel(attempt.outcome)}</span>
      <span>
        {attempt.finished_at ? `Finished ${formatTime(attempt.finished_at)}` : "Still running"}
        {attempt.http_status !== null ? ` · HTTP ${attempt.http_status}` : ""}
      </span>
      {attempt.error_code ? <span>Redacted error code: <code>{attempt.error_code}</code></span> : null}
      {attempt.duration_ms !== null ? <span>Duration: {attempt.duration_ms} ms</span> : null}
      {attempt.retry_delay_ms !== null ? <span>Scheduled retry delay: {attempt.retry_delay_ms} ms</span> : null}
    </div>
  );
}

function ReplaySummary({ replay }: { replay: ReplayDto }) {
  return (
    <div className="timeline-copy">
      <strong>Replay opened cycle {replay.to_cycle}</strong>
      <span>From cycle {replay.from_cycle} · actor {replay.actor}</span>
    </div>
  );
}

type TimelineEntry =
  | { kind: "attempt"; key: string; at: string; value: AttemptDto }
  | { kind: "replay"; key: string; at: string; value: ReplayDto };

function buildTimeline(attempts: AttemptDto[], replays: ReplayDto[]): TimelineEntry[] {
  return [
    ...attempts.map((attempt) => ({
      kind: "attempt" as const,
      key: `attempt-${attempt.id}`,
      at: attempt.started_at,
      value: attempt,
    })),
    ...replays.map((replay) => ({
      kind: "replay" as const,
      key: `replay-${replay.id}`,
      at: replay.created_at,
      value: replay,
    })),
  ].sort((left, right) => {
    const delta = Date.parse(left.at) - Date.parse(right.at) ||
      fractionalSecond(left.at) - fractionalSecond(right.at);
    if (delta !== 0) return delta;
    // At equal timestamps, finish ordering the old cycle before opening the new one.
    const leftCycle = left.kind === "attempt" ? left.value.cycle_no : left.value.to_cycle;
    const rightCycle = right.kind === "attempt" ? right.value.cycle_no : right.value.to_cycle;
    if (leftCycle !== rightCycle) return leftCycle - rightCycle;
    if (left.kind !== right.kind) return left.kind === "replay" ? -1 : 1;
    if (left.kind === "attempt" && right.kind === "attempt") {
      return left.value.attempt_no - right.value.attempt_no;
    }
    return left.key.localeCompare(right.key);
  });
}

// Date.parse truncates the fractional part to milliseconds.
function fractionalSecond(timestamp: string): number {
  const digits = /\.(\d+)(?:Z|[+-]\d{2}:\d{2})$/.exec(timestamp)?.[1];
  return digits === undefined ? 0 : Number(`0.${digits}`);
}

function deliveryStatusLabel(status: string): string {
  switch (status) {
    case "pending": return "Pending";
    case "in_flight": return "In progress";
    case "succeeded": return "Acknowledged";
    case "dead": return "Dead";
    default: return humanize(status);
  }
}

function attemptOutcomeLabel(outcome: string): string {
  switch (outcome) {
    case "running": return "Running — confirmation is pending";
    case "acknowledged": return "Acknowledged — receiver returned 2xx";
    case "http_failure": return "HTTP failure — receiver effect is unknown";
    case "unconfirmed": return "Unconfirmed — receiver effect may have occurred";
    case "local_failure": return "Local failure before confirmed delivery";
    default: return humanize(outcome);
  }
}

function friendlyError(error: unknown): string {
  if (error instanceof ApiError && error.status === 404) {
    return "The requested event is unavailable.";
  }
  if (error instanceof ApiError && error.status !== null) {
    return "The API could not load this information. Try again shortly.";
  }
  return "The API is unavailable. Check the local server and try again.";
}

function humanize(value: string): string {
  return value.replaceAll("_", " ");
}

function classSlug(value: string): string {
  return value.replace(/[^a-z0-9-]/gi, "-").toLowerCase();
}

function shortId(value: string): string {
  return value.slice(0, 8);
}

function formatTime(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? value : date.toLocaleString();
}
