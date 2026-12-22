import { Drills } from "./Drills";
import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { DeliveryWorkspace } from "../App";
import { Investigations } from "../Investigations";
import { session } from "../auth/memorySession";
import { apiClient } from "../api/apiClient";
import type { DestinationDto } from "../api/dto";
import "../style.css";

type Receipt = {
  run_id: number;
  attempt: number;
  revision: number;
  status: string | null;
  received_at: string | null;
  lifetime_attempt_count: number | null;
  eligible: boolean;
  event_id: string | null;
  operation_id: string | null;
};
function Owner() {
  const [view, show] = useState("Deliveries");
  const [destinations, set] = useState<DestinationDto[]>([]);
  const [receipts, load] = useState<Receipt[]>([]);
  const [failed, fail] = useState(false);
  useEffect(() => {
    const cancel = new AbortController();
    const signal = cancel.signal;
    void Promise.all([
      apiClient.getDestinations(signal),
      fetch("/operator/inbox", { signal }).then(async (r) => {
        if (!r.ok) throw Error();
        return await r.json();
      }),
    ])
      .then(([data, inbox]) => {
        set(data.items);
        load(inbox);
      })
      .catch(() => {
        if (!signal.aborted) fail(true);
      });
    return () => cancel.abort();
  }, []);
  async function logout() {
    try {
      const res = await fetch("/operator/logout", {
        method: "POST",
        headers: { "X-CSRF-Token": csrf ?? "" },
      });
      if (!res.ok && res.status !== 401) throw Error();
      session.logout();
      location.replace("/operator");
    } catch {
      fail(true);
    }
  }
  return (
    <main className="shell">
      <header className="topbar">
        <div>
          <p className="eyebrow">Owner · Private</p>
          <h1>Webhook delivery</h1>
        </div>
        <button type="button" className="secondary-button" onClick={logout}>
          Log out
        </button>
      </header>
      <p className="intro">
        Private workspace · Sessions last 15 minutes. <a href="/">View public monitoring</a>
      </p>
      {failed && <p role="alert">Request failed. Reload to check the session and try again.</p>}
      <nav className="ci-nav">
        {["Deliveries", "Run drill", "CI investigations", "Alert inbox"].map((name) => (
          <button type="button" key={name} aria-pressed={name === view} onClick={() => show(name)}>
            {name}
          </button>
        ))}
      </nav>
      {view === "Deliveries" && destinations.length > 0 && <DeliveryWorkspace destinations={destinations} />}
      {view === "Run drill" && csrf && <Drills csrf={csrf} />}
      {view === "CI investigations" && <Investigations />}
      {view === "Alert inbox" && (
        <section className="workspace">
          <h2>Latest alert receipts</h2>
          <p>Snapshot at page load. Only eligible failures from our own workflow enter this inbox.</p>
          {!failed && destinations.length > 0 && receipts.length === 0 && <p>No alert intents recorded.</p>}
          {receipts.map((r) => (
            <article className="activity-card" key={`${r.run_id}-${r.attempt}`}>
              <h3>
                Run {r.run_id} · Attempt {r.attempt} · Revision {r.revision}
              </h3>
              <p>
                {r.status ?? (r.eligible ? "Awaiting dispatch" : "Superseded or stale")} ·{" "}
                {r.lifetime_attempt_count ?? 0} sends ·{" "}
                {r.received_at ? new Date(r.received_at).toLocaleString() : "No receipt"}
              </p>
              <p style={{ overflowWrap: "anywhere" }}>
                Event {r.event_id ?? "—"} · Operation {r.operation_id ?? "—"}
              </p>
            </article>
          ))}
        </section>
      )}
    </main>
  );
}
const csrf = document.querySelector<HTMLMetaElement>("meta[name=csrf]")?.content;
const root = document.getElementById("root");
if (csrf && root) {
  session.login(csrf);
  createRoot(root).render(<Owner />);
}
