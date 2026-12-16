import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { ReceiverEvidence } from "./ReceiverEvidence";

it("keeps missing records unknown and distinguishes repeats from rejection", () => {
  const view = render(<ReceiverEvidence destination="fulfillment" evidence={null} />);
  expect(screen.getByText(/business effect is unknown/)).toBeTruthy();
  expect(screen.queryByText("0")).toBeNull();
  const protectedCounts = { requests: 2, effects: 1, dedupe_enabled: true, duplicates_suppressed: 1, rejected: 0 };
  view.rerender(<ReceiverEvidence destination="fulfillment" evidence={protectedCounts} />);
  expect(screen.getByText(/kept one business effect/)).toBeTruthy();
  expect(screen.getByText("on")).toBeTruthy();
  view.rerender(<ReceiverEvidence destination="fulfillment" evidence={{
    ...protectedCounts, effects: 2, duplicates_suppressed: 0, dedupe_enabled: false,
  }} />);
  expect(screen.getByText(/applied this operation more than once/)).toBeTruthy();
  expect(screen.getByText("off")).toBeTruthy();
  view.rerender(<ReceiverEvidence destination="fulfillment" evidence={{
    ...protectedCounts, effects: 0, rejected: 2, duplicates_suppressed: 0,
  }} />);
  expect(screen.getByText("Requests rejected").nextElementSibling?.textContent).toBe("2");
  expect(screen.getByText("Duplicates suppressed").nextElementSibling?.textContent).toBe("0");
  expect(screen.queryByText(/more than once|kept one/)).toBeNull();
});
