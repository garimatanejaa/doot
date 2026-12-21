import type { ReactNode } from "react";

/**
 * Shows model and colleague text with the little formatting that helps: paragraphs, lists,
 * bold and code. Links and images are left as plain text on purpose, so a reply cannot make
 * someone click or load an address.
 */
export default function RichText({ text }: { text: string }) {
  return text
    .trim()
    .split(/\n{2,}/)
    .map((block, i) => {
      const lines = block.split("\n");
      const bullet = /^\s*(?:[-*•]|\d+[.)])\s+/;
      if (lines.every((l) => bullet.test(l))) {
        return (
          <ul key={i}>
            {lines.map((l, j) => (
              <li key={j}>{inline(l.replace(bullet, ""))}</li>
            ))}
          </ul>
        );
      }
      return <p key={i}>{inline(block.replace(/^#{1,6}\s+/gm, ""))}</p>;
    });
}

function inline(s: string): ReactNode[] {
  return s.split(/(\*\*[^*\n]+\*\*|`[^`\n]+`)/).map((t, i) => {
    if (t.startsWith("**") && t.length > 4) return <strong key={i}>{t.slice(2, -2)}</strong>;
    if (t.startsWith("`") && t.length > 2) return <code key={i}>{t.slice(1, -1)}</code>;
    return t;
  });
}
