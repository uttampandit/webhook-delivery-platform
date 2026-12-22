import { isPage, isReport } from "./ci";
import { formatResponsePayload } from "./jsonPayload";
import type { EventFilter } from "../events/eventFilter";
import { session } from "../auth/memorySession";
import type {
  DestinationActivitySnapshotDto,
  DestinationListDto,
  EventCreateResponseDto,
  EventDetailDto,
  EventListDto,
  IncidentExplanationDto,
  ReplayResponseDto,
} from "./dto";

export const API_REQUEST_TIMEOUT_MS = 10_000;

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number | null,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export class ApiClient {
  getCI(repo: string, cursor: string, signal: AbortSignal) {
    const params = new URLSearchParams({ repo });
    if (cursor) params.set("cursor", cursor);
    return this.getJson(`/v1/ci/attempts?${params}`, isPage, signal);
  }

  getInvestigation(repo: string, id: string, signal: AbortSignal) {
    const params = new URLSearchParams({ repo, id });
    return this.getJson(`/v1/ci/investigation?${params}`, isReport, signal);
  }

  async getDestinations(signal?: AbortSignal): Promise<DestinationListDto> {
    return this.getJson("/v1/destinations", isDestinationList, signal);
  }

  async getDestinationActivity(signal?: AbortSignal, minutes = 5): Promise<DestinationActivitySnapshotDto> {
    return this.getJson(`/v1/destinations/activity${minutes === 5 ? "" : `?minutes=${minutes}`}`, isDestinationActivitySnapshot, signal);
  }

  async explainIncident(signal?: AbortSignal, minutes = 5): Promise<IncidentExplanationDto> {
    return this.requestJson(`/v1/destinations/activity/explanation${minutes === 5 ? "" : `?minutes=${minutes}`}`, isIncidentExplanation, signal, { method: "POST" }, false, 45_000);
  }

  async getEvents(
    limit = 20,
    cursor?: string,
    signal?: AbortSignal,
    filter?: EventFilter,
  ): Promise<EventListDto> {
    const query = new URLSearchParams({ limit: String(limit) });
    if (cursor) query.set("cursor", cursor);
    if (filter?.kind === "lookup") {
      query.set("lookup", filter.id);
    } else if (filter) {
      query.set("destination", filter.destination);
      query.set("filter", filter.kind);
      if (filter.kind === "failure") {
        query.set("cause", filter.cause);
        query.set("sampled_at", filter.sampledAt);
        if (filter.minutes) query.set("minutes", String(filter.minutes));
      }
    }
    return this.getJson(`/v1/events?${query.toString()}`, isEventList, signal);
  }

  async getEventSummaries(ids: string[], signal: AbortSignal): Promise<EventListDto> {
    const query = new URLSearchParams({ ids: ids.join(",") });
    return this.getJson(`/v1/events?${query}`, isEventList, signal);
  }

  async getEvent(eventId: string, signal?: AbortSignal): Promise<EventDetailDto> {
    return this.requestJson(`/v1/events/${encodeURIComponent(eventId)}`, isEventDetail, signal, { method: "GET" }, true);
  }

  async createEvent(
    body: string,
    idempotencyKey: string,
    signal?: AbortSignal,
  ): Promise<EventCreateResponseDto> {
    return this.requestJson(
      "/v1/events",
      isEventCreateResponse,
      signal,
      {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "Idempotency-Key": idempotencyKey,
        },
        body,
      },
    );
  }

  async replayDelivery(
    deliveryId: string,
    idempotencyKey: string,
    expectedCycle: number,
    signal?: AbortSignal,
  ): Promise<ReplayResponseDto> {
    return this.requestJson(
      `/v1/deliveries/${encodeURIComponent(deliveryId)}/replay`,
      isReplayResponse,
      signal,
      {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "Idempotency-Key": idempotencyKey,
          "Replay-Expected-Cycle": String(expectedCycle),
        },
        body: "{}",
      },
    );
  }

  private async getJson<T>(
    path: string,
    validate: (value: unknown) => value is T,
    signal?: AbortSignal,
  ): Promise<T> {
    return this.requestJson(path, validate, signal, { method: "GET" });
  }

  private async requestJson<T>(
    path: string,
    validate: (value: unknown) => value is T,
    signal: AbortSignal | undefined,
    init: RequestInit,
    preservePayload = false,
    timeoutMs = API_REQUEST_TIMEOUT_MS,
  ): Promise<T> {
    const request = session.beginRequest(signal);
    let timedOut = false;
    const deadline = window.setTimeout(() => {
      timedOut = true;
      request.abort();
    }, timeoutMs);
    try {
      const headers = new Headers(init.headers);
      const owner=location.pathname==="/operator";
      if(owner){
        path=`/operator${path}`;
        headers.set("X-CSRF-Token",request.token);
      }else headers.set("Authorization", `Bearer ${request.token}`);
      const response = await fetch(path, {
        ...init,
        headers,
        signal: request.signal,
      });
      if (request.signal.aborted) {
        throw new DOMException("The request was aborted.", "AbortError");
      }
      if (response.status === 401) {
        if(owner)location.replace("/operator");
        session.logout("Your API token was rejected. Enter a valid token to continue.");
        throw new ApiError("Your API token was rejected.", 401);
      }
      if (!response.ok) {
        throw new ApiError("The API could not complete the request.", response.status);
      }

      let result: unknown;
      try {
        if (preservePayload) {
          const source = await response.text();
          const parsed: unknown = JSON.parse(source);
          result = isRecord(parsed) && "payload" in parsed
            ? { ...parsed, payloadText: formatResponsePayload(source) }
            : parsed;
        } else {
          result = await response.json();
        }
      } catch {
        if (request.signal.aborted) {
          throw new DOMException("The request was aborted.", "AbortError");
        }
        throw new ApiError("The API returned an invalid response.", response.status);
      }
      if (request.signal.aborted) {
        throw new DOMException("The request was aborted.", "AbortError");
      }
      if (!validate(result)) {
        throw new ApiError("The API returned an invalid response.", response.status);
      }
      return result;
    } catch (error) {
      // Caller/session cancellation remains an abort. A deadline is uncertain
      // network failure so write actions retain their original body and key.
      if (timedOut) throw new ApiError("The API request timed out. Try again.", null);
      if (error instanceof ApiError) throw error;
      if (request.signal.aborted || isAbortError(error)) throw error;
      throw new ApiError("The API is unavailable. Check the local server and try again.", null);
    } finally {
      window.clearTimeout(deadline);
      request.release();
    }
  }
}

