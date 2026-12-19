import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, it, expect, vi } from "vitest";
import { Investigations } from "./Investigations";
import { session } from "./auth/memorySession";

const time = "2026-12-19T10:00:00Z";
const page = {
  Sources: [
    { Repository: "uttampandit/webhook-delivery-platform", Branch: "main", File: "verify.yml" },
    { Repository: "moby/moby", Branch: "master", File: "buildkit.yml" },
  ],
  CI: { LastComplete: time, Gap: "partial_page" },
  Status: { LastComplete: time, Gap: "" },
  CIState: "partial",
  StatusState: "stale",
  Items: [{ RunID: 44, Attempt: 1, Updated: time, Complete: true, Outcome: "failure" }],
  Next: "",
};
const attempt = {
  RunID: 44,
  Attempt: 1,
  Outcome: "failure",
  LatestAttempt: 2,
  LatestOutcome: "success",
  OtherRepositories: 1,
  Rules: "ci-overlap-v1",
  Assessment: "insufficient data",
  Reason: "Check coverage.",
  Link: "javascript:alert(1)",
  Windows: [],
  Evidence: [
    {
      Window: {
        JobID: 1,
        Step: 1,
        Label: "checkout",
        Dependency: "GitHub",
        Timing: "step",
        Start: time,
        End: time,
      },
      Incident: {
        Title: "<script>alert(1)</script>",
        ID: "abc",
        Link: "https://invalid.example",
        Updates: [],
      },
      Seconds: 1,
      Reason: "Unknown component",
      Assessment: "possible",
      Start: time,
      End: time,
    },
  ],
};
afterEach(() => {
  session.logout(null);
  vi.unstubAllGlobals();
});
it("recovers, renders untrusted text safely, and changes source by keyboard", async () => {
  const user = userEvent.setup();
  session.login("fixture");
  const request = vi
    .fn()
    .mockResolvedValueOnce(new Response("", { status: 503 }))
    .mockImplementation(async (path: string) =>
      Response.json(
        path.includes("investigation") ? attempt : path.includes("moby") ? { ...page, Items: [] } : page,
      ),
    );
  vi.stubGlobal("fetch", request);
  const { container, unmount } = render(<Investigations />);
  await user.click(await screen.findByRole("button", { name: "Retry" }));
  expect(await screen.findByText("<script>alert(1)</script>")).toBeTruthy();
  expect(container.querySelector("script,a")).toBeNull();
  expect(screen.getByText("Workflow · partial")).toBeTruthy();
  expect(screen.getByText("GitHub Status · stale")).toBeTruthy();
  expect(screen.getByText(/Later attempt 2/)).toBeTruthy();
  const selector = screen.getByLabelText("Workflow");
  selector.focus();
  await user.selectOptions(selector, "moby/moby");
  expect(await screen.findByText(/Waiting for workflow attempts/)).toBeTruthy();
  expect(screen.queryByText(/Later attempt 2/)).toBeNull();
  unmount();
});
it("cancels an outstanding request when leaving the view", async () => {
  session.login("fixture");
  let signal: AbortSignal | undefined;
  vi.stubGlobal(
    "fetch",
    vi.fn((_url: string, init: RequestInit) => {
      signal = init.signal ?? undefined;
      return new Promise(() => {});
    }),
  );
  const { unmount } = render(<Investigations />);
  await waitFor(() => expect(signal).toBeDefined());
  unmount();
  expect(signal?.aborted).toBe(true);
});
