import { render, screen, fireEvent } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Drills } from "./Drills";

it("retains one operation key through a lost response and page refresh", async () => {
  const keys: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_path: string, init: RequestInit) => {
      if (init.method !== "POST") return Response.json([]);
      keys.push(new Headers(init.headers).get("Idempotency-Key") ?? "");
      if (keys.length === 1) throw Error();
      return new Response(null, { status: 204 });
    }),
  );
  try {
    const page = render(<Drills csrf="nonce" />);
    fireEvent.click(screen.getByText("Lose one response"));
    await screen.findByText(/Confirmation unavailable/);
    page.unmount();
    render(<Drills csrf="new-nonce" />);
    fireEvent.click(screen.getByText(/Retry same request/));
    await screen.findByText(/Request accepted/);
    expect(keys[0]).toMatch(/^[0-9a-f]{32}$/);
    expect(keys[1]).toBe(keys[0]);
  } finally {
    vi.unstubAllGlobals();
    sessionStorage.clear();
  }
});
