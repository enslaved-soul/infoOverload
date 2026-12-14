/**
 * Plain text with light structure, as AI answers and text cards are written: blank lines separate paragraphs,
 * lines starting with "- ", "• " or "* " form a list, and **bold** markers are dropped. Never rendered as HTML.
 */
export function RichText({ text }: { text: string }) {
  const blocks = text.replace(/\*\*(.+?)\*\*/g, "$1").split(/\n{2,}/);
  return (
    <div className="rich-text">
      {blocks.map((b, i) => {
        const lines = b.split("\n").map((l) => l.trim()).filter(Boolean);
        if (lines.length > 0 && lines.every((l) => /^[-•*]\s/.test(l))) {
          return <ul key={i}>{lines.map((l, j) => <li key={j}>{l.replace(/^[-•*]\s+/, "")}</li>)}</ul>;
        }
        return <p key={i}>{lines.join(" ")}</p>;
      })}
    </div>
  );
}
