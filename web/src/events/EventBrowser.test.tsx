import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { EventDetailDto, EventListItemDto } from "../api/dto";
import App from "../App";
import { session } from "../auth/memorySession";
import { EventBrowser } from "./EventBrowser";
import { IncidentExplanation } from "./IncidentExplanation";
import { apiClient } from "../api/apiClient";

const sharedTime = "2026-11-12T10:00:00.000Z";
const id9 = "90000000-0000-4000-8000-000000000009";
const id8 = "80000000-0000-4000-8000-000000000008";
const id7 = "70000000-0000-4000-8000-000000000007";
const idA = "a0000000-0000-4000-8000-000000000004";

function listItem(id: string, status = "pending", uncertain = false): EventListItemDto {
  return {
    id,
    type: "order.confirmed",
    created_at: sharedTime,
    deliveries: [
      {
        id: `d-${id}`,
        destination_code: "fulfillment",
        status,
        has_unconfirmed_attempts: uncertain,
      },
    ],
  };
}

function batchIds(path: string): string[] {
  return new URLSearchParams(path.split("?")[1]).get("ids")?.split(",") ?? [];
}

function listPage(items: EventListItemDto[], nextCursor: string | null) {
  return { items, next_cursor: nextCursor };
}

function detailFixture(): EventDetailDto {
  const payloadText = '<img src=x onerror="alert(1)"><script>run()</script>';
  return {
    id: id9,
    type: "order.confirmed",
    created_at: sharedTime,
    payload: { note: payloadText, quantity: 1 },
    deliveries: [
      {
        id: "delivery-fulfillment",
        operation_id: "operation-fulfillment-stable-id",
        destination_code: "fulfillment",
        status: "succeeded",
        cycle_no: 1,
        cycle_attempt_count: 2,
        lifetime_attempt_count: 2,
        max_attempts: 5,
        next_attempt_at: null,
        lease_until: null,
        confirmed_at: "2026-11-12T10:02:00.000Z",
        terminal_reason: null,
        has_unconfirmed_attempts: true,
        attempts: [
          {
            id: "attempt-1",
            attempt_no: 1,
            cycle_no: 1,
            cycle_attempt_no: 1,
            outcome: "unconfirmed",
            started_at: "2026-11-12T10:00:01.000Z",
            finished_at: "2026-11-12T10:00:03.000Z",
            http_status: null,
            error_code: "network_error",
            duration_ms: 2_000,
            retry_delay_ms: 1_000,
          },
          {
            id: "attempt-2",
            attempt_no: 2,
            cycle_no: 1,
            cycle_attempt_no: 2,
            outcome: "acknowledged",
            started_at: "2026-11-12T10:02:00.000Z",
            finished_at: "2026-11-12T10:02:01.000Z",
            http_status: 204,
            error_code: null,
            duration_ms: 1_000,
            retry_delay_ms: null,
          },
        ],
        replays: [
          {
            id: "replay-1",
            from_cycle: 1,
            to_cycle: 2,
            actor: "local-operator",
            created_at: "2026-11-12T10:01:00.000Z",
          },
        ],
      },
      {
        id: "delivery-notification",
        operation_id: "operation-notification-stable-id",
        destination_code: "notification",
        status: "dead",
        cycle_no: 1,
        cycle_attempt_count: 1,
        lifetime_attempt_count: 1,
        max_attempts: 5,
        next_attempt_at: null,
        lease_until: null,
        confirmed_at: null,
        terminal_reason: "attempts_exhausted",
        has_unconfirmed_attempts: false,
        attempts: [
          {
            id: "attempt-3",
            attempt_no: 1,
            cycle_no: 1,
            cycle_attempt_no: 1,
            outcome: "http_failure",
            started_at: "2026-11-12T10:00:02.000Z",
            finished_at: "2026-11-12T10:00:04.000Z",
            http_status: 503,
            error_code: "http_failure",
            duration_ms: 2_000,
            retry_delay_ms: null,
          },
        ],
        replays: [],
      },
    ],
  };
}

function setVisible(): void {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    value: "visible",
  });
}

