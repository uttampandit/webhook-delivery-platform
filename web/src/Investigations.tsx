import { useState } from "react";
import { apiClient } from "./api/apiClient";
import type { Page, Report } from "./api/ci";
import { useVisiblePolling } from "./api/useVisiblePolling";
import "./ci.css";

const providers = new Map([
  ["github", "GitHub"],
  ["docker", "Docker"],
  ["cloudflare", "Cloudflare"],
]);
const verify = "uttampandit/webhook-delivery-platform";
const when = (s: string) =>
  new Date(s).toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    timeZoneName: "short",
  });

export function Investigations() {
  const [repo, choose] = useState(verify);
  const [sources, setSources] = useState<Page["Sources"]>([]);
  const [cursor, page] = useState("");
  const [retry, reset] = useState(0);
  const source = sources.find((s) => s.Repository === repo);
  return (
    <section className="ci" aria-label="CI investigations">
      <div className="ci-title">
        <h3>CI investigations</h3>
        <label>
          Workflow
          <select
            value={repo}
            onChange={(e) => {
              choose(e.target.value);
              page("");
            }}
          >
            {sources.length ? (
              sources.map((s) => (
                <option key={s.Repository} value={s.Repository}>
                  {s.Repository} · {s.Branch} · {s.File}
                </option>
              ))
            ) : (
              <option value={verify}>Verify · main</option>
            )}
          </select>
        </label>
      </div>
      {source && (
        <small className="ci-source">
          {source.Repository} · {source.Branch} · {source.File}
        </small>
      )}
      <AttemptPage
        key={`${repo}:${cursor}:${retry}`}
        repo={repo}
        cursor={cursor}
        setSources={setSources}
        page={page}
        retry={() => reset((n) => n + 1)}
      />
    </section>
  );
}

function AttemptPage({
  repo,
  cursor,
  setSources,
  page,
  retry,
}: {
  repo: string;
  cursor: string;
  setSources: (v: Page["Sources"]) => void;
  page: (s: string) => void;
  retry: () => void;
}) {
  const [data, setData] = useState<Page>();
  const [selection, select] = useState("");
  const status = useVisiblePolling(
    async (signal) => {
      const next = await apiClient.getCI(repo, cursor, signal);
      if (!signal.aborted) {
        setSources(next.Sources);
        setData(next);
      }
    },
    true,
    15000,
  );
  if (status === "disconnected")
    return (
      <p role="alert">
        Cannot load workflow history.{" "}
        <button type="button" onClick={retry}>
          Retry
        </button>
      </p>
    );
  if (!data) return <p role="status">Loading workflow history…</p>;
  const selected = selection || (data.Items[0] ? `${data.Items[0].RunID}.${data.Items[0].Attempt}` : "");
  return (
    <>
      <div className="ci-health">
        {(["CI", "Status"] as const).map((source) => {
          const h = data[source];
          return (
            <div key={source}>
              <strong>
                {source === "CI" ? "Workflow" : "GitHub Status"} · {data[`${source}State`]}
              </strong>
              <small>
                {h.LastComplete ? when(h.LastComplete) : "Waiting for first complete scan"}{" "}
                {h.Gap.replaceAll("_", " ")}
              </small>
            </div>
          );
        })}
        {data.Providers.map((p) => (
          <div key={p.Provider}>
            <strong>{providers.get(p.Provider)} · {p.State}</strong>
            <small>
              {p.LastComplete ? when(p.LastComplete) : "Waiting for first complete scan"}{" "}
              {p.Gap.replaceAll("_", " ")}
            </small>
          </div>
        ))}
      </div>
      {data.Items.length === 0 ? (
        <p>Waiting for workflow attempts. Run the local ci-sync command.</p>
      ) : (
        <>
          {data.Items.every((a) => a.Outcome === "success") && (
            <p className="ci-success">All attempts on this page passed.</p>
          )}
          <div className="ci-grid">
            <div className="ci-list">
              {data.Items.map((a) => {
                const id = `${a.RunID}.${a.Attempt}`;
                return (
                  <button
                    key={id}
                    type="button"
                    aria-pressed={selected === id}
                    onClick={() => select(id)}
                  >
                    <strong>
                      #{a.RunID} · {a.Attempt}
                    </strong>
                    <span data-result={a.Outcome}>
                      {a.Outcome}
                      {a.Complete ? "" : " · partial"}
                    </span>
                    <small>{when(a.Updated)}</small>
                  </button>
                );
              })}
              {data.Next && (
                <button type="button" onClick={() => page(data.Next)}>
                  Older runs
                </button>
              )}
              {cursor && (
                <button type="button" onClick={() => page("")}>
                  Newest runs
                </button>
              )}
            </div>
            <Detail key={selected} id={selected} repo={repo} />
          </div>
        </>
      )}
    </>
  );
}

