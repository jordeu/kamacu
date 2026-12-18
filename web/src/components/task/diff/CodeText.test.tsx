import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { CodeText } from "./CodeText";

describe("review source rendering", () => {
  it("renders untrusted syntax tokens as text, even when search and word changes overlap", () => {
    const source = '<img src="x" onerror="bad()">';
    const output = renderToStaticMarkup(
      <CodeText
        path="example.html"
        text={source}
        changes={[{ start: 1, end: 8 }]}
        search="img src"
        current={1}
      />,
    );
    expect(output).not.toContain("<img");
    expect(output).toContain("&lt;");
    expect(output).toContain("word-edit");
    expect(output).toContain("current-hit");
    expect(output.match(/data-current-match=/g)).toHaveLength(1);
    expect(output.replace(/<[^>]*>/g, "")).toEqual(
      "&lt;img src=&quot;x&quot; onerror=&quot;bad()&quot;&gt;",
    );
  });

  it("preserves spacing without a registered grammar", () => {
    expect(renderToStaticMarkup(<CodeText path="README" text={"  leading  spaces\t"} />)).toBe(
      "  leading  spaces\t",
    );
  });

  it("limits the markup on minified lines to the current match", () => {
    const source = "a".repeat(9000);
    const output = renderToStaticMarkup(
      <CodeText path="src.ts" text={source} search="a" current={4500} />,
    );
    expect(output.match(/search-hit/g)).toHaveLength(1);
    expect(output.replace(/<[^>]*>/g, "")).toBe(source);
  });
});
