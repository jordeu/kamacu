import { ArrowUpRight } from "lucide-react";

const guides = {
  tour: ["Visual tour", "tour.md"],
  task: ["First task guide", "getting-started.md#start-a-task-and-verify-it"],
  monitoring: ["Setup guide", "getting-started.md#choose-a-monitoring-model"],
  settings: ["Settings guide", "settings.md"],
} as const;

/** Leave in-progress work in this tab and keep local URLs out of the referrer. */
export function GuideLink({ guide }: { guide: keyof typeof guides }) {
  const [title, page] = guides[guide];
  return (
    <a
      href={`https://github.com/jordeu/kamacu/blob/master/docs/${page}`}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex min-h-8 shrink-0 items-center gap-1 rounded-sm text-sm font-medium text-muted-foreground underline-offset-4 hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-11"
    >
      {title}
      <ArrowUpRight className="size-4" aria-hidden="true" />
      <span className="sr-only"> (opens GitHub in a new tab)</span>
    </a>
  );
}
