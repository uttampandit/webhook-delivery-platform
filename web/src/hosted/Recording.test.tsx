import { expect, it } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { recording, Recording } from "./Recording";

it("reconciles each window and preserves the replay identity", () => {
  for (const s of ["outage", "timeout", "replay"] as const)
    for (const n of [5, 10, 20]) {
      const { items, rows } = recording(s, n);
      expect(
        items.flatMap((i) => i.history).reduce((sum, b) => sum + b.acknowledged + b.failed_attempts, 0),
      ).toBe(rows.length);
      expect(rows.every((r) => r.effects === 1)).toBe(true);
    }
  const { rows } = recording("replay", 20);
  expect(new Set(rows.map((r) => r.operation)).size).toBe(1);
  expect(rows.map((r) => r.cycle_no)).toEqual([1, 1, 1, 1, 1, 2]);
});
it("filters attempts by time and failure", () => {
  render(<Recording />);
  fireEvent.click(screen.getByText("Retry and replay"));
  fireEvent.click(screen.getByRole("button", { name: /HTTP 503/ }));
  screen.getByText("Attempts · 5 of 6");
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "5" } });
  screen.getByText("Attempts · 2 of 2");
});

it("opens numbered evidence after clearing the selected filter", async () => {
  render(
    <Recording
      rules={{ outage: [{ text: "Recovered", evidence: [{ attempt_id: "outage-fulfillment-2" }] }] }}
    />,
  );
  fireEvent.click(screen.getByText(/Explain incident/));
  fireEvent.click(screen.getByRole("button", { name: /HTTP 503/ }));
  fireEvent.click(screen.getByRole("button", { name: "Show attempt evidence 3" }));
  screen.getByText("Attempts · 3 of 3");
});