describe("EventBrowser", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    setVisible();
    session.login("event-test-token");
  });

  afterEach(() => {
    cleanup();
    session.logout(null);
    vi.unstubAllGlobals();
    vi.clearAllTimers();
    vi.useRealTimers();
  });

  it("keeps equal-timestamp cursor pages stable and offers a deliberate refresh for new events", async () => {
    const initial = [listItem(id9), listItem(id8)];
    const updated = [listItem(idA), listItem(id9, "succeeded", true), listItem(id8)];
    const fetchMock = vi.fn((input: RequestInfo | URL, _init?: RequestInit) => {
      const path = String(input);
      if (path.includes("?ids=")) {
        return Promise.resolve(new Response(JSON.stringify(listPage([listItem(id7)], null)), { status: 200 }));
      }
      if (path.includes("cursor=")) {
        return Promise.resolve(new Response(JSON.stringify(listPage([listItem(id7)], null)), { status: 200 }));
      }
      if (fetchMock.mock.calls.length === 3) {
        return Promise.resolve(new Response(JSON.stringify(listPage(updated, "next-new")), { status: 200 }));
      }
      return Promise.resolve(new Response(JSON.stringify(listPage(initial, "cursor-page-1")), { status: 200 }));
    });
    vi.stubGlobal(
      "fetch",
      fetchMock,
    );
    render(<EventBrowser />);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByRole("button", { name: new RegExp(`…${id9.slice(0, 8)}$`) })).toBeTruthy();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Load older events" }));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.getByRole("button", { name: new RegExp(`…${id7.slice(0, 8)}$`) })).toBeTruthy();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000);
    });
    expect(screen.getByText("New events are available. The current page order is unchanged.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: new RegExp(`…${idA.slice(0, 8)}$`) })).toBeNull();
    const beforeRefresh = screen.getAllByRole("button", { name: /order\.confirmed/ });
    expect(beforeRefresh.map((button) => button.querySelector("code")?.textContent)).toEqual([
      `…${id9.slice(0, 8)}`,
      `…${id8.slice(0, 8)}`,
      `…${id7.slice(0, 8)}`,
    ]);
    expect(screen.getByText("Earlier effect uncertain")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Show new events" }));
    const afterRefresh = screen.getAllByRole("button", { name: /order\.confirmed/ });
    expect(afterRefresh.map((button) => button.querySelector("code")?.textContent)).toEqual([
      `…${idA.slice(0, 8)}`,
      `…${id9.slice(0, 8)}`,
      `…${id8.slice(0, 8)}`,
    ]);
    expect(fetchMock).toHaveBeenCalledWith(
      "/v1/events?limit=20&cursor=cursor-page-1",
      expect.any(Object),
    );
    const olderRequest = fetchMock.mock.calls.find(([path]) => String(path).includes("cursor="))?.[1];
    expect(new Headers(olderRequest?.headers).get("Authorization")).toBe("Bearer event-test-token");
  });

  it("shows delivery history and uncertainty with escaped payload text", async () => {
    const page = listPage([listItem(id9, "succeeded", true)], null);
    const detail = detailFixture();
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const path = String(input);
        const body = path.includes("/v1/events/") ? detail : page;
        return Promise.resolve(new Response(JSON.stringify(body), { status: 200 }));
      }),
    );
    render(<EventBrowser />);
    expect(screen.getByText("Loading events…")).toBeTruthy();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    fireEvent.click(screen.getByRole("button", { name: new RegExp(`…${id9.slice(0, 8)}$`) }));
    expect(screen.getByText("Loading event details…")).toBeTruthy();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });

    expect(screen.getByText("Acknowledged — receiver returned 2xx")).toBeTruthy();
    expect(screen.getByText("HTTP failure — receiver effect is unknown")).toBeTruthy();
    expect(screen.getByText("Replay opened cycle 2")).toBeTruthy();
    expect(screen.getByText("Has unconfirmed attempts — effect may have occurred")).toBeTruthy();
    expect(screen.getByText(/A receiver may apply an operation before a response is lost/)).toBeTruthy();
    expect(screen.getByText("operation-fulfillment-stable-id")).toBeTruthy();
    expect(
      screen.getByText((_, node) => node?.textContent === "Terminal reason: attempts_exhausted"),
    ).toBeTruthy();

    const payloadNode = document.querySelector(".payload-code");
    expect(payloadNode?.textContent).toContain("<img src=x onerror=");
    expect(payloadNode?.textContent).toContain("<script>run()</script>");
    expect(payloadNode?.querySelector("img")).toBeNull();
    expect(payloadNode?.querySelector("script")).toBeNull();
  });

  it.each([
    ["2026-11-12T10:01:00.123900Z", "within the same millisecond"],
    ["2026-11-12T10:01:00.1231Z", "with an exact timestamp tie"],
  ])("places a replay before its first attempt %s (%s)", async (attemptStart) => {
    const detail = detailFixture();
    const delivery = detail.deliveries[0];
    delivery.cycle_no = 2;
    delivery.cycle_attempt_count = 1;
    delivery.attempts[0].started_at = "2026-11-12T10:01:00.123100Z";
    delivery.attempts[1].cycle_no = 2;
    delivery.attempts[1].cycle_attempt_no = 1;
    delivery.attempts[1].started_at = attemptStart;
    delivery.replays[0].created_at = "2026-11-12T10:01:00.123100Z";
    const page = listPage([listItem(id9, "succeeded", true)], null);
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const body = String(input).startsWith("/v1/events/") ? detail : page;
      return Promise.resolve(new Response(JSON.stringify(body), { status: 200 }));
    }));

    render(<EventBrowser />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    fireEvent.click(screen.getByRole("button", { name: /order\.confirmed/ }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });

    const timeline = screen.getByRole("list", { name: "fulfillment attempt and replay timeline" });
    expect([...timeline.querySelectorAll("strong")].map((label) => label.textContent)).toEqual([
      "Attempt 1 · cycle 1, try 1",
      "Replay opened cycle 2",
      "Attempt 2 · cycle 2, try 1",
    ]);
  });

  it("refreshes event details after replay returns 409", async () => {
    const page = listPage([listItem(id9)], null);
    const staleDetail = detailFixture();
    const currentDetail: EventDetailDto = {
      ...staleDetail,
      deliveries: staleDetail.deliveries.map((delivery) =>
        delivery.id === "delivery-notification"
          ? {
              ...delivery,
              status: "pending",
              cycle_no: 2,
              cycle_attempt_count: 0,
              terminal_reason: null,
            }
          : delivery,
      ),
    };
    let detailRequestCount = 0;
    const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input);
      if (path === "/v1/events?limit=20") {
        return Promise.resolve(new Response(JSON.stringify(page), { status: 200 }));
      }
      if (path === "/v1/deliveries/delivery-notification/replay") {
        return Promise.resolve(new Response("{}", { status: 409 }));
      }
      if (path.startsWith("/v1/events/")) {
        detailRequestCount += 1;
        const result = detailRequestCount === 1 ? staleDetail : currentDetail;
        return Promise.resolve(new Response(JSON.stringify(result), { status: 200 }));
      }
      throw new Error(`Unexpected request ${path} ${init?.method ?? "GET"}`);
    });
    vi.stubGlobal("fetch", fetchMock);
    render(<EventBrowser destinations={[]} />);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    fireEvent.click(screen.getByRole("button", { name: new RegExp(`…${id9.slice(0, 8)}$`) }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByRole("button", { name: "Replay delivery" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Replay delivery" }));
    await act(async () => {
      for (let index = 0; index < 8; index += 1) await Promise.resolve();
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "/v1/deliveries/delivery-notification/replay",
      expect.objectContaining({ method: "POST", body: "{}" }),
    );
    expect(detailRequestCount).toBe(2);
    expect(
      document.querySelector('[aria-labelledby="delivery-delivery-notification"]')?.textContent,
    ).toContain("Pending");
    expect(screen.queryByRole("button", { name: /Replay/ })).toBeNull();
    expect(screen.queryByText(/Replay scheduled for cycle/)).toBeNull();
  });

  it("shows an explicit empty state and generic network error without fixture fallback", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn()
        .mockResolvedValueOnce(new Response(JSON.stringify(listPage([], null)), { status: 200 })),
    );
    const { unmount } = render(<EventBrowser />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByText("No events have been accepted yet.")).toBeTruthy();

    unmount();
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("raw connection stack")));
    render(<EventBrowser />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByRole("alert").textContent).toBe(
      "The API is unavailable. Check the local server and try again.",
    );
    expect(screen.queryByText(/raw connection stack|internal stack secret/)).toBeNull();
  });
  it("refreshes older and displaced rows without changing their order or paging cursor", async () => {
    let changed = false;
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      const path = String(input);
      let value: unknown;
      if (path.includes("?ids=")) {
        value = listPage(batchIds(path).map((id) => listItem(id, "succeeded", true)), null);
      } else if (path.includes("cursor=")) {
        value = listPage([listItem(id7)], "older-next");
      } else {
        value = changed ? listPage([listItem(idA, "succeeded")], "new-head-cursor") : listPage([listItem(id9)], "initial-cursor");
      }
      return Promise.resolve(new Response(JSON.stringify(value), { status: 200 }));
    });
    vi.stubGlobal("fetch", fetchMock);
    render(<EventBrowser />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Load older events" })); });
    expect(screen.getAllByText("fulfillment: Pending")).toHaveLength(2);
    changed = true;
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(screen.queryAllByText("fulfillment: Pending")).toHaveLength(0);
    expect(screen.getAllByText("fulfillment: Acknowledged")).toHaveLength(2);
    expect(screen.getAllByText("Earlier effect uncertain")).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: /order\.confirmed/ }).map((button) => button.querySelector("code")?.textContent)).toEqual([
      `…${id9.slice(0, 8)}`,
      `…${id7.slice(0, 8)}`,
    ]);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Load older events" })); });
    expect(fetchMock).toHaveBeenCalledWith("/v1/events?limit=20&cursor=older-next", expect.any(Object));
  });

  it("keeps fresh data available when an older event is missing from a batch", async () => {
    let hasNewEvent = false;
    let failOlderDetail = true;
    let failBatch = false;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input);
      if (path.includes("?ids=") && failBatch) return new Response("{}", { status: 503 });
      const body = path.includes("?ids=")
        ? listPage(batchIds(path).filter(id => id !== id9 || !failOlderDetail).map(id => listItem(id, "succeeded")), null)
        : path.includes("cursor=")
          ? listPage([listItem(id7)], null)
          : hasNewEvent
            ? listPage([listItem(idA, "succeeded")], "new-cursor")
            : listPage([listItem(id9)], "older-cursor");
      return new Response(JSON.stringify(body));
    }));
    render(<EventBrowser />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Load older events" })); });

    hasNewEvent = true;
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(screen.getByRole("button", { name: "Show new events" })).toBeTruthy();
    expect(screen.getByText(/Some older delivery statuses could not be refreshed/)).toBeTruthy();
    expect(screen.getByText("fulfillment: Pending")).toBeTruthy();
    expect(screen.getByText("fulfillment: Acknowledged")).toBeTruthy();

    failOlderDetail = false;
    failBatch = true;
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(screen.getByText(/Some older delivery statuses could not be refreshed/)).toBeTruthy();
    expect(screen.getByText("fulfillment: Acknowledged")).toBeTruthy();
    failBatch = false;
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(screen.queryByText(/Some older delivery statuses could not be refreshed/)).toBeNull();
    expect(screen.getAllByText("fulfillment: Acknowledged")).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "Show new events" }));
    expect(screen.getByRole("button", { name: new RegExp(`…${idA.slice(0, 8)}$`) })).toBeTruthy();
  });

  it("names an event button from its visible text and restores its keyboard focus", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const body = String(input).startsWith("/v1/events/")
        ? detailFixture()
        : listPage([listItem(id9)], null);
      return new Response(JSON.stringify(body));
    }));
    render(<EventBrowser />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });

    const visibleTime = new Date(sharedTime).toLocaleString();
    const trigger = screen.getByRole("button", {
      name: (name) => name.includes("order.confirmed") && name.includes(visibleTime) && name.endsWith("…90000000"),
    });
    trigger.focus();
    fireEvent.click(trigger);
    expect(document.activeElement).toBe(screen.getByRole("region", { name: "Event details" }));
    const back = screen.getByRole("button", { name: /Back to events/ });
    back.focus();
    fireEvent.click(back);
    expect(document.activeElement).toBe(trigger);
  });

  it("bounds older-row refresh concurrency and cancels pending reads on unmount", async () => {
    const olderIds = Array.from({ length: 101 }, (_, index) => `older-event-${index}`);
    const pending: { signal: AbortSignal; resolve: () => void }[] = [];
    let listRequests = 0;
    const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input);
      if (path.includes("?ids=")) {
        const ids = batchIds(path);
        return new Promise<Response>((resolve, reject) => {
          const signal = init?.signal as AbortSignal;
          signal.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")), { once: true });
          pending.push({ signal, resolve: () => resolve(new Response(JSON.stringify(listPage(ids.map(id => listItem(id, "succeeded")), null)), { status: 200 })) });
        });
      }
      listRequests += 1;
      const body = path.includes("cursor=")
        ? listPage(olderIds.map((id) => listItem(id)), null)
        : listPage([listItem(id9)], "older-cursor");
      return Promise.resolve(new Response(JSON.stringify(body), { status: 200 }));
    });
    vi.stubGlobal("fetch", fetchMock);
    const { unmount } = render(<EventBrowser />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Load older events" })); });
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(pending).toHaveLength(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(2_000); });
    expect(listRequests).toBe(3);
    expect(pending).toHaveLength(1);
    await act(async () => { for (const request of pending.slice(0, 1)) request.resolve(); });
    expect(pending).toHaveLength(2);
    const batches = fetchMock.mock.calls.map(([path]) => batchIds(String(path))).filter(ids => ids.length);
    expect(batches).toEqual([olderIds.slice(0, 100), olderIds.slice(100)]);
    expect(fetchMock.mock.calls.some(([path]) => String(path).startsWith("/v1/events/"))).toBe(false);
    unmount();
    expect(pending.slice(1).every((request) => request.signal.aborted)).toBe(true);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(vi.getTimerCount()).toBe(0);
  });

});

