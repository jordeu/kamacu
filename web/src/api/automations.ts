import type { InboxRule } from "./inboxAgent";
import type { Project } from "./types";
import type { FeedbackQuestion } from "./inbox";
import { useQuery } from "@tanstack/react-query";
import { get } from "./client";

export interface Handoff {
  id: string;
  title: string;
  origin: string;
  assessment: string;
  reason: string;
  status: string;
  answer_source: string;
  delivery: string;
  batch_id?: string;
  at: number;
}
export function useAutomationActivity(board: number, offset = 0) {
  return useQuery({
    queryKey: ["automation-activity", board, offset],
    queryFn: ({ signal }) =>
      get<{ items: Handoff[]; has_more: boolean }>(
        `/api/automations/activity?project_id=${board}&offset=${offset}`,
        { signal },
      ),
    refetchInterval: 10000,
  });
}
export function handoffOutcome(item: Handoff) {
  if (
    item.delivery &&
    ["failed", "uncertain", "blocked", "partial"].includes(item.delivery)
  )
    return "Delivery " + item.delivery;
  if (item.delivery === "queued" || item.delivery === "running")
    return "Action " + item.delivery;
  if (item.assessment === "failed" || item.assessment === "interrupted")
    return "Assessment needs attention";
  if (item.answer_source === "inbox_agent") return "Answered automatically";
  if (item.answer_source === "mcp") return "Answered via MCP";
  if (item.status === "snoozed") return "Snoozed";
  if (item.status === "pending") return "Left for you";
  if (item.status === "answered") return "Answered by you";
  return item.status === "dismissed" ? "Dismissed" : "Archived";
}

export type AutomationKind = "triage" | "reply";
export interface RuleExample {
  title: string;
  projectId?: number;
  repository?: string;
  questionId?: string;
  eventId?: number;
  options?: string[];
  draft: string;
}
export function replyExample(
  q: FeedbackQuestion,
  answer = "",
  optionLabel?: string,
): RuleExample {
  const condition = `When the message asks “${q.question}”`;
  return {
    title: q.question,
    projectId: q.automation_project_id ?? q.project_id,
    questionId: q.id,
    options: q.options.map((option) => option.label),
    draft: optionLabel
      ? `${condition}, select the existing action “${optionLabel}”.`
      : answer.trim()
        ? `${condition}, reply: ${answer.trim()}`
        : `${condition}, [response or action].`,
  };
}

export function ruleBoard(
  rule: InboxRule,
  projects?: Pick<Project, "id" | "name" | "automation_board_key">[],
) {
  return projects?.find(
    (p) =>
      p.id === rule.project_id &&
      (!rule.board_key || p.automation_board_key === rule.board_key),
  );
}