function isEventCreateResponse(value: unknown): value is EventCreateResponseDto {
  return (
    isRecord(value) &&
    typeof value.event_id === "string" &&
    typeof value.deduplicated === "boolean" &&
    typeof value.created_at === "string" &&
    Array.isArray(value.delivery_ids) &&
    value.delivery_ids.every((id) => typeof id === "string")
  );
}

function isReplayResponse(value: unknown): value is ReplayResponseDto {
  return (
    isRecord(value) &&
    typeof value.replay_id === "string" &&
    typeof value.delivery_id === "string" &&
    typeof value.cycle_no === "number" &&
    typeof value.deduplicated === "boolean"
  );
}

function isCount(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function isTimestamp(value: unknown): value is string {
  return typeof value === "string" && Number.isFinite(Date.parse(value));
}

function isIncidentExplanation(value: unknown): value is IncidentExplanationDto {
  return isRecord(value)
    && (value.source === "rules" || value.source === "openai" || value.source === "ollama")
    && isTimestamp(value.sampled_at)
    && isCount(value.sample_size)
    && typeof value.uncertainty === "string"
    && Array.isArray(value.findings)
    && value.findings.every((finding: unknown) => isRecord(finding)
      && typeof finding.text === "string"
      && Array.isArray(finding.evidence)
      && finding.evidence.every((attempt: unknown) => isRecord(attempt)
        && (attempt.delivery_status === undefined || typeof attempt.delivery_status === "string")
        && typeof attempt.event_id === "string"
        && typeof attempt.attempt_id === "string"
        && typeof attempt.destination === "string"
        && isCount(attempt.attempt_no)
        && typeof attempt.cause === "string"
        && isTimestamp(attempt.finished_at)));
}

function isDestinationActivitySnapshot(value: unknown): value is DestinationActivitySnapshotDto {
  return isRecord(value) && isTimestamp(value.sampled_at) &&
    isCount(value.window_seconds) && value.window_seconds > 0 && Array.isArray(value.items) &&
    value.items.every((item: unknown) => isRecord(item) && typeof item.code === "string" &&
      Array.isArray(item.history) && item.history.length === 12 &&
      item.history.every((bin: unknown) => isRecord(bin) && isCount(bin.acknowledged) && isCount(bin.failed_attempts)) &&
      item.history.reduce((total, bin) => total + bin.acknowledged, 0) === item.acknowledged &&
      isCount(item.stopped) && isCount(item.permanent_http) && isCount(item.local_configuration) &&
      isCount(item.backlog) && isCount(item.exhausted) &&
      item.stopped >= item.permanent_http + item.local_configuration + item.exhausted && isCount(item.acknowledged) &&
      Array.isArray(item.failures) && item.failures.every((failure: unknown) =>
        isRecord(failure) && typeof failure.cause === "string" &&
        isCount(failure.count) && failure.count > 0 && isTimestamp(failure.last_at)) &&
      (item.backlog === 0 ? item.oldest_backlog_ms === null : isCount(item.oldest_backlog_ms)) &&
      (item.acknowledged === 0
        ? item.ack_latency_p95_ms === null && item.last_acknowledged_at === null
        : isCount(item.ack_latency_p95_ms) && isTimestamp(item.last_acknowledged_at)));
}

function isDestinationList(value: unknown): value is DestinationListDto {
  if (typeof value !== "object" || value === null || !("items" in value)) return false;
  return (
    Array.isArray(value.items) &&
    value.items.every(
      (item) =>
        typeof item === "object" &&
        item !== null &&
        "id" in item &&
        typeof item.id === "string" &&
        "code" in item &&
        typeof item.code === "string",
    )
  );
}

function isEventList(value: unknown): value is EventListDto {
  return (
    isRecord(value) &&
    Array.isArray(value.items) &&
    value.items.every(isEventListItem) &&
    (value.next_cursor === null || typeof value.next_cursor === "string")
  );
}

function isEventListItem(value: unknown): boolean {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    typeof value.type === "string" &&
    typeof value.created_at === "string" &&
    Array.isArray(value.deliveries) &&
    value.deliveries.every(isDeliveryListItem)
  );
}

