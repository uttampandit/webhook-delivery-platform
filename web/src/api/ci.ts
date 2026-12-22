type Health = { LastComplete: string | null; Gap: string };
type Source = { Repository: string; File: string; Branch: string };
export type Attempt = {
  RunID: number;
  Attempt: number;
  Updated: string;
  Outcome: string;
  Complete: boolean;
};
export type Page = {
  Sources: Source[];
  Items: Attempt[];
  Providers: (Health & { Provider: string; State: string })[];
  CI: Health;
  Status: Health;
  CIState: string;
  StatusState: string;
  Next: string;
};
type Interval = {
  JobID: number;
  Step: number;
  Label: string;
  Timing: string;
  Dependency: string;
  Start: string;
  End: string;
};
type Impact = {
  Provider: string;
  ID: string;
  Title: string;
  Link: string;
  Updates: { ID: string; Summary: string; Modified: string }[];
};
type Evidence = {
  Window: Interval;
  Incident: Impact;
  Seconds: number;
  Reason: string;
  Assessment: string;
  Retrospective: boolean;
  Approximate: boolean;
  Open: boolean;
  Start: string;
  End: string;
};
export type Report = {
  RunID: number;
  Attempt: number;
  Outcome: string;
  Rules: string;
  Assessment: string;
  Reason: string;
  Link: string;
  LatestAttempt: number;
  LatestOutcome: string;
  OtherRepositories: number;
  Windows: Interval[];
  Evidence: Evidence[];
};

function record(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null;
}
function text(v: unknown): v is string {
  return typeof v === "string";
}
function health(v: unknown) {
  return record(v) && (v.LastComplete === null || text(v.LastComplete)) && text(v.Gap);
}
function interval(v: unknown) {
  return (
    record(v) &&
    text(v.Start) &&
    text(v.End) &&
    text(v.Label) &&
    text(v.Dependency) &&
    text(v.Timing) &&
    Number.isInteger(v.JobID) &&
    Number.isInteger(v.Step)
  );
}
export function isPage(v: unknown): v is Page {
  return (
    record(v) &&
    Array.isArray(v.Items) &&
    v.Items.every(
      (a) =>
        record(a) &&
        Number.isSafeInteger(a.RunID) &&
        Number.isInteger(a.Attempt) &&
        text(a.Outcome) &&
        text(a.Updated) &&
        typeof a.Complete === "boolean",
    ) &&
    Array.isArray(v.Sources) &&
    v.Sources.every((s) => record(s) && text(s.Repository) && text(s.File) && text(s.Branch)) &&
    health(v.CI) &&
    health(v.Status) &&
    Array.isArray(v.Providers) &&
    v.Providers.every((p) => record(p) && text(p.Provider) && text(p.State) && health(p)) &&
    text(v.CIState) &&
    text(v.StatusState) &&
    text(v.Next)
  );
}
export function isReport(v: unknown): v is Report {
  return (
    record(v) &&
    text(v.Assessment) &&
    text(v.Reason) &&
    text(v.Link) &&
    text(v.Rules) &&
    text(v.Outcome) &&
    text(v.LatestOutcome) &&
    Number.isInteger(v.LatestAttempt) &&
    Number.isInteger(v.OtherRepositories) &&
    Number.isSafeInteger(v.RunID) &&
    Number.isInteger(v.Attempt) &&
    Array.isArray(v.Windows) &&
    v.Windows.every(interval) &&
    Array.isArray(v.Evidence) &&
    v.Evidence.every(
      (e) =>
        record(e) &&
        interval(e.Window) &&
        text(e.Start) &&
        text(e.End) &&
        text(e.Assessment) &&
        text(e.Reason) &&
        typeof e.Seconds === "number" &&
        record(e.Incident) &&
        text(e.Incident.Provider) &&
        text(e.Incident.Title) &&
        text(e.Incident.ID) &&
        text(e.Incident.Link) &&
        Array.isArray(e.Incident.Updates) &&
        e.Incident.Updates.every((u) => record(u) && text(u.ID) && text(u.Summary) && text(u.Modified)),
    )
  );
}
