import { useEffect, useState } from "react";

type Result = {
  event: string;
  operation: string;
  code: string;
  status: string;
  attempts: number;
  effects: number;
  cycle: number;
  created_at: string;
};
type Command = { mode: string; delivery?: string; cycle?: number };
type Pending = { key: string; command: Command };
const keyName = "pending-order-drill";
function pending(): Pending | null {
  try {
    return JSON.parse(sessionStorage.getItem(keyName) ?? "null");
  } catch {
    return null;
  }
}
export function Drills({ csrf }: { csrf: string }) {
  const [rows, set] = useState<Result[]>([]);
  const [busy, working] = useState(false);
  const [action, remember] = useState<Pending | null>(pending);
  const [notice, tell] = useState("");
  const [version, refresh] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    void fetch(`/operator/drills?refresh=${version}`, { signal: abort.signal })
      .then(async (res) => {
        if (res.status === 401) location.replace("/operator");
        if (!res.ok) throw Error();
        set(await res.json());
      })
      .catch(() => {
        if (!abort.signal.aborted) tell("Reload to check delivery status.");
      });
    return () => abort.abort();
  }, [version]);
  async function execute(command: Command) {
    if (busy) return;
    const next = action ?? { key: crypto.randomUUID().replaceAll("-", ""), command };
    working(true);
    remember(next);
    tell("Running the worker. Five attempts can take up to 40 seconds.");
    try {
      sessionStorage.setItem(keyName, JSON.stringify(next));
      const res = await fetch("/operator/drills", {
        method: "POST",
        signal: AbortSignal.timeout(50000),
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf, "Idempotency-Key": next.key },
        body: JSON.stringify(next.command),
      });
      if (res.status === 401) {
        location.replace("/operator");
        return;
      }
      if (res.status >= 500) throw Error();
      sessionStorage.removeItem(keyName);
      remember(null);
      tell(
        res.ok
          ? "Request accepted. Check each destination below."
          : res.status === 429
            ? "Daily limit reached."
            : res.status === 409
              ? "A drill is running or the delivery changed. Refresh before trying again."
              : "Action unavailable. Check owner access and enabled drills.",
      );
    } catch {
      tell("Confirmation unavailable. Retry the same request to check the outcome.");
    } finally {
      working(false);
      refresh((n) => n + 1);
    }
  }
  return (
    <section className="workspace">
      <h2>Run an order drill</h2>
      <p>
        These synthetic orders run through the hosted worker and two private receivers. Up to ten orders and
        ten replays per UTC day. Only notification experiences the selected fault.
      </p>
      <div className="ci-nav">
        {action ? (
          <button type="button" disabled={busy} onClick={() => execute(action.command)}>
            Retry same request · {action.command.mode}
          </button>
        ) : (
          [
            ["healthy", "Healthy order"],
            ["lost", "Lose one response"],
            ["outage", "Exhaust retries"],
          ].map(([mode, label]) => (
            <button key={mode} type="button" onClick={() => execute({ mode })}>
              {label}
            </button>
          ))
        )}
        <button type="button" disabled={busy} onClick={() => refresh((n) => n + 1)}>
          Refresh
        </button>
      </div>
      <p role="status">{notice}</p>
      {rows.map((r) => (
        <article key={r.operation} className="activity-card" style={{ overflowWrap: "anywhere" }}>
          <h3>
            {r.code} · {r.status}
          </h3>
          <p>
            {new Date(r.created_at).toLocaleString()} · Cycle {r.cycle} · Attempts {r.attempts} · Receiver
            effects {r.effects}
          </p>
          <small>
            Event {r.event} · Operation {r.operation}
          </small>
          {r.status === "dead" && (
            <button
              className="secondary-button"
              type="button"
              disabled={busy || !!action}
              onClick={() => execute({ mode: "replay", delivery: r.operation, cycle: r.cycle })}
            >
              Recover and replay {r.code}
            </button>
          )}
        </article>
      ))}
    </section>
  );
}
