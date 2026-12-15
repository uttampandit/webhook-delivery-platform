import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { apiClient } from "../api/apiClient";
import type { DestinationActivityDto, DestinationActivitySnapshotDto } from "../api/dto";
import { DestinationActivity } from "./DestinationActivity";

const timestamp = "2026-12-09T09:00:00Z";
const empty: DestinationActivityDto = {
  code: "fulfillment", failures: [], backlog: 0, oldest_backlog_ms: null, exhausted: 0,
  acknowledged: 0, ack_latency_p95_ms: null, last_acknowledged_at: null,
};
const acknowledged = {
  acknowledged: 8, ack_latency_p95_ms: 250, last_acknowledged_at: timestamp,
};
function snapshot(...items: DestinationActivityDto[]): DestinationActivitySnapshotDto {
  return { sampled_at: timestamp, window_seconds: 300, items };
}

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it("shows the outage, preserves the last reading on error, and shows recovery after a retry", async () => {
  vi.useFakeTimers();
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  vi.spyOn(apiClient, "getDestinationActivity")
    .mockResolvedValueOnce(snapshot(
      { ...empty, backlog: 8, oldest_backlog_ms: 9_000, exhausted: 1 },
      { ...empty, ...acknowledged, code: "notification" },
    ))
    .mockRejectedValueOnce(new Error("unavailable"))
    .mockResolvedValueOnce(snapshot(
      { ...empty, ...acknowledged },
      { ...empty, ...acknowledged, code: "notification" },
    ));
  render(<DestinationActivity onFilter={vi.fn()} />);
  await act(() => vi.advanceTimersByTimeAsync(0));
  const fulfillment = within(screen.getByRole("region", { name: "fulfillment delivery activity" }));
  const notification = within(screen.getByRole("region", { name: "notification delivery activity" }));
  expect(fulfillment.getByText("9.0 s")).toBeTruthy();
  expect(fulfillment.getByText("Retries exhausted")).toBeTruthy();
  expect(notification.getByText("250 ms")).toBeTruthy();
  expect(notification.getByText("Queue clear")).toBeTruthy();

  await act(() => vi.advanceTimersByTimeAsync(2_000));
  expect(screen.getByText("Refresh failed. Showing the last available snapshot.")).toBeTruthy();
  expect(fulfillment.getByText("9.0 s")).toBeTruthy();

  await act(() => vi.advanceTimersByTimeAsync(4_000));
  expect(screen.queryByText(/Refresh failed/)).toBeNull();
  expect(fulfillment.queryByText("9.0 s")).toBeNull();
  expect(fulfillment.getByText("Queue clear")).toBeTruthy();
  expect(fulfillment.getByText("250 ms")).toBeTruthy();
});

it("distinguishes pending work from a destination with no recent activity", async () => {
  vi.useFakeTimers();
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  vi.spyOn(apiClient, "getDestinationActivity").mockResolvedValue(snapshot(
    { ...empty, backlog: 1, oldest_backlog_ms: 100 },
    { ...empty, code: "notification" },
  ));
  render(<DestinationActivity onFilter={vi.fn()} />);
  await act(() => vi.advanceTimersByTimeAsync(0));
  expect(within(screen.getByRole("region", { name: "fulfillment delivery activity" })).getByText("Work pending")).toBeTruthy();
  expect(within(screen.getByRole("region", { name: "notification delivery activity" })).getByText("No recent activity")).toBeTruthy();
});

it("shows an empty state when there are no configured destinations", async () => {
  vi.useFakeTimers();
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  vi.spyOn(apiClient, "getDestinationActivity").mockResolvedValue(snapshot());
  render(<DestinationActivity onFilter={vi.fn()} />);
  await act(() => vi.advanceTimersByTimeAsync(0));
  expect(screen.getByText("No destinations are configured.")).toBeTruthy();
});

it("opens the selected cause with the original snapshot timestamp", async () => {
  vi.useFakeTimers();
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  vi.spyOn(apiClient, "getDestinationActivity").mockResolvedValue(snapshot({
    ...empty, failures: [{ cause: "http_503", count: 2, last_at: timestamp }],
  }));
  const select = vi.fn();
  render(<DestinationActivity onFilter={select} />);
  await act(() => vi.advanceTimersByTimeAsync(0));
  fireEvent.click(screen.getByRole("button", { name: "View fulfillment HTTP 503 failures (2)" }));
  expect(select).toHaveBeenCalledWith({ destination: "fulfillment", kind: "failure", cause: "http_503", sampledAt: timestamp });
  fireEvent.click(screen.getByRole("button", { name: "View fulfillment backlog (0)" }));
  expect(select).toHaveBeenLastCalledWith({ destination: "fulfillment", kind: "backlog" });
});

it("shares a custom range with the report and failure links and clears stale results", async () => {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  vi.spyOn(apiClient, "getDestinationActivity").mockImplementation(async (_, minutes = 5) => ({
    ...snapshot({ ...empty, failures: [{ cause: "http_503", count: 2, last_at: timestamp }] }),
    window_seconds: minutes * 60,
  }));
  const explain = vi.spyOn(apiClient, "explainIncident").mockResolvedValue({
    source: "rules", sampled_at: timestamp, sample_size: 0, findings: [], uncertainty: "",
  });
  const select = vi.fn();
  render(<DestinationActivity onFilter={select} onAttempt={vi.fn()} />);
  fireEvent.change(screen.getByLabelText("Time range"), { target: { value: "custom" } });
  fireEvent.change(screen.getByRole("spinbutton"), { target: { value: "37" } });
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  fireEvent.click(await screen.findByRole("button", { name: "View fulfillment HTTP 503 failures (2)" }));
  expect(select).toHaveBeenCalledWith(expect.objectContaining({ minutes: 37, sampledAt: timestamp }));
  fireEvent.click(screen.getByRole("button", { name: "Explain incident" }));
  expect(await screen.findByText("No completed attempts in the last 37 minutes.")).toBeTruthy();
  expect(explain).toHaveBeenCalledWith(expect.any(AbortSignal), 37);
  fireEvent.change(screen.getByLabelText("Time range"), { target: { value: "60" } });
  expect(screen.queryByText("What happened")).toBeNull();
  expect(await screen.findByText(/last 60 minutes/)).toBeTruthy();
});
