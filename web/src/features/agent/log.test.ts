import { describe, expect, it } from "vitest";
import type { AgentEvent } from "@/api/client";
import { deriveRun, mergeLog, sseParser } from "./log";

const ev = (seq: number, type: AgentEvent["type"], data: object): AgentEvent => ({ seq, type, data: data as Record<string, unknown>, at: "" });
const proposal = { proposal_id: "p1", destructive: false, requests: [] };

describe("sse parser", () => {
  it("handles events split across chunks, comments and multi-line data", () => {
    const feed = sseParser();
    expect(feed("id: 1\nevent: assistant\ndata: {\"a\"")).toEqual([]);
    expect(feed(":1}\n\n: keepalive\n\nid: 2\ndata: x\ndata: y\n\n")).toEqual([
      { id: "1", event: "assistant", data: '{"a":1}' },
      { id: "2", event: undefined, data: "x\ny" },
    ]);
  });
});

describe("run state from the log", () => {
  it("a proposal is pending until a decision for that proposal arrives", () => {
    const log = [ev(1, "user_message", {}), ev(2, "approval_required", proposal)];
    expect(deriveRun(log).pending?.proposal_id).toBe("p1");
    expect(deriveRun([...log, ev(3, "decision", { proposal_id: "p1", decision: "denied" })]).pending).toBeUndefined();
  });

  it("an interruption supersedes the prompt", () => {
    const log = [ev(1, "approval_required", proposal), ev(2, "superseded", { proposal_id: "p1" })];
    expect(deriveRun(log).pending).toBeUndefined();
  });

  it("a decision for another proposal does not clear the current one", () => {
    const log = [ev(1, "approval_required", proposal), ev(2, "decision", { proposal_id: "old" })];
    expect(deriveRun(log).pending?.proposal_id).toBe("p1");
  });

  it("replayed events after a reconnect are merged once, in order", () => {
    const a = [ev(1, "assistant", {}), ev(2, "assistant", {})];
    const merged = mergeLog(a, [ev(2, "assistant", {}), ev(4, "final", {}), ev(3, "status", { status: "completed" })]);
    expect(merged.map((e) => e.seq)).toEqual([1, 2, 3, 4]);
    expect(deriveRun(merged)).toMatchObject({ finished: true, status: "completed", lastSeq: 4 });
  });

  it("counts only successful writes as applied", () => {
    const log = [ev(1, "request_result", { status: 200 }), ev(2, "request_result", { status: 409 })];
    expect(deriveRun(log).appliedWrites).toBe(1);
  });
});
