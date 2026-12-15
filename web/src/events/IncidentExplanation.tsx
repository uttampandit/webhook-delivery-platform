import { useEffect, useRef, useState } from "react";
import { apiClient } from "../api/apiClient";
import type { IncidentAttemptLinkDto, IncidentExplanationDto } from "../api/dto";
import { failureLabel } from "./eventFilter";

export function IncidentExplanation({ onAttempt }: {
  onAttempt: (attempt: IncidentAttemptLinkDto, trigger: HTMLAnchorElement) => void;
}) {
  const [result, setResult] = useState<IncidentExplanationDto | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState(false);
  const request = useRef<AbortController | null>(null);

  useEffect(() => () => request.current?.abort(), []);

  async function explain(): Promise<void> {
    if (request.current !== null) return;
    const controller = new AbortController();
    request.current = controller;
    setPending(true);
    setError(false);
    setResult(null);
    try {
      const explanation = await apiClient.explainIncident(controller.signal);
      if (!controller.signal.aborted) setResult(explanation);
    } catch {
      if (!controller.signal.aborted) setError(true);
    } finally {
      request.current = null;
      if (!controller.signal.aborted) setPending(false);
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

  function citationLink(attempt: IncidentAttemptLinkDto, number: number, compact: boolean) {
    const query = new URLSearchParams({ event: attempt.event_id, attempt: attempt.attempt_id });
    const outcome = attempt.cause === "acknowledged" ? "Acknowledged" : failureLabel(attempt.cause);
    const description = `${attempt.destination} · ${outcome} · attempt ${attempt.attempt_no} · event …${attempt.event_id.slice(-8)}`;
    return (
      <a
        className="incident-citation"
        href={`/?${query}`}
        key={attempt.attempt_id}
        aria-label={`Citation ${number}, ${description}`}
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
        {pending ? "Writing explanation…" : "Explain incident"}
      </button>
      <span className="incident-explain-status" role="status">{pending ? "Writing explanation…" : ""}</span>
      {error && <p role="alert">Could not read incident evidence. Try again.</p>}
      {result && (
        <section aria-labelledby="incident-explanation-title" className="incident-result">
          <h4 id="incident-explanation-title">What happened</h4>
          {result.findings.length === 0 ? (
            <p>No completed attempts in the last five minutes.</p>
          ) : (
            <>
              <p className="incident-narrative">
                {result.findings.map((finding, index) => (
                  <span key={finding.text}>
                    {index > 0 && " "}{finding.text}
                    {finding.evidence.slice(0, 2).map((attempt) => {
                      const citation = citations.get(attempt.attempt_id);
                      return citation && citationLink(citation.attempt, citation.number, true);
                    })}
                  </span>
                ))}
              </p>
              <details className="incident-evidence">
                <summary>View delivery attempts ({citations.size})</summary>
                <ol aria-label="Attempt evidence">
                  {Array.from(citations.values(), ({ attempt, number }) => (
                    <li key={attempt.attempt_id}>{citationLink(attempt, number, false)}</li>
                  ))}
                </ol>
              </details>
              {result.source !== "ollama" && Array.from(citations.values()).some(({ attempt }) => attempt.cause.startsWith("unconfirmed")) &&
                <p className="supporting-copy">{result.uncertainty}</p>}
              <p className="incident-sample">
                {result.source === "ollama" && "Generated locally with Ollama · "}
                {result.source === "rules" && "Rules-based summary · "}
                Delivery activity from the last five minutes
              </p>
            </>
          )}
        </section>
      )}
    </div>
  );
}
