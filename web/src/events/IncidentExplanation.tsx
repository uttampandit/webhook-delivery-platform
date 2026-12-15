import { useEffect, useRef, useState } from "react";
import { apiClient } from "../api/apiClient";
import type { IncidentAttemptLinkDto, IncidentExplanationDto } from "../api/dto";
import { failureLabel } from "./eventFilter";

export function IncidentExplanation({ onAttempt }: {
  onAttempt: (attempt: IncidentAttemptLinkDto, trigger: HTMLButtonElement) => void;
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

  return (
    <div className="incident-explanation">
      <button className="secondary-button" type="button" disabled={pending} onClick={() => void explain()}>
        Explain incident
      </button>
      {pending && <p role="status">Analyzing recent attempts…</p>}
      {error && <p role="alert">Could not read incident evidence. Try again.</p>}
      {result && (
        <section aria-labelledby="incident-explanation-title" className="incident-result">
          <h4 id="incident-explanation-title">{result.source === "rules" ? "Rules-based summary" : "AI explanation"}</h4>
          {result.source === "ollama" && <p className="supporting-copy">Generated locally with Ollama.</p>}
          {result.findings.length === 0 ? (
            <p>No completed attempts in the last five minutes.</p>
          ) : (
            <>
              <ul className="incident-findings">
                {result.findings.map((finding) => (
                  <li key={finding.text}>
                    <p>{finding.text}</p>
                    <details className="incident-evidence">
                      <summary>View {finding.evidence.length} cited {finding.evidence.length === 1 ? "attempt" : "attempts"}</summary>
                      <ul aria-label="Attempt evidence">
                        {finding.evidence.map((attempt) => (
                          <li key={attempt.attempt_id}>
                            <button className="activity-link" type="button" onClick={(event) => onAttempt(attempt, event.currentTarget)}>
                              {attempt.destination} · {attempt.cause === "acknowledged" ? "Acknowledged" : failureLabel(attempt.cause)}
                              {" · "}attempt {attempt.attempt_no} · event …{attempt.event_id.slice(-8)}
                            </button>
                          </li>
                        ))}
                      </ul>
                    </details>
                  </li>
                ))}
              </ul>
              <p className="supporting-copy">{result.uncertainty}</p>
              <p className="incident-sample">
                Reviewed {result.sample_size} {result.sample_size === 1 ? "attempt" : "attempts"} from the five minutes ending{" "}
                <time dateTime={result.sampled_at}>{new Date(result.sampled_at).toLocaleTimeString()}</time>.
              </p>
            </>
          )}
        </section>
      )}
    </div>
  );
}
