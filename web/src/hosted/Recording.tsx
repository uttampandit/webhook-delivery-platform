import { useState } from "react";
import type { DestinationActivityDto } from "../api/dto";
import { DestinationActivityCard } from "../events/ActivityCard";
import { AttemptSummary } from "../events/AttemptSummary";
import drills from "./drill.v1.json";

const labels = { outage: "Outage isolation", timeout: "Lost response", replay: "Retry and replay" };
type Scenario = keyof typeof labels;
const cause = (r: { http_status: number | null }) =>
  r.http_status ? `http_${r.http_status}` : "unconfirmed";

export function recording(key: Scenario, seconds: number) {
  const all = drills[key].map((r) => ({
    ...r,
    id: `${key}-${r.code}-${r.attempt_no}`,
    error_code: null,
    operation: `${key}-${r.code}`,
    at: Date.parse(r.finished_at),
  }));
  const end = all[all.length - 1].at + 1;
  const start = end - seconds * 1000;
  const rows = all.filter((r) => r.at >= start);
  const items = [...new Set(all.map((r) => r.code))].map((code): DestinationActivityDto => {
    const attempts = rows.filter((r) => r.code === code);
    const history = Array.from({ length: 10 }, () => ({ acknowledged: 0, failed_attempts: 0 }));
    const failures = new Map<string, DestinationActivityDto["failures"][number]>();
    const ack = attempts.find((r) => r.outcome === "acknowledged");
    for (const r of attempts) {
      const bin = history[Math.floor((r.at - start) / (seconds * 100))];
      if (r.outcome === "acknowledged") bin.acknowledged++;
      else {
        bin.failed_attempts++;
        const reason = cause(r);
        failures.set(reason, {
          cause: reason,
          count: (failures.get(reason)?.count ?? 0) + 1,
          last_at: r.finished_at,
        });
      }
    }
    return {
      code,
      history,
      failures: [...failures.values()],
      acknowledged: ack ? 1 : 0,
      last_acknowledged_at: ack?.finished_at ?? null,
      ack_latency_p95_ms: null,
      backlog: 0,
      stopped: 0,
      exhausted: 0,
      permanent_http: 0,
      local_configuration: 0,
      oldest_backlog_ms: null,
    };
  });
  return { rows, items, sampledAt: new Date(end).toISOString() };
}

type Finding = { text: string; evidence: { attempt_id: string }[] };
export function Recording({ rules = {} }: { rules?: Record<string, Finding[]> }) {
  const slug = new URLSearchParams(location.search).get("case");
  const [key, choose] = useState<Scenario>(slug === "timeout" || slug === "replay" ? slug : "outage");
  const [reset, clear] = useState(0);
  const [seconds, windowSize] = useState(20);
  return (
    <>
      <div className="switches">
        {Object.entries(labels).map(([id, label]) => (
          <button type="button" key={id} aria-pressed={id === key} onClick={() => choose(id as Scenario)}>
            {label}
          </button>
        ))}
        <label>
          Ending window{" "}
          <select value={seconds} onChange={(e) => windowSize(Number(e.target.value))}>
            {[5, 10, 20].map((n) => (
              <option key={n} value={n}>
                Last {n} seconds
              </option>
            ))}
          </select>
        </label>
      </div>
      {rules[key]?.length > 0 && (
        <details>
          <summary>Explain incident · Rules · Full drill</summary>
          <ol>
            {rules[key].map((f) => (
              <li key={f.text}>
                {f.text}{" "}
                {f.evidence.map((e) => {
                  const number = recording(key, 20).rows.findIndex((r) => r.id === e.attempt_id) + 1;
                  return (
                    <button
                      type="button"
                      key={e.attempt_id}
                      aria-label={`Show attempt evidence ${number}`}
                      onClick={() => {
                        windowSize(20);
                        clear((n) => n + 1);
                        requestAnimationFrame(() => {
                          const row = document.getElementById(e.attempt_id);
                          if (row instanceof HTMLDetailsElement) {
                            row.open = true;
                            row.querySelector("summary")?.focus();
                            row.scrollIntoView?.({ block: "center" });
                          }
                        });
                      }}
                    >
                      [{number}]
                    </button>
                  );
                })}
              </li>
            ))}
          </ol>
          <p>
            A missing acknowledgment leaves the receiver outcome unknown to the sender. Check the recorded
            effect separately.
          </p>
        </details>
      )}
      <Evidence key={`${key}-${seconds}-${reset}`} scenario={key} seconds={seconds} />
    </>
  );
}

function Evidence({ scenario, seconds }: { scenario: Scenario; seconds: number }) {
  const { items, rows, sampledAt } = recording(scenario, seconds);
  const [active, select] = useState(9);
  const [hover, preview] = useState<number | null>(null);
  const [filter, narrow] = useState("");
  const peak = Math.max(
    ...items.flatMap((i) => i.history.flatMap((b) => [b.acknowledged, b.failed_attempts])),
  );
  const visible = rows.filter(
    (r) => !filter || (r.outcome !== "acknowledged" && filter === r.code + cause(r)),
  );
  return (
    <>
      <p>
        {scenario === "outage"
          ? "Notifications succeeded while fulfillment retried."
          : scenario === "timeout"
            ? "The first response was lost. The receiver recorded just one effect across both requests."
            : "Five failures stopped delivery. An operator replayed the same operation in a second cycle."}
      </p>
      <div className="activity-grid">
        {items.map((item) => (
          <DestinationActivityCard
            recorded
            key={item.code}
            item={item}
            sampledAt={sampledAt}
            minutes={seconds / 60}
            history={{ peak, active, inspecting: hover ?? active, select, preview }}
            onFilter={(f) => {
              if (f.kind === "failure") narrow(f.destination + f.cause);
            }}
          />
        ))}
      </div>
      <h2 aria-live="polite">
        Attempts · {visible.length} of {rows.length}
      </h2>
      {filter && (
        <button type="button" onClick={() => narrow("")}>
          Clear failure filter
        </button>
      )}
      {visible.map((r) => (
        <details id={r.id} key={r.id}>
          <summary>
            [{recording(scenario, 20).rows.findIndex((item) => item.id === r.id) + 1}] +
            {r.at - Date.UTC(2000, 0, 1)} ms · {r.code} · {r.http_status ?? "No response"} · Cycle{" "}
            {r.cycle_no}
          </summary>
          <AttemptSummary attempt={r} />
          <p>
            Operation <code>{r.operation}</code> · Final receiver effects for this operation · {r.effects}
          </p>
        </details>
      ))}
    </>
  );
}
