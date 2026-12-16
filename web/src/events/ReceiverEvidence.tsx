import type { ReceiverEvidenceDto } from "../api/dto";

export function ReceiverEvidence({ evidence, destination }: {
  evidence?: ReceiverEvidenceDto | null;
  destination: string;
}) {
  return (
    <section className="receiver-evidence" aria-label={`${destination} demo receiver records`}>
      <h6>Demo receiver records</h6>
      {!evidence ? (
        <p>No matching receiver record yet. The business effect is unknown.</p>
      ) : (
        <>
          <p>Duplicate protection <strong>{evidence.dedupe_enabled ? "on" : "off"}</strong> for this operation</p>
          <dl className="delivery-facts">
            <div><dt>Requests recorded</dt><dd>{evidence.requests}</dd></div>
            <div><dt>Business effects committed</dt><dd>{evidence.effects}</dd></div>
            <div><dt>Duplicates suppressed</dt><dd>{evidence.duplicates_suppressed}</dd></div>
            <div><dt>Requests rejected</dt><dd>{evidence.rejected}</dd></div>
          </dl>
          {evidence.effects > 1 && <p className="event-error">The receiver applied this operation more than once. Review the effects before replaying.</p>}
          {evidence.effects === 1 && evidence.duplicates_suppressed > 0 && <p>The receiver recognized a repeated request and kept one business effect.</p>}
        </>
      )}
    </section>
  );
}