it.each([
  ["http_429", "sending rate", false],
  ["unconfirmed_lease_expired", "worker logs", true],
  ["unconfirmed_timeout", "slow response", true],
  ["unconfirmed", "recorded the request", true],
  ["acknowledged", "", false],
] as const)("grounds operator checks in %s evidence even with a later success", async (cause, hint, risk) => {
  const first = { event_id: id9, attempt_id: "first", destination: "fulfillment",
    attempt_no: 1, cause, finished_at: sharedTime };
  const second = { ...first, attempt_id: "second", attempt_no: 2, cause: "acknowledged",
    finished_at: "2026-11-12T10:00:01.000Z" };
  const explain = vi.spyOn(apiClient, "explainIncident").mockResolvedValue({
    source: "ollama", sampled_at: second.finished_at, sample_size: 2, uncertainty: "",
    findings: [{ text: "Recorded attempts.", evidence: [second, first] }],
  });
  try {
    render(<IncidentExplanation onAttempt={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Explain incident" }));
    await screen.findByText("What happened");
    if (hint) expect(screen.getByText(new RegExp(hint))).toBeTruthy();
    else expect(screen.queryByText("What to check next")).toBeNull();
    expect(Boolean(screen.queryByText(/Before replaying/))).toBe(risk);
  } finally {
    explain.mockRestore();
  }
});

it("compares the cited outcomes for the same delivery and excludes unrelated responses", async () => {
  const earlier = {
    event_id: id9, attempt_id: "earlier", destination: "fulfillment",
    attempt_no: 1, cause: "http_503", finished_at: sharedTime,
  };
  const later = {
    ...earlier, attempt_id: "later", attempt_no: 2,
    cause: "acknowledged", finished_at: "2026-11-12T10:00:05.000Z",
  };
  const explain = vi.spyOn(apiClient, "explainIncident").mockResolvedValue({
    source: "ollama", sampled_at: later.finished_at, sample_size: 5, uncertainty: "",
    findings: [
      { text: "Fulfillment reported being unavailable.", evidence: [earlier] },
      { text: "Later responses were recorded.", evidence: [
        { ...later, attempt_id: "another-service", destination: "notification" },
        { ...later, attempt_id: "another-event", event_id: id8 },
        { ...later, attempt_id: "too-soon", finished_at: "2026-11-12T09:59:59.000Z" },
        later,
      ] },
    ],
  });
  try {
    const onAttempt = vi.fn();
    render(<IncidentExplanation onAttempt={onAttempt} />);
    fireEvent.click(screen.getByRole("button", { name: "Explain incident" }));
    const title = await screen.findByRole("heading", { name: "What changed on a later attempt" });
    const comparison = within(title.parentElement!);
    expect(screen.getByText(/backlog cleared/)).toBeTruthy();
    expect(screen.getByText(/No manual retry is indicated/)).toBeTruthy();
    expect(comparison.getByText("5 s later")).toBeTruthy();
    const links = comparison.getAllByRole("link");
    expect(links).toHaveLength(2);
    expect(links[0].textContent).toContain("HTTP 503 · attempt 1");
    expect(links[1].textContent).toContain("Acknowledged · attempt 2");
    fireEvent.click(links[1]);
    expect(onAttempt).toHaveBeenCalledWith(later, links[1]);
  } finally {
    explain.mockRestore();
  }
});

it.each(["openai", "ollama"])("requests a %s explanation only on click and opens the cited attempt", async (source) => {
  session.logout(null);
  const detail = detailFixture();
  const attemptId = "f0000000-0000-4000-8000-000000000001";
  detail.deliveries[0].attempts[0].id = attemptId;
  const explainPath = "/v1/destinations/activity/explanation";
  const evidence = {
    event_id: detail.id, attempt_id: detail.deliveries[0].attempts[0].id,
    destination: "fulfillment", attempt_no: 1, cause: "unconfirmed", finished_at: sharedTime,
  };
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    switch (String(input)) {
      case "/v1/destinations":
        return Response.json({ items: [{ id: "fulfillment", code: "fulfillment" }] });
      case "/v1/destinations/activity":
        return Response.json({ sampled_at: sharedTime, window_seconds: 300, items: [] });
      case explainPath:
        expect(init?.method).toBe("POST");
        expect(new Headers(init?.headers).get("Authorization")).toBe("Bearer incident-operator");
        return Response.json({
          source, sampled_at: sharedTime, sample_size: 1,
          findings: [{
            text: source === "ollama"
              ? "The sender recorded an unconfirmed attempt. The receiver outcome is unknown."
              : "The sender recorded an unconfirmed attempt.",
            evidence: [evidence],
          }],
          uncertainty: "The receiver outcome is unknown.",
        });
      case `/v1/events/${detail.id}`:
        return Response.json(detail);
      default:
        return Response.json(listPage([], null));
    }
  });
  vi.stubGlobal("fetch", fetchMock);
  render(<App />);
  fireEvent.change(screen.getByLabelText("API token"), { target: { value: "incident-operator" } });
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "Connect" })));
  expect(fetchMock.mock.calls.some(([path]) => path === explainPath)).toBe(false);
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "Explain incident" })));
  expect(fetchMock.mock.calls.filter(([path]) => path === explainPath)).toHaveLength(1);
  expect(screen.getByRole("heading", { name: "What happened" })).toBeTruthy();
  expect(screen.getByText(/receiver outcome is unknown\./)).toBeTruthy();
  expect(Boolean(screen.queryByText(/Generated locally with Ollama/))).toBe(source === "ollama");
  const evidenceDisclosure = screen.getByText("View delivery attempts (1)");
  expect(evidenceDisclosure.closest("details")?.open).toBe(false);
  const citation = screen.getByText("[1]", { exact: true, selector: "a" });
  const href = `/?event=${detail.id}&attempt=${attemptId}`;
  expect(citation.getAttribute("href")).toBe(href);
  await act(async () => fireEvent.click(citation));
  await waitFor(() => expect(document.activeElement?.id).toBe(`attempt-${attemptId}`));
  await act(async () => fireEvent.click(screen.getByRole("button", { name: /Back to events/ })));
  expect(document.activeElement).toBe(citation);
  fireEvent.click(evidenceDisclosure);
  expect(evidenceDisclosure.closest("details")?.open).toBe(true);
  expect(screen.getAllByRole("link", { name: /Citation 1.*fulfillment.*attempt 1.*event/ })).toHaveLength(2);

  const priorURL = window.location.href;
  window.history.replaceState(null, "", href);
  try {
    cleanup();
    session.logout(null);
    render(<App />);
    fireEvent.change(screen.getByLabelText("API token"), { target: { value: "incident-operator" } });
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Connect" })));
    await waitFor(() => expect(document.activeElement?.id).toBe(`attempt-${attemptId}`));
  } finally {
    window.history.replaceState(null, "", priorURL);
  }
});

