import { useId } from "react";
import type { DestinationActivityDto } from "../api/dto";

export type HistoryView = {
  peak: number;
  active: number;
  inspecting: number;
  select: (index: number) => void;
  preview: (index: number | null) => void;
};

type Props = {
  item: DestinationActivityDto;
  sampledAt: string;
  minutes: number;
  view: HistoryView;
};

export function ActivityHistory({ item, sampledAt, minutes, view }: Props) {
  const name = useId();
  const { peak, active, inspecting, select, preview } = view;
  if (peak === 0) return <p className="history-empty">No completed attempts in this window.</p>;

  const end = Date.parse(sampledAt);
  const step = minutes * 60_000 / item.history.length;
  // The same relative interval retains keyboard focus across live updates.
  const intervals = item.history.map((point, index) => ({
    ...point, offset: (item.history.length - index) * step,
  }));
  const time = new Intl.DateTimeFormat(undefined, {
    hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23",
    ...(minutes >= 360 ? { month: "short", day: "numeric" } : {}),
  });
  const boundary = (index: number) => time.format(end - (item.history.length - index) * step);
  const range = (index: number) => `${boundary(index)} – ${boundary(index + 1)}`;
  const bin = item.history[inspecting];
  const height = (count: number) => count ? `max(2px, ${100 * count / peak}%)` : 0;

  return (
    <fieldset className="history">
      <legend>{item.code} delivery history</legend>
      <div className="history-heading">
        <strong>Delivery history</strong>
        <span>{step % 60_000 !== 0 ? `${step / 1000}s` : `${step / 60_000} min`} intervals</span>
      </div>
      <div className="history-plot" onPointerLeave={() => preview(null)}>
        {intervals.map((point, index) => (
          <label className="history-bin" key={point.offset}
            data-active={inspecting === index} onPointerEnter={() => preview(index)}>
            <input type="radio" name={name} checked={active === index}
              aria-label={`${range(index)}, ${point.acknowledged} acknowledged, ${point.failed_attempts} failed attempts`}
              onChange={() => { select(index); preview(null); }} />
            <span className="history-ack" style={{ height: height(point.acknowledged) }} />
            <span className="history-failed" style={{ height: height(point.failed_attempts) }} />
          </label>
        ))}
      </div>
      <div className="history-axis"><span>{boundary(0)}</span><span>{boundary(item.history.length)}</span></div>
      <div className="history-reading">
        <strong>{range(inspecting)}</strong>
        <span><i className="history-ack" />{bin.acknowledged} acknowledged</span>
        <span><i className="history-failed" />{bin.failed_attempts} failed {bin.failed_attempts === 1 ? "attempt" : "attempts"}</span>
      </div>
    </fieldset>
  );
}
