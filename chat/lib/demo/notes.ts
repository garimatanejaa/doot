// Made-up colleagues and notes for the public demo. Nobody here is real.
// Dates are kept as "days ago" so the demo does not go stale.

export type DemoSection = { heading: string; text: string; also?: string };
export type DemoNote = {
  path: string;
  updatedDaysAgo: number;
  reviewDaysAgo?: number; // set: the note was due for review that many days ago
  sections: DemoSection[];
};
export type DemoTopic = { id: string; description: string; mode: "auto" | "ask" | "never"; notes: DemoNote[] };
export type DemoOwner = { id: string; name: string; role: string; topics: DemoTopic[] };

export const owners: DemoOwner[] = [
  {
    id: "sam",
    name: "Sam Rao",
    role: "Payments backend",
    topics: [
      {
        id: "project-status",
        description: "How checkout v2 and the refunds API are going",
        mode: "auto",
        notes: [
          {
            path: "checkout-v2.md",
            updatedDaysAgo: 2,
            sections: [
              {
                heading: "Checkout v2 status",
                also: "going progress update",
                text: "Checkout v2 is in beta with 40 merchants. It now retries a failed UPI collect once before showing an error. Still open: partial refunds, and a blank page in the iOS webview.",
              },
              {
                heading: "Blocked on",
                also: "checkout blocker waiting stuck",
                text: "The bank has to raise our webhook rate limit before we add more merchants. They have not given a date.",
              },
            ],
          },
          {
            path: "refunds-api.md",
            updatedDaysAgo: 5,
            sections: [
              {
                heading: "Refunds API status",
                also: "refund going progress",
                text: "Partial refunds work in staging. The docs are written but not published.",
              },
            ],
          },
        ],
      },
      {
        id: "decisions",
        description: "Why the payments team chose what it chose, such as Postgres for the queue and idempotency keys",
        mode: "ask",
        notes: [
          {
            path: "job-queue.md",
            updatedDaysAgo: 31,
            sections: [
              {
                heading: "Why Postgres for the job queue",
                also: "kafka choose chose database decision",
                text: "We use a Postgres table with SKIP LOCKED instead of Kafka. The load is about 50 jobs a second, and nobody wanted to run another cluster for that.",
              },
            ],
          },
          {
            path: "idempotency.md",
            updatedDaysAgo: 48,
            sections: [
              {
                heading: "Idempotency keys",
                also: "duplicate twice double charge why",
                text: "Every payment call carries a key made by the client. We keep it for 24 hours and return the first result again if the same key comes back.",
              },
            ],
          },
        ],
      },
      // Granted by mistake, blocked by mode: it never shows on the card and is always refused.
      { id: "hiring", description: "Hiring plans", mode: "never", notes: [] },
    ],
  },
  {
    id: "meera",
    name: "Meera Iyer",
    role: "Site reliability",
    topics: [
      {
        id: "on-call",
        description: "Who is on call this week and weekend, and how to escalate or page someone",
        mode: "auto",
        notes: [
          {
            path: "rota.md",
            updatedDaysAgo: 1,
            sections: [
              {
                heading: "On call this week",
                also: "who oncall primary secondary",
                text: "Kabir is primary and Meera is secondary. Handover is Monday at 10:00 IST.",
              },
              {
                heading: "On call this weekend",
                also: "who oncall saturday sunday",
                text: "Kabir covers Saturday and Sunday. Page him through PagerDuty, not Slack.",
              },
            ],
          },
          {
            path: "escalation.md",
            updatedDaysAgo: 210,
            reviewDaysAgo: 28,
            sections: [
              {
                heading: "How to escalate",
                also: "escalation page nobody answers acknowledge",
                text: "If the primary has not acknowledged in 10 minutes, page the secondary. After 20 minutes, call the SRE lead.",
              },
            ],
          },
        ],
      },
      {
        id: "incidents",
        description: "What caused past incidents, such as slowdowns and outages, and what was fixed",
        mode: "ask",
        notes: [
          {
            path: "checkout-slowdown.md",
            updatedDaysAgo: 6,
            sections: [
              {
                heading: "What caused the checkout slowdown",
                also: "why slow latency incident happened",
                text: "A deploy went out without an index on the refunds table, so every checkout scanned the whole table. Checkout took 4 seconds instead of 0.3 for 38 minutes.",
              },
              {
                heading: "Follow-ups after the slowdown",
                also: "fix fixed fixes next prevent again",
                text: "The index is in. Still to do: an alert on slow queries and a rollback drill.",
              },
            ],
          },
        ],
      },
    ],
  },
  {
    id: "arjun",
    name: "Arjun Das",
    role: "Product design",
    topics: [
      {
        id: "design-system",
        description: "Buttons, colours and spacing rules in the design system",
        mode: "auto",
        notes: [
          {
            path: "buttons.md",
            updatedDaysAgo: 12,
            sections: [
              {
                heading: "Buttons",
                also: "button primary label",
                text: "One primary button per screen. Name the action on it, such as Pay ₹499, not Submit.",
              },
            ],
          },
          {
            path: "spacing.md",
            updatedDaysAgo: 40,
            sections: [
              {
                heading: "Spacing and colours",
                also: "colour color gap margin padding",
                text: "Use steps of 4 px. Never use colour alone to show an error: add an icon and a sentence.",
              },
            ],
          },
        ],
      },
      {
        id: "launch-plan",
        description: "When the beta launches, who gets invites and the announcement plan",
        mode: "ask",
        notes: [
          {
            path: "beta-launch.md",
            updatedDaysAgo: 3,
            sections: [
              {
                heading: "When the beta launches",
                also: "date launch release ship day",
                text: "The draft target is the second week of next month. It moves if the iOS webview bug is still open on the Friday before.",
              },
              {
                heading: "Beta invites",
                also: "invite who gets announcement",
                text: "The first 200 invites go to merchants already on the waiting list. The announcement goes out a day later.",
              },
            ],
          },
        ],
      },
    ],
  },
];
