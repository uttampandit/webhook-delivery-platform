export type EventFilter =
  | { kind: "lookup"; id: string }
  | { destination: string; kind: "backlog" | "exhausted" | "stopped" | "permanent_http" | "local_configuration" }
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
    case "lookup": return `ID · ${filter.id}`;
    case "backlog": return `${filter.destination} · Backlog`;
    case "stopped": return `${filter.destination} · Stopped deliveries`;
    case "permanent_http": return `${filter.destination} · Permanent HTTP errors`;
    case "local_configuration": return `${filter.destination} · Configuration failures`;
    case "exhausted": return `${filter.destination} · Exhausted retries`;
    case "failure": return `${filter.destination} · ${failureLabel(filter.cause)}`;
  }
}
