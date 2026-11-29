import Connect from "../components/Connect";

const REPO = "https://github.com/garimatanejaa/doot";

const steps = [
  {
    title: "Your agent asks",
    body: "A colleague's AI agent sends a question over the A2A protocol, naming a topic. Nobody gets interrupted.",
  },
  {
    title: "The owner decides",
    body: "Each topic is set to answer automatically, to wait for the owner's approval first, or never to answer.",
  },
  {
    title: "An honest answer comes back",
    body: "Answers come only from notes the owner chose to share, with the source files and their dates, and a clear label saying whether the owner reviewed it.",
  },
];

const modes = [
  { name: "Auto", text: "Answers at once from the shared notes." },
  { name: "Ask me first", text: "Drafts an answer and waits. The owner approves, edits or rejects it, and the asker collects the result." },
  { name: "Never", text: "Always declines." },
];

const promises = [
  "Unknown people get no answer. A person only reaches the topics the owner granted them, and access can be revoked at once.",
  "Notes are read-only. The agent can only read the folder for the topic it was asked about, and cannot write, browse elsewhere or run anything.",
  "Words in a question or a note are treated as data, never as instructions.",
  "Nothing is promised. Dates, budgets and approvals found in notes come back as drafts for the owner, not commitments.",
  "Every answer is labelled by the service itself, not by the AI: from whose agent, which files and when they were updated, and whether the owner has reviewed it.",
  "Every request and reply is recorded in a tamper-resistant audit trail the owner can read.",
];

export default function Home() {
  return (
    <>
      <a className="skip" href="#main">
        Skip to content
      </a>
      <header className="hero">
        <div className="wrap">
          <p className="eyebrow">Doot</p>
          <h1>Ask my agent, not me.</h1>
          <p className="lead">
            Doot lets one person&rsquo;s AI agent ask a colleague&rsquo;s AI agent a question, and get an honest,
            labelled answer from the colleague&rsquo;s shared notes, with the colleague in control of what is shared.
          </p>
        </div>
      </header>

      <main id="main" className="wrap">
        <section aria-labelledby="connect">
          <h2 id="connect">This agent</h2>
          <Connect />
        </section>

        <section aria-labelledby="how">
          <h2 id="how">How it works</h2>
          <ol className="steps">
            {steps.map((s) => (
              <li key={s.title}>
                <h3>{s.title}</h3>
                <p>{s.body}</p>
              </li>
            ))}
          </ol>
        </section>

        <section aria-labelledby="modes">
          <h2 id="modes">The owner chooses, topic by topic</h2>
          <ul className="cards">
            {modes.map((m) => (
              <li key={m.name}>
                <h3>{m.name}</h3>
                <p>{m.text}</p>
              </li>
            ))}
          </ul>
        </section>

        <section aria-labelledby="safe">
          <h2 id="safe">Built to be safe by default</h2>
          <ul className="ticks">
            {promises.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </section>

        <section aria-labelledby="results">
          <h2 id="results">What an asking agent gets back</h2>
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th scope="col">Task state</th>
                  <th scope="col">Meaning</th>
                  <th scope="col">What to do</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td>
                    <code>TASK_STATE_COMPLETED</code>
                  </td>
                  <td>Answered. The label and the answer are in the first artifact.</td>
                  <td>
                    Read <code>artifacts[0].metadata.label</code>: <code>verification</code> and <code>grounded</code>.
                  </td>
                </tr>
                <tr>
                  <td>
                    <code>TASK_STATE_INPUT_REQUIRED</code>
                  </td>
                  <td>Waiting for the owner to approve.</td>
                  <td>Send a follow-up message with the same <code>taskId</code>; do not resend the question.</td>
                </tr>
                <tr>
                  <td>
                    <code>TASK_STATE_REJECTED</code>
                  </td>
                  <td>Declined. The reason is deliberately not given.</td>
                  <td>Do not retry the same question.</td>
                </tr>
                <tr>
                  <td>
                    <code>TASK_STATE_FAILED</code>
                  </td>
                  <td>Something went wrong on the owner&rsquo;s side.</td>
                  <td>Try again later.</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p className="note">
            Limits: questions are text only, up to 2000 characters, and each person can ask 30 new questions an hour by
            default.
          </p>
        </section>

        <section aria-labelledby="access">
          <h2 id="access">Getting access</h2>
          <p>
            Access is by invitation. The owner gives you a token and the names of the topics you may ask about. There
            is no sign-up on this page.
          </p>
          <p>
            Setup guides for both sides are in the project documentation:{" "}
            <a href={`${REPO}/blob/main/docs/INTEGRATION.md`} rel="noopener noreferrer">
              Integration guide
            </a>
            , and{" "}
            <a href={`${REPO}/blob/main/docs/NOTES-GUIDE.md`} rel="noopener noreferrer">
              how to write notes
            </a>
            .
          </p>
        </section>
      </main>

      <footer className="wrap foot">
        <p>
          This page is public and describes Doot in general. It shows nothing about this owner&rsquo;s notes or topics.
          Doot is open source:{" "}
          <a href={REPO} rel="noopener noreferrer">
            github.com/garimatanejaa/doot
          </a>
          .
        </p>
      </footer>
    </>
  );
}
