export type EventFilter =
  | { destination: string; kind: "backlog" | "exhausted" }
  | { destination: string; kind: "failure"; cause: string; sampledAt: string; minutes?: number };

export function failureLabel(cause: string): string {
  if (cause.startsWith("http_")) return `HTTP ${cause.slice(5)}`;
  switch (cause) {
    case "unconfirmed_timeout": return "Unconfirmed · timed out";
    case "unconfirmed_lease_expired": return "Unconfirmed · lease expired";
    case "unconfirmed": return "Unconfirmed";
    case "local_failure": return "Local failure";
    default: return "Unknown cause";
  }
}

export function filterLabel(filter: EventFilter): string {
  switch (filter.kind) {
    case "backlog": return `${filter.destination} · Backlog`;
    case "exhausted": return `${filter.destination} · Exhausted retries`;
    case "failure": return `${filter.destination} · ${failureLabel(filter.cause)}`;
  }
}