function isDeliveryListItem(value: unknown): boolean {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    typeof value.destination_code === "string" &&
    typeof value.status === "string" &&
    typeof value.has_unconfirmed_attempts === "boolean"
  );
}

function isEventDetail(value: unknown): value is EventDetailDto {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    typeof value.type === "string" &&
    typeof value.created_at === "string" &&
    "payload" in value &&
    Array.isArray(value.deliveries) &&
    value.deliveries.every(isDeliveryDetail)
  );
}

function isReceiverEvidence(value: unknown): boolean {
  return value == null || (isRecord(value) && isCount(value.requests) && value.requests > 0 &&
    isCount(value.effects) && isCount(value.duplicates_suppressed) && isCount(value.rejected) &&
    typeof value.dedupe_enabled === "boolean");
}

function isDeliveryDetail(value: unknown): boolean {
  return (
    isRecord(value) &&
    isDeliveryListItem(value) &&
    isReceiverEvidence(value.receiver_evidence) &&
    typeof value.operation_id === "string" &&
    typeof value.cycle_no === "number" &&
    typeof value.cycle_attempt_count === "number" &&
    typeof value.lifetime_attempt_count === "number" &&
    typeof value.max_attempts === "number" &&
    isNullableString(value.next_attempt_at) &&
    isNullableString(value.lease_until) &&
    isNullableString(value.confirmed_at) &&
    isNullableString(value.terminal_reason) &&
    Array.isArray(value.attempts) &&
    value.attempts.every(isAttempt) &&
    Array.isArray(value.replays) &&
    value.replays.every(isReplay)
  );
}

function isAttempt(value: unknown): boolean {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    typeof value.attempt_no === "number" &&
    typeof value.cycle_no === "number" &&
    typeof value.cycle_attempt_no === "number" &&
    typeof value.outcome === "string" &&
    typeof value.started_at === "string" &&
    isNullableString(value.finished_at) &&
    isNullableNumber(value.http_status) &&
    isNullableString(value.error_code) &&
    isNullableNumber(value.duration_ms) &&
    isNullableNumber(value.retry_delay_ms)
  );
}

function isReplay(value: unknown): boolean {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    typeof value.from_cycle === "number" &&
    typeof value.to_cycle === "number" &&
    typeof value.actor === "string" &&
    typeof value.created_at === "string"
  );
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isNullableString(value: unknown): value is string | null {
  return value === null || typeof value === "string";
}

function isNullableNumber(value: unknown): value is number | null {
  return value === null || typeof value === "number";
}

function isAbortError(error: unknown): boolean {
  return error instanceof DOMException && error.name === "AbortError";
}

export const apiClient = new ApiClient();
