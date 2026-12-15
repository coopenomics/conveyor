import { useMemo } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";

interface ParsedMarkdown {
  frontmatter: string | null;
  body: string;
}

function splitFrontmatter(raw: string): ParsedMarkdown {
  const clean = raw.replace(/^\uFEFF/, "");
  const match = clean.match(/^---\r?\n([\s\S]*?)\r?\n---\r?\n?([\s\S]*)$/);
  if (!match) {
    return { frontmatter: null, body: clean };
  }
  return {
    frontmatter: match[1].trim(),
    body: match[2].trim(),
  };
}

export function ConveyorMarkdown({
  content,
  stripFrontmatter = true,
  className = "",
}: {
  content: string;
  stripFrontmatter?: boolean;
  className?: string;
}) {
  const { frontmatter, body } = useMemo(
    () => (stripFrontmatter ? splitFrontmatter(content || "") : { frontmatter: null, body: content || "" }),
    [content, stripFrontmatter],
  );

  return (
    <div className={`text-sm leading-relaxed text-foreground ${className}`}>
      {frontmatter && (
        <details className="mb-4 rounded-md border border-border bg-muted/40 text-xs">
          <summary className="cursor-pointer select-none px-3 py-1.5 font-medium text-muted-foreground hover:text-foreground">
            Метаданные (frontmatter)
          </summary>
          <pre className="overflow-x-auto border-t border-border p-3 font-mono text-[11px] text-muted-foreground">
            {frontmatter}
          </pre>
        </details>
      )}

      {body ? (
        <ReactMarkdown
          remarkPlugins={[remarkGfm]}
          components={{
            h1: ({ children }) => <h1 className="mt-4 mb-2 border-b border-border pb-1.5 text-lg font-semibold first:mt-0">{children}</h1>,
            h2: ({ children }) => <h2 className="mt-4 mb-2 text-base font-semibold first:mt-0">{children}</h2>,
            h3: ({ children }) => <h3 className="mt-3 mb-1.5 text-sm font-semibold">{children}</h3>,
            h4: ({ children }) => <h4 className="mt-2.5 mb-1 text-xs font-semibold uppercase tracking-wide text-muted-foreground">{children}</h4>,
            p: ({ children }) => <p className="my-2 text-xs leading-6">{children}</p>,
            ul: ({ children }) => <ul className="my-2 list-disc space-y-1 pl-5 text-xs leading-6">{children}</ul>,
            ol: ({ children }) => <ol className="my-2 list-decimal space-y-1 pl-5 text-xs leading-6">{children}</ol>,
            li: ({ children }) => <li className="leading-6">{children}</li>,
            blockquote: ({ children }) => (
              <blockquote className="my-2 border-l-2 border-primary/50 bg-muted/30 py-1 pr-3 pl-3 text-xs text-muted-foreground">
                {children}
              </blockquote>
            ),
            hr: () => <hr className="my-4 border-border" />,
            a: ({ href, children }) => (
              <a
                href={href}
                target="_blank"
                rel="noreferrer"
                className="text-primary underline underline-offset-2 hover:opacity-80 break-all"
              >
                {children}
              </a>
            ),
            code: ({ className: codeClass, children }) => {
              const isBlock = Boolean(codeClass && codeClass.includes("language-"));
              if (isBlock) {
                return (
                  <code className={`block overflow-x-auto rounded-md bg-muted/70 p-3 font-mono text-[11px] leading-5 ${codeClass ?? ""}`}>
                    {children}
                  </code>
                );
              }
              return (
                <code className="rounded bg-muted px-1 py-0.5 font-mono text-[11px] text-foreground">
                  {children}
                </code>
              );
            },
            pre: ({ children }) => <pre className="my-2.5 overflow-x-auto rounded-md bg-muted/60 p-3 text-[11px]">{children}</pre>,
            table: ({ children }) => (
              <div className="my-3 overflow-x-auto rounded-md border border-border">
                <table className="w-full border-collapse text-left text-xs">{children}</table>
              </div>
            ),
            thead: ({ children }) => <thead className="border-b border-border bg-muted/50 text-muted-foreground">{children}</thead>,
            th: ({ children }) => <th className="px-3 py-2 font-medium">{children}</th>,
            td: ({ children }) => <td className="border-t border-border/70 px-3 py-2 align-top">{children}</td>,
          }}
        >
          {body}
        </ReactMarkdown>
      ) : (
        <div className="text-xs text-muted-foreground">(Пустой документ)</div>
      )}
    </div>
  );
}