it("counts a delivery once and checks its latest problem even after a previous success", async () => {
  const issue = { event_id: id9, attempt_id: "first", destination: "fulfillment",
    attempt_no: 1, cause: "http_503", finished_at: sharedTime };
  const reply = { ...issue, attempt_id: "reply", attempt_no: 2,
    cause: "acknowledged", finished_at: "2026-11-12T10:00:02Z" };
  const latest = { ...issue, attempt_id: "latest", attempt_no: 3, finished_at: "2026-11-12T10:00:03Z" };
  const explain = vi.spyOn(apiClient, "explainIncident").mockResolvedValue({
    source: "rules", sampled_at: latest.finished_at, sample_size: 5, uncertainty: "",
    findings: [{ text: "Mixed responses.", evidence: [latest, issue, reply, latest,
      { ...issue, event_id: id8, attempt_id: "other" },
      { ...reply, event_id: id8, attempt_id: "other-reply" }] }],
  });
  try {
    const onAttempt = vi.fn();
    render(<IncidentExplanation onAttempt={onAttempt} />);
    fireEvent.click(screen.getByRole("button", { name: "Explain incident" }));
    const section = within((await screen.findByText("Is any action required?")).parentElement!);
    expect(screen.getByText("Check fulfillment before retrying")).toBeTruthy();
    expect(screen.getByText(/Of 2 affected deliveries cited, 1 received/)).toBeTruthy();
    expect(section.getByText(/1 of 2 affected deliveries/)).toBeTruthy();
    expect(section.getByText(/If a retry is scheduled/)).toBeTruthy();
    const link = section.getByRole("link");
    fireEvent.click(link);
    expect(onAttempt).toHaveBeenCalledWith(latest, link);
  } finally {
    explain.mockRestore();
  }
});