function Detail({ repo, id }: { repo: string; id: string }) {
  const [tries, retry] = useState(0);
  return <LoadedDetail key={tries} id={id} repo={repo} retry={() => retry((n) => n + 1)} />;
}
function LoadedDetail({ repo, id, retry }: { repo: string; id: string; retry: () => void }) {
  const [report, set] = useState<Report>();
  const status = useVisiblePolling(
    async (signal) => {
      const r = await apiClient.getInvestigation(repo, id, signal);
      if (!signal.aborted) set(r);
    },
    true,
    15000,
  );
  if (status === "disconnected")
    return (
      <p role="alert">
        Investigation unavailable.{" "}
        <button type="button" onClick={retry}>
          Retry
        </button>
      </p>
    );
  if (!report) return <p role="status">Comparing recorded intervals…</p>;
  const r = report;
  const link = `https://github.com/${repo}/actions/runs/${r.RunID}/attempts/${r.Attempt}`;
  return (
    <article className="ci-detail" aria-live="polite">
      <p className="eyebrow">
        Attempt {r.Attempt} · {r.Outcome}
      </p>
      <h4>{r.Assessment}</h4>
      <p>{r.Reason}</p>
      {r.LatestAttempt > r.Attempt && (
        <p>
          Later attempt {r.LatestAttempt} shows {r.LatestOutcome}.
        </p>
      )}
      {r.Windows.map((v) => (
        <section key={`${v.JobID}.${v.Step}`}>
          <strong>
            {v.Label || "Workflow"} · {v.Timing} interval
          </strong>
          <small>
            {when(v.Start)} – {when(v.End)}
          </small>
          {v.Dependency && <p>Mapped to {v.Dependency}</p>}
        </section>
      ))}
      {r.Evidence.map((e) => (
        <section className="ci-evidence" key={`${e.Incident.Provider}.${e.Incident.ID}.${e.Window.JobID}.${e.Window.Step}`}>
          <small>{providers.get(e.Incident.Provider)}</small>
          <strong>{e.Incident.Title}</strong>
          <p>
            {e.Assessment} · {e.Seconds.toFixed(1)}s overlap {e.Retrospective ? " · retrospective" : ""}
          </p>
          <small>
            {e.Approximate ? "Approximate start · " : ""}
            {when(e.Start)} – {when(e.End)}
            {e.Open ? " · still open at last scan" : ""}
          </small>
          {e.Reason !== r.Reason && <p>{e.Reason}</p>}
          {e.Window.Step > 0 && (
            <p>
              Step {e.Window.Step} · {e.Window.Label}
            </p>
          )}
          {e.Incident.Updates.map((u) => (
            <p key={u.ID + u.Modified}>
              <small>{when(u.Modified)}</small>
              {u.Summary}
            </p>
          ))}
          {/^[a-zA-Z0-9_-]+$/.test(e.Incident.ID) &&
            providers.has(e.Incident.Provider) &&
            e.Incident.Link === `https://www.${e.Incident.Provider}status.com/incidents/${e.Incident.ID}` && (
              <a href={e.Incident.Link} target="_blank" rel="noreferrer">
                View incident ↗
              </a>
            )}
        </section>
      ))}
      <small>
        {r.OtherRepositories} other repositories with concurrent failures · {r.Rules}
      </small>
      <p>Timing alone cannot establish a cause.</p>
      {r.Link === link && (
        <a href={link} target="_blank" rel="noreferrer">
          Open run #{r.RunID} ↗
        </a>
      )}
    </article>
  );
}
