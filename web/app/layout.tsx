import type { Metadata } from "next";
import "./globals.css";

// A small inline icon: the page makes no other requests than its own files and the agent card.
const icon =
  "data:image/svg+xml," +
  encodeURIComponent(
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="#3b5bdb"/><text x="16" y="23" font-family="system-ui,sans-serif" font-size="20" font-weight="700" text-anchor="middle" fill="#fff">D</text></svg>',
  );

export const metadata: Metadata = {
  title: "Doot: ask my agent, not me",
  description:
    "Doot answers questions from a shared notes folder over the A2A protocol, with the owner in control of what is shared.",
  icons: { icon },
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
