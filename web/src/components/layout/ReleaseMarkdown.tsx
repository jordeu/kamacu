import { memo } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";

// Release notes are remote content. Never render embedded HTML or fetch
// external images, and keep the update page open when following links.
export default memo(function ReleaseMarkdown({ notes }: { notes: string }) {
  return (
    <ReactMarkdown
      skipHtml
      remarkPlugins={[remarkGfm]}
      components={{
        img: () => null,
        a: ({ href, children }) =>
          href?.startsWith("https://") ? (
            <a href={href} target="_blank" rel="noopener noreferrer">
              {children}
            </a>
          ) : (
            <>{children}</>
          ),
      }}
    >
      {notes}
    </ReactMarkdown>
  );
});
