import { beforeEach, describe, expect, it, vi } from "vitest";
import { get, post } from "./client";
import { completionActions, completionClosesSession, dismissTaskCompletions, feedbackOutcomeMessage, feedbackTaskURL, keepPendingOnOpen, type FeedbackQuestion } from "./inbox";

vi.mock("./client", () => ({ get: vi.fn(), post: vi.fn() }));
const message = (id: string) => ({ id, revision: 3 });
beforeEach(() => vi.resetAllMocks());

it("opens a queued question in its Codex terminal without dismissing it", () => {
  const q = { kind: "question", origin: "codex", delivery_mode: "terminal", task_id: 7, project_id: 2, session_id: "agent-1" } as FeedbackQuestion;
  expect(keepPendingOnOpen(q)).toBe(true);
  expect(feedbackTaskURL(q)).toBe("/projects/2/tasks/7?feedback_session=agent-1");
  expect(feedbackTaskURL({ ...q, task_id: 0 })).toBe("/global?feedback_session=agent-1");
  expect(keepPendingOnOpen({ ...q, origin: "observer" })).toBe(true);
  expect(keepPendingOnOpen({ ...q, origin: "observer", kind: "completion" })).toBe(false);
  expect(feedbackOutcomeMessage({ outcome: "already_resolved", question: { ...q, status: "answered" } })).toBe("This question was already answered in Codex.");
});

describe("completion actions", () => {
  const completion = {
    kind: "completion", task_id: 1, status: "pending",
    options: [{ id: "move_to_done", label: "Model wording" }],
  } as FeedbackQuestion;

  it("shows only offered actions with consistent labels", () => {
    expect(completionActions(completion)).toEqual([{ id: "move_to_done", label: "Move to done and close session" }]);
    expect(completionActions({ ...completion, options: [] })).toEqual([]);
    expect(completionActions({ ...completion, options: [{ id: "exit", label: "Old exit action" }] })).toEqual([{ id: "exit", label: "Close session" }]);
    expect(completionActions({ ...completion, task_id: 0 })).toEqual([]);
  });

  it("offers closing Scratchpad and highlights recommendations without hiding other moves", () => {
    const options = [
      { id: "move_to_review", label: "Review" },
      { id: "move_to_done", label: "Done", recommended: true },
      { id: "exit", label: "Exit" },
    ];
    expect(completionActions({ ...completion, options })).toEqual([
      { id: "move_to_review", label: "Move to review and close session" },
      { id: "move_to_done", label: "Move to done and close session (Recommended)" },
      { id: "exit", label: "Close session" },
    ]);
    expect(completionActions({ ...completion, task_id: 0, options })).toEqual([{ id: "exit", label: "Close session" }]);
    const question = { ...completion, status: "answered" as const, reason: "exit" };
    expect(completionClosesSession(question)).toBe(true);
    expect(feedbackOutcomeMessage({ outcome: "accepted", question })).toBe("Message archived. Agent session is closing.");
  });

  it("reports the move and close outcome without claiming terminal delivery", () => {
    for (const [reason, column] of [["move_to_review", "review"], ["move_to_done", "done"]]) {
      const question = { ...completion, status: "answered" as const, reason };
      expect(completionClosesSession(question)).toBe(true);
      expect(feedbackOutcomeMessage({ outcome: "accepted", question })).toBe(`Task moved to ${column}. Message archived and agent session is closing.`);
    }
    expect(completionClosesSession({ ...completion, reason: "" })).toBe(false);
  });
});

describe("opening a task", () => {
  it("uses one task-scoped snapshot even with more than one inbox page of completions", async () => {
    const signal = new AbortController().signal;
    vi.mocked(get).mockResolvedValue(Array.from({ length: 60 }, (_, i) => message(`m${i}`)));
    await dismissTaskCompletions(1, signal);
    expect(get).toHaveBeenCalledExactlyOnceWith("/api/inbox/tasks/1/completions", { signal });
    expect(post).toHaveBeenCalledTimes(60);
    expect(post).toHaveBeenLastCalledWith("/api/inbox/m59/dismiss", { revision: 3 }, { signal });
  });

  it("supports Scratchpad", async () => {
    const signal = new AbortController().signal;
    vi.mocked(get).mockResolvedValue([message("scratch")]);
    await dismissTaskCompletions(0, signal);
    expect(get).toHaveBeenCalledWith("/api/inbox/tasks/0/completions", { signal });
    expect(post).toHaveBeenCalledExactlyOnceWith("/api/inbox/scratch/dismiss", { revision: 3 }, { signal });
  });

  it("leaves the inbox untouched when no matching completion exists", async () => {
    vi.mocked(get).mockResolvedValue([]);
    await dismissTaskCompletions(1, new AbortController().signal);
    expect(post).not.toHaveBeenCalled();
  });

  it("does not dismiss a delayed snapshot after navigation aborts the visit", async () => {
    const controller = new AbortController();
    let resolve!: (items: unknown) => void;
    vi.mocked(get).mockReturnValue(new Promise((done) => { resolve = done; }));
    const pending = dismissTaskCompletions(1, controller.signal);
    controller.abort();
    // Even if the response wins the fetch/abort race, no dismiss is sent.
    resolve([message("arrived-after-leaving")]);
    await expect(pending).rejects.toMatchObject({ name: "AbortError" });
    expect(post).not.toHaveBeenCalled();
  });

  it("stops sending dismissals when navigation occurs during a request", async () => {
    const controller = new AbortController();
    vi.mocked(get).mockResolvedValue([message("first"), message("second")]);
    vi.mocked(post).mockImplementation(async () => { controller.abort(); });
    await expect(dismissTaskCompletions(1, controller.signal)).rejects.toMatchObject({ name: "AbortError" });
    expect(post).toHaveBeenCalledTimes(1);
  });

  it("surfaces failures so the view can offer a retry", async () => {
    vi.mocked(get).mockRejectedValue(new Error("offline"));
    await expect(dismissTaskCompletions(1, new AbortController().signal)).rejects.toThrow("offline");
    expect(post).not.toHaveBeenCalled();
  });
});

describe("notification messages", () => {
  const notification = { id: "notification", origin: "notification", kind: "question", task_id: 0, status: "answered" } as FeedbackQuestion;
  it("reports queued processing without claiming the action was executed", () => {
    expect(feedbackOutcomeMessage({ outcome: "accepted", question: notification })).toContain("action queued");
    expect(feedbackOutcomeMessage({ outcome: "dismissed", question: { ...notification, status: "dismissed" } })).toContain("GitHub read state is unchanged");
  });
  it("reports requeueing independently of message origin", () => {
    expect(feedbackOutcomeMessage({ outcome: "requeued", question: { ...notification, status: "pending" } })).toBe("Message moved to the end of the queue.");
  });
});
