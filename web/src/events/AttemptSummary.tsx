import type {AttemptDto} from "../api/dto";

export function AttemptSummary({ attempt }: { attempt: AttemptDto }) {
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

export function attemptOutcomeLabel(outcome: string): string {
  switch (outcome) {
    case "running": return "Running — confirmation is pending";
    case "acknowledged": return "Acknowledged — receiver returned 2xx";
    case "http_failure": return "HTTP failure — receiver effect is unknown";
    case "unconfirmed": return "Unconfirmed — receiver effect may have occurred";
    case "local_failure": return "Local failure before confirmed delivery";
    default: return humanize(outcome);
  }
}

export function humanize(value: string): string {
  return value.replaceAll("_", " ");
}

export function formatTime(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? value : date.toLocaleString();
}
