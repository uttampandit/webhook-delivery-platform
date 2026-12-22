import { Investigations } from "./Investigations";
import { Activity, useEffect, useState, useSyncExternalStore } from "react";
import type { FormEvent } from "react";
import { apiClient } from "./api/apiClient";
import type { DestinationDto, IncidentAttemptLinkDto } from "./api/dto";
import { session } from "./auth/memorySession";
import { DestinationActivity } from "./events/DestinationActivity";
import type { EventFilter } from "./events/eventFilter";
import { EventBrowser, type AttemptSelection } from "./events/EventBrowser";
import type { PendingReplays } from "./events/ReplayAction";

type LoadState = "idle" | "loading" | "loaded" | "error";

export default function App() {
  const sessionSnapshot = useSyncExternalStore(
    session.subscribe,
    session.getSnapshot,
    session.getSnapshot,
  );
  const [ci, setCI] = useState(false);
  const [tokenInput, setTokenInput] = useState("");
  const [destinations, setDestinations] = useState<DestinationDto[]>([]);
  const [loadState, setLoadState] = useState<LoadState>("idle");
  const [loadMessage, setLoadMessage] = useState("");
  const [connectionAttempt, setConnectionAttempt] = useState(0);

  useEffect(() => {
    if (!sessionSnapshot.authenticated) {
      setCI(false);
      setDestinations([]);
      setLoadState("idle");
      setLoadMessage("");
      return;
    }

    const controller = new AbortController();
    let cancelled = false;
    setDestinations([]);
    setLoadState("loading");
    setLoadMessage(connectionAttempt === 0 ? "Connecting to the API…" : "Reconnecting to the API…");
    const unregisterClearer = session.registerCacheClearer(() => {
      setDestinations([]);
      setLoadState("idle");
      setLoadMessage("");
    });

    void apiClient
      .getDestinations(controller.signal)
      .then(({ items }) => {
        if (cancelled) return;
        setDestinations(items);
        setLoadState("loaded");
      })
      .catch((error: unknown) => {
        if (cancelled || controller.signal.aborted) return;
        setLoadState("error");
        setLoadMessage(
          error instanceof Error
            ? error.message
            : "The API is unavailable. Check the local server and try again.",
        );
      });

    return () => {
      cancelled = true;
      controller.abort();
      unregisterClearer();
    };
  }, [sessionSnapshot, connectionAttempt]);

  function submitToken(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const token = tokenInput.trim();
    if (token.length === 0) return;
    setConnectionAttempt(0);
    session.login(token);
    setTokenInput("");
  }

  function logout(): void {
    setTokenInput("");
    session.logout();
  }

  return (
    <main className="shell">
      <header className="topbar">
        <div>
          <p className="eyebrow">Local operator console</p>
          <h1>Webhook delivery</h1>
        </div>
        {sessionSnapshot.authenticated ? (
          <button className="secondary-button" onClick={logout} type="button">
            Log out
          </button>
        ) : null}
      </header>

      <p className="intro">
        {ci ? "Compare workflow attempts with provider status reports." : "Inspect delivery activity from your local webhook platform."}
      </p>

      {sessionSnapshot.authenticated ? (
        <section aria-labelledby="workspace-heading" className="workspace">
          <h2 id="workspace-heading">Workspace</h2>
          <p aria-live="polite" className="status" role="status">
            {loadState === "loading" ? loadMessage : null}
            {loadState === "loaded" ? "Connected to the API." : null}
            {loadState === "error" ? loadMessage : null}
          </p>
          {loadState === "error" ? (
            <button className="secondary-button" onClick={() => setConnectionAttempt((attempt) => attempt + 1)} type="button">
              Retry connection
            </button>
          ) : null}
          {loadState === "loaded" ? (
            <>
              <nav aria-label="Workspace views" className="ci-nav">
                <button type="button" aria-pressed={!ci} onClick={() => setCI(false)}>Deliveries</button>
                <button type="button" aria-pressed={ci} onClick={() => setCI(true)}>CI investigations</button>
              </nav>
              {ci ? <Investigations /> : null}
              <Activity mode={ci ? "hidden" : "visible"}>
                <section aria-labelledby="destinations-heading" className="destination-section">
                  <h3 id="destinations-heading">Destinations</h3>
                  {destinations.length === 0 ? (
                    <p className="empty-state">No destinations are configured.</p>
                  ) : (
                    <ul className="destination-list">
                      {destinations.map((destination) => (
                        <li key={destination.id}>{destination.code}</li>
                      ))}
                    </ul>
                  )}
                </section>
                <DeliveryWorkspace destinations={destinations} />
              </Activity>
            </>
          ) : null}
        </section>
      ) : (
        <section aria-labelledby="connect-heading" className="connect-panel">
          <h2 id="connect-heading">Connect to the local API</h2>
          <p className="supporting-copy">
            Enter the operator token configured for your local server. It stays in
            memory until you log out or refresh this page.
          </p>
          <form className="token-form" onSubmit={submitToken}>
            <label htmlFor="api-token">API token</label>
            <input
              autoComplete="off"
              id="api-token"
              name="api-token"
              onChange={(event) => setTokenInput(event.currentTarget.value)}
              required
              type="password"
              value={tokenInput}
            />
            <button className="primary-button" type="submit">
              Connect
            </button>
          </form>
          <p aria-live="polite" className="notice" role="status">
            {sessionSnapshot.notice}
          </p>
        </section>
      )}

      <footer className="footer-note">
        Local dashboard · API tokens are not saved between page loads
      </footer>
    </main>
  );
}

function attemptFromLocation(): AttemptSelection | undefined {
  const query = new URLSearchParams(window.location.search);
  const eventId = query.get("event");
  const attemptId = query.get("attempt");
  const uuid = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;
  if (eventId === null || attemptId === null || !uuid.test(eventId) || !uuid.test(attemptId)) return undefined;
  return { eventId: eventId.toLowerCase(), attemptId: attemptId.toLowerCase() };
}

export function DeliveryWorkspace({ destinations }: { destinations: DestinationDto[] }) {
  const [pendingReplays] = useState<PendingReplays>(() => new Map());
  const [selection, setSelection] = useState<{
    filter: EventFilter | null;
    revision: number;
    evidence?: AttemptSelection;
  }>(() => ({
    filter: null, revision: 0, evidence: attemptFromLocation(),
  }));

  function selectFilter(filter: EventFilter | null): void {
    setSelection(({ revision }) => ({ filter, revision: revision + 1 }));
  }

  function selectAttempt(attempt: IncidentAttemptLinkDto, trigger: HTMLAnchorElement): void {
    setSelection(({ revision }) => ({
      filter: null,
      revision: revision + 1,
      evidence: { eventId: attempt.event_id, attemptId: attempt.attempt_id, trigger },
    }));
  }

  return (
    <>
      <DestinationActivity onFilter={selectFilter} onAttempt={selectAttempt} />
      <EventBrowser
        key={selection.revision}
        destinations={destinations}
        filter={selection.filter}
        onLookup={(id) => selectFilter({ kind: "lookup", id })}
        replayCache={pendingReplays}
        focusOnMount={selection.revision > 0 && !selection.evidence}
        initialAttempt={selection.evidence}
        onClearFilter={() => selectFilter(null)}
      />
    </>
  );
}
