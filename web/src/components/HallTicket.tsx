import { useState } from "react";
import { ApiError, errorCopy, fetchAttendance } from "../lib/api";
import { loadCreds } from "../lib/vault";

const noFile = "couldn't grab it rn. get it from the portal n tell max below.";

/** Shown only around exams, when the portal offers a hall ticket. */
export function HallTicket({ sem }: { sem: string }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function download() {
    setBusy(true);
    setErr(null);
    try {
      const c = await loadCreds();
      if (!c) return setErr("lost your login. log out and back in.");
      const { hallTicketFile } = await fetchAttendance(c.usn, c.dob, ["hallticket"]);
      if (!hallTicketFile) return setErr(noFile);
      const bytes = Uint8Array.from(atob(hallTicketFile), (ch) => ch.charCodeAt(0));
      const url = URL.createObjectURL(new Blob([bytes], { type: "application/pdf" }));
      const link = document.createElement("a");
      link.href = url;
      link.download = `hall-ticket-sem-${sem}.pdf`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 60_000); // some phones read it late
    } catch (x) {
      setErr(x instanceof ApiError ? errorCopy[x.code] : noFile);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-label="Hall ticket" className="mb-8 border-b border-hair-2 pb-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="font-display text-xl font-extrabold tracking-[-.01em]">sem {sem} hall ticket</h2>
        <button
          type="button"
          onClick={download}
          disabled={busy}
          className="font-mono text-xs text-orange underline-offset-4 hover:underline disabled:cursor-wait"
        >
          {busy ? "grabbing…" : "download ↓"}
        </button>
      </div>
      <p className="mt-1 text-[13.5px] text-ink-2">sign it n carry ur college id, or they won't let u write.</p>
      {err && <p role="alert" className="mt-1 text-sm text-dead">{err}</p>}
    </section>
  );
}
