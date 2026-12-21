"use client";

import { forget } from "@/lib/saved";

/** Shown if the page cannot draw the chat. A saved chat that breaks it must not lock anyone out. */
export default function ErrorPage() {
  return (
    <div className="thread">
      <div className="start">
        <h1>This chat could not be shown</h1>
        <p>
          Something in it could not be displayed. Clear it to start again. Your colleagues keep any question already
          sent.
        </p>
        <button
          type="button"
          className="primary"
          onClick={() => {
            forget();
            window.location.reload();
          }}
        >
          Clear this chat
        </button>
      </div>
    </div>
  );
}
