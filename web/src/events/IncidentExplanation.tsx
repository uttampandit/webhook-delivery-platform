import { useEffect, useRef, useState } from "react";
import { apiClient } from "../api/apiClient";
import type { IncidentAttemptLinkDto, IncidentExplanationDto } from "../api/dto";
import { failureLabel } from "./eventFilter";

function operatorCheck(cause: string): string | undefined {
  switch (cause) {
    case "http_503":
      return "Check the service’s availability and whether deliveries are still waiting. A later success for one event doesn’t tell us whether the backlog cleared.";
    case "http_429":
      return "The service is asking the sender to slow down. Compare the sending rate with the service’s limit. Sending more requests while it’s throttling traffic can prolong the delay.";
    case "unconfirmed_lease_expired":
      return "Check the worker logs for a restart or stall. The worker ran out of time to record a result, so the request may already have reached the service.";
    case "unconfirmed_timeout":
      return "Check the service logs for a slow response. The service may have finished the work even though the sender stopped waiting.";
    case "unconfirmed":
      return "Check whether the service recorded the request. The sender has no confirmation either way.";
    case "local_failure":
      return "Start with the sender logs. A local error alone doesn’t establish a service outage.";
  }
}

export function IncidentExplanation({ onAttempt, minutes = 5 }: {
  minutes?: number;
  onAttempt: (attempt: IncidentAttemptLinkDto, trigger: HTMLAnchorElement) => void;
}) {
  const [result, setResult] = useState<IncidentExplanationDto | null>(null);
  const [progress, setProgress] = useState("");
  const pending = progress !== "";
  const [error, setError] = useState(false);
  const request = useRef<AbortController | null>(null);

  useEffect(() => () => request.current?.abort(), []);

  async function explain(): Promise<void> {
    if (request.current !== null) return;
    const controller = new AbortController();
    request.current = controller;
    setProgress("Analyzing incident…");
    const reminder = window.setTimeout(() => setProgress("Still analyzing…"), 10000);
    controller.signal.addEventListener("abort", () => window.clearTimeout(reminder), { once: true });
    setError(false);
    setResult(null);
    try {
      const explanation = await apiClient.explainIncident(controller.signal, minutes);
      if (!controller.signal.aborted) setResult(explanation);
    } catch {
      if (!controller.signal.aborted) setError(true);
    } finally {
      window.clearTimeout(reminder);
      request.current = null;
      if (!controller.signal.aborted) setProgress("");
    }
  }

  const citations = new Map<string, { attempt: IncidentAttemptLinkDto; number: number }>();
  for (const finding of result?.findings ?? []) {
    for (const attempt of finding.evidence) {
      if (!citations.has(attempt.attempt_id)) {
        citations.set(attempt.attempt_id, { attempt, number: citations.size + 1 });
      }
    }
  }
  const citedAttempts = Array.from(citations.values());
  const checks = new Map<string, Set<string>>();
  let uncertain = false;
  for (const { attempt } of citedAttempts) {
    if (attempt.cause.startsWith("unconfirmed")) uncertain = true;
    const check = operatorCheck(attempt.cause);
    if (!check) continue;
    const services = checks.get(check) ?? new Set<string>();
    services.add(attempt.destination);
    checks.set(check, services);
  }
  // Count each event/service once, even when multiple findings cite its retries.
  const problems = new Map<string, typeof citedAttempts[number]>();
  for (const citation of citedAttempts) {
    const a = citation.attempt;
    if (a.cause === "acknowledged") continue;
    const key = JSON.stringify([a.event_id, a.destination]);
    if (a.attempt_no > (problems.get(key)?.attempt.attempt_no ?? 0)) problems.set(key, citation);
  }
  const needsReview = [...problems.values()].filter(({ attempt: problem }) =>
    problem.delivery_status ? problem.delivery_status !== "succeeded" : !citedAttempts.some(({ attempt: reply }) =>
      reply.event_id === problem.event_id && reply.destination === problem.destination &&
      reply.cause === "acknowledged" && reply.attempt_no > problem.attempt_no &&
      Date.parse(reply.finished_at) > Date.parse(problem.finished_at)));

  const hasStatus = problems.size > 0 && [...problems.values()].every(({ attempt }) => attempt.delivery_status);
  const stopped = needsReview.filter(({ attempt }) => attempt.delivery_status === "dead").length;
  const waiting = needsReview.length - stopped;
  const reviewServices = [...new Set(needsReview.map(({ attempt }) => attempt.destination))];
  const takeaway = hasStatus
    ? stopped ? "Automatic retries stopped for some deliveries"
      : waiting ? "Delivery is still in progress" : "All affected deliveries shown here succeeded"
    : needsReview.length
    ? `Check ${reviewServices.join(" and ")} before retrying`
    : problems.size
      ? "All affected deliveries shown here got a later reply"
      : "All cited attempts received successful replies";

  const comparisons: { earlier: typeof citedAttempts[number]; later: typeof citedAttempts[number] }[] = [];
  for (const later of citedAttempts) {
    const sameDelivery = (attempt: IncidentAttemptLinkDto) =>
      later.attempt.event_id === attempt.event_id && later.attempt.destination === attempt.destination;
    if (later.attempt.cause !== "acknowledged" || comparisons.some((pair) => sameDelivery(pair.later.attempt))) continue;
    const earlier = citedAttempts.reduce<typeof later | undefined>((closest, candidate) => {
      const attempt = candidate.attempt;
      if (attempt.cause === "acknowledged" || !sameDelivery(attempt) ||
          attempt.attempt_no >= later.attempt.attempt_no ||
          Date.parse(attempt.finished_at) >= Date.parse(later.attempt.finished_at)) return closest;
      return closest && closest.attempt.attempt_no >= attempt.attempt_no ? closest : candidate;
    }, undefined);
    if (earlier) comparisons.push({ earlier, later });
    if (comparisons.length === 3) break;
  }

  function citationLink(attempt: IncidentAttemptLinkDto, number: number, compact: boolean, review = false) {
    const query = new URLSearchParams({ event: attempt.event_id, attempt: attempt.attempt_id });
    const outcome = attempt.cause === "acknowledged" ? "Acknowledged" : failureLabel(attempt.cause);
    const description = `${attempt.destination} · ${outcome} · attempt ${attempt.attempt_no} · event …${attempt.event_id.slice(-8)}`;
    return (
      <a
        className="incident-citation"
        href={`/?${query}`}
        key={attempt.attempt_id}
        aria-label={review ? `Check delivery status for ${description}` : `Citation ${number}, ${description}`}
        onClick={(event) => {
          if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
          event.preventDefault();
          onAttempt(attempt, event.currentTarget);
        }}
      >
        [{number}]{!compact && ` ${description}`}
      </a>
    );
  }

  return (
    <div className="incident-explanation">
      <button className="incident-explain-button" type="button" disabled={pending} aria-busy={pending} onClick={() => void explain()}>
        <span className="incident-explain-spark" aria-hidden="true">✦</span>
        <span className="incident-label">{progress || "Explain incident"}</span>
      </button>
      <span className="incident-explain-status" role="status">{progress}</span>
      {error && <p role="alert">Could not read incident evidence. Try again.</p>}
      {result && (
        <section aria-labelledby="incident-explanation-title" className="incident-result">
          <h4 id="incident-explanation-title">What happened</h4>
          {result.findings.length === 0 ? (
            <p>No completed attempts in the last {minutes} {minutes === 1 ? "minute" : "minutes"}.</p>
          ) : (
            <>
              <div className="incident-takeaway">
                <strong>{takeaway}</strong>
                {problems.size > 0 && (
                  hasStatus ? (
                    <span>Delivery status at {new Date(result.sampled_at).toLocaleTimeString()} · {problems.size - needsReview.length} succeeded · {waiting} pending or in progress · {stopped} stopped.</span>
                  ) : <span>{problems.size === 1
                    ? needsReview.length ? "No successful reply appears after the latest problem in this sample." : "The service replied successfully on a later attempt."
                    : `Of ${problems.size} affected deliveries cited, ${problems.size - needsReview.length} received a successful reply after the latest problem.`}</span>
                )}
              </div>
              <div className="incident-narrative">
                {hasStatus && <strong>What the sampled attempts show</strong>}
                {result.findings.map((finding) => (
                  <p key={finding.text}>
                    {finding.text}
                    {finding.evidence.slice(0, 2).map((attempt) => {
                      const citation = citations.get(attempt.attempt_id);
                      return citation && citationLink(citation.attempt, citation.number, true);
                    })}
                  </p>
                ))}
              </div>
              {problems.size > 0 && (
                <div className="incident-comparison">
                  <h5>Is any action required?</h5>
                  {hasStatus && problems.size - needsReview.length > comparisons.length && (
                    <p>The delivery records confirm more successes than the paired attempts in this report show. A successful retry can fall outside the five most recent replies sampled per service.</p>
                  )}
                  {needsReview.length === 0 ? (
                    <p>No manual retry is indicated for these deliveries.</p>
                  ) : (
                    <>
                      {hasStatus ? (
                        <p>{waiting > 0 && "Let the worker finish the pending deliveries. "}{stopped > 0 && "Check the stopped deliveries below. Fix the cause and verify receiver records before replaying."}</p>
                      ) : <p>{problems.size === 1 ? "Check the delivery status." : `Check ${needsReview.length} of ${problems.size} affected deliveries.`} A later reply may be outside this sample. Open an attempt to see the current status.</p>}
                      <ul>
                        {needsReview.slice().sort((a, b) => Number(b.attempt.delivery_status === "dead") - Number(a.attempt.delivery_status === "dead")).map(({ attempt, number }) => (
                          <li key={attempt.attempt_id}>{attempt.delivery_status === "dead" && <strong>Stopped · </strong>}{citationLink(attempt, number, false, true)}</li>
                        ))}
                      </ul>
                      {!hasStatus && <p>If a retry is scheduled, let the worker try again. If the delivery is dead, automatic attempts have stopped. Resolve the cause and check for duplicate work before choosing <strong>Replay delivery</strong>.</p>}
                    </>
                  )}
                </div>
              )}
              {checks.size > 0 && (
                <div className="incident-comparison">
                  <h5>What to check next</h5>
                  {Array.from(checks, ([check, services]) => (
                    <p key={check}><strong>{Array.from(services).join(", ")}</strong> — {check}</p>
                  ))}
                  {uncertain && <p>Before replaying, look up the operation ID in the receiver’s records. If it already processed the request, replay could repeat the work unless it filters out duplicates.</p>}
                </div>
              )}
              {comparisons.length > 0 && (
                <div className="incident-comparison">
                  <h5>What changed on a later attempt</h5>
                  <p>Each row follows one event at one service. The time between recorded outcomes does not measure the length of an outage.</p>
                  <ul>
                    {comparisons.map(({ earlier, later }) => (
                      <li key={later.attempt.attempt_id}>
                        <span>{citationLink(earlier.attempt, earlier.number, false)}</span>
                        <span>{((Date.parse(later.attempt.finished_at) - Date.parse(earlier.attempt.finished_at)) / 1000).toLocaleString("en", { maximumFractionDigits: 3 })} s later</span>
                        <span>{citationLink(later.attempt, later.number, false)}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              <details className="incident-evidence">
                <summary>View delivery attempts ({citations.size})</summary>
                <ol aria-label="Attempt evidence">
                  {Array.from(citations.values(), ({ attempt, number }) => (
                    <li key={attempt.attempt_id}>{citationLink(attempt, number, false)}</li>
                  ))}
                </ol>
              </details>
              {result.source !== "ollama" && uncertain &&
                <p className="supporting-copy">{result.uncertainty}</p>}
              <p className="incident-sample">
                {result.source === "ollama" && "Generated locally with Ollama · "}
                {result.source === "rules" && "Rules-based summary · "}
                Delivery activity from the last {minutes} {minutes === 1 ? "minute" : "minutes"}
              </p>
            </>
          )}
        </section>
      )}
    </div>
  );
}
