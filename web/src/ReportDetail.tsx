import type { Report } from "./api/ci";
export const providers = new Map([
  ["github", "GitHub"],
  ["docker", "Docker"],
  ["cloudflare", "Cloudflare"],
]);

export const when = (s: string) =>
  new Date(s).toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    timeZoneName: "short",
  });

export function ReportDetail({ repo, report }: { repo: string; report: Report }) {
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
        <section
          className="ci-evidence"
          key={`${e.Incident.Provider}.${e.Incident.ID}.${e.Window.JobID}.${e.Window.Step}`}
        >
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