it.each([
  ["succeeded", "No manual retry is indicated"],
  ["pending", "Let the worker finish"],
  ["dead", "Check the stopped deliveries"],
])("uses the %s delivery snapshot even when only a failure is cited", async (delivery_status, advice) => {
  const attempt = { event_id: id9, attempt_id: "first", destination: "fulfillment",
    attempt_no: 1, cause: "http_503", finished_at: sharedTime, delivery_status };
  const explain = vi.spyOn(apiClient, "explainIncident").mockResolvedValue({
    source: "ollama", sampled_at: sharedTime, sample_size: 1, uncertainty: "",
    findings: [{ text: "Fulfillment returned 503.", evidence: [attempt] }],
  });
  try {
    render(<IncidentExplanation onAttempt={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Explain incident" }));
    expect(await screen.findByText(new RegExp(advice))).toBeTruthy();
    expect(screen.queryByText(/outside this sample/)).toBeNull();
  } finally {
    explain.mockRestore();
  }
});

it("announces a long analysis and clears the reminder after a failed request", async () => {
  vi.useFakeTimers();
  let fail = () => {};
  const explain = vi.spyOn(apiClient, "explainIncident").mockImplementation(() =>
    new Promise((_, reject) => { fail = () => reject(new Error("offline")); }));
  try {
    render(<IncidentExplanation onAttempt={vi.fn()} />);
    const button = screen.getByRole("button", { name: "Explain incident" });
    fireEvent.click(button);
    expect(button.textContent).toContain("Analyzing incident…");
    expect(button.hasAttribute("disabled")).toBe(true);
    act(() => { vi.advanceTimersByTime(10000); });
    expect(screen.getByRole("status").textContent).toBe("Still analyzing…");
    await act(async () => fail());
    expect(screen.getByRole("status").textContent).toBe("");
    expect(button.textContent).toContain("Explain incident");
    expect(button.hasAttribute("disabled")).toBe(false);
  } finally {
    explain.mockRestore();
    vi.useRealTimers();
  }
});

it("validates an exact global ID, identifies the matching destination, and clears the search", async () => {
  const lookup = vi.fn();
  const clear = vi.fn();
  const item = listItem(id9);
  item.deliveries[0].id = idA;
  const read = vi.spyOn(apiClient, "getEvents").mockResolvedValue(listPage([item], null));
  try {
    const view = render(<EventBrowser onLookup={lookup} />);
    const input = screen.getByLabelText("Find by event or operation ID");
    fireEvent.change(input, { target: { value: "invalid" } });
    fireEvent.click(screen.getByRole("button", { name: "Search" }));
    expect(screen.getByText(/including the hyphens/)).toBeTruthy();
    expect(lookup).not.toHaveBeenCalled();
    fireEvent.change(input, { target: { value: ` ${idA.toUpperCase()} ` } });
    fireEvent.click(screen.getByRole("button", { name: "Search" }));
    expect(lookup).toHaveBeenCalledWith(idA);
    view.rerender(<EventBrowser key="lookup" filter={{kind: "lookup", id: idA}} onClearFilter={clear} />);
    await screen.findByText("fulfillment operation");
    fireEvent.click(screen.getByRole("button", { name: "Clear filter" }));
    expect(clear).toHaveBeenCalledOnce();
    read.mockResolvedValue(listPage([], null));
    view.rerender(<EventBrowser key="unknown" filter={{kind: "lookup", id: id8}} />);
    await screen.findByText("No event or operation matches this ID.");
  } finally {
    read.mockRestore();
  }
});
